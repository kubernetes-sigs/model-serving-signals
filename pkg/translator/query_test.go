/*
Copyright The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package translator

import (
	"context"
	"strings"
	"testing"

	"github.com/go-logr/logr/funcr"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
	"sigs.k8s.io/model-serving-signals/pkg/profile"
)

const (
	queryRunningSignal  = "gen_ai.server.request.running"
	queryQueuedSignal   = "gen_ai.server.request.queued"
	queryDurationSignal = "gen_ai.server.request.duration"
	queryEngineName     = "test"
	queryExposition     = `# TYPE engine:requests gauge
engine:requests{model="a",rank="0",state="running"} 3
engine:requests{model="a",rank="1",state="running"} 5
engine:requests{model="a",rank="0",state="queued"} 2
engine:requests{model="a",rank="1",state="queued"} 1
# TYPE engine:empty gauge
engine:empty{app_key=""} 3
`
)

func TestCollectSelectors(t *testing.T) {
	tests := []struct{ name, expression, samples string }{
		{
			name:       "label selector",
			expression: `engine:requests{state="running"}`,
			samples: `gen_ai_server_request_running{model="a",rank="0",state="running"} 3
gen_ai_server_request_running{model="a",rank="1",state="running"} 5
`,
		},
		{
			name:       "regex and negative matchers",
			expression: `engine:requests{state=~"run.*",rank!="1"}`,
			samples:    "gen_ai_server_request_running{model=\"a\",rank=\"0\",state=\"running\"} 3\n",
		},
		{
			name:       "missing label matches empty string",
			expression: `engine:requests{state="running",absent="",rank="0"}`,
			samples:    "gen_ai_server_request_running{model=\"a\",rank=\"0\",state=\"running\"} 3\n",
		},
		{
			name:       "empty label is omitted",
			expression: `engine:empty{app_key=""}`,
			samples:    "gen_ai_server_request_running 3\n",
		},
		{name: "absent metric", expression: "engine:missing"},
		{name: "unmatched labels", expression: `engine:requests{state="missing"}`},
		{name: "type mismatch", expression: "engine:counter"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			prof := &profile.Profile{Name: queryEngineName, Signals: map[string]string{queryRunningSignal: test.expression}}
			exposition := queryExposition + "# TYPE engine:counter counter\nengine:counter 4\n"
			c, err := New(context.Background(), fakeScraper{exposition: exposition}, prof, testScrapeTimeout)
			require.NoError(t, err)
			want := ""
			if test.samples != "" {
				want = "# HELP gen_ai_server_request_running [ALPHA] Number of requests executing forward passes.\n" +
					"# TYPE gen_ai_server_request_running gauge\n" + test.samples
			}
			require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(want)))
		})
	}
}

func TestCollectRejectsDuplicateOutputLabels(t *testing.T) {
	const exposition = `# TYPE engine:first gauge
engine:first{model="a",app_key=""} 3
engine:first{model="b"} 4
# TYPE engine:second gauge
engine:second{model="a"} 2
`
	const selector = `{__name__=~"engine:(first|second)"}`
	var logs strings.Builder
	logger := funcr.New(func(_, message string) { logs.WriteString(message) }, funcr.Options{})
	prof := &profile.Profile{Name: queryEngineName, Signals: map[string]string{
		queryRunningSignal:             selector,
		"gen_ai.server.request.queued": "engine:second",
	}}
	c, err := New(context.Background(), fakeScraper{exposition: exposition}, prof, testScrapeTimeout, WithLogger(logger))
	require.NoError(t, err)
	// Reject the entire ambiguous mapping without breaking other signals.
	want := `# HELP gen_ai_server_request_queued [ALPHA] Number of requests admitted by the server but not yet scheduled into a batch.
# TYPE gen_ai_server_request_queued gauge
gen_ai_server_request_queued{model="a"} 2
`
	require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(want)))
	require.Contains(t, logs.String(), "duplicate label set")
	require.Contains(t, logs.String(), queryRunningSignal)
}

func TestCollectLogsEmptyMapping(t *testing.T) {
	const expression = `engine:requests{state="missing"}`
	var logs strings.Builder
	logger := funcr.New(func(_, message string) { logs.WriteString(message) }, funcr.Options{Verbosity: 1})
	prof := &profile.Profile{Name: queryEngineName, Signals: map[string]string{queryRunningSignal: expression}}
	c, err := New(context.Background(), fakeScraper{exposition: queryExposition}, prof, testScrapeTimeout, WithLogger(logger))
	require.NoError(t, err)
	require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader("")))
	require.Contains(t, logs.String(), "mapping returned no metrics")
	require.Contains(t, logs.String(), queryRunningSignal)
	require.Contains(t, logs.String(), "native")
}

// With priority scheduling, SGLang emits each request gauge once under priority="" (the total) and once per priority value.
// Only the total must reach the contract signals, or summing them counts every request twice.
func TestCollectSGLangPriorityRequestGauges(t *testing.T) {
	prof, err := profile.New("../../config/profiles/sglang.yaml")
	require.NoError(t, err)
	tests := []struct{ name, exposition, want string }{
		{
			name: "priority scheduling enabled",
			exposition: `# TYPE sglang:num_queue_reqs gauge
sglang:num_queue_reqs{model_name="test",tp_rank="0",priority=""} 5
sglang:num_queue_reqs{model_name="test",tp_rank="0",priority="0"} 3
sglang:num_queue_reqs{model_name="test",tp_rank="0",priority="1"} 2
# TYPE sglang:num_running_reqs gauge
sglang:num_running_reqs{model_name="test",tp_rank="0",priority=""} 4
sglang:num_running_reqs{model_name="test",tp_rank="0",priority="1"} 4
`,
			want: `# HELP gen_ai_server_request_queued [ALPHA] Number of requests admitted by the server but not yet scheduled into a batch.
# TYPE gen_ai_server_request_queued gauge
gen_ai_server_request_queued{model_name="test",tp_rank="0"} 5
# HELP gen_ai_server_request_running [ALPHA] Number of requests executing forward passes.
# TYPE gen_ai_server_request_running gauge
gen_ai_server_request_running{model_name="test",tp_rank="0"} 4
`,
		},
		{
			name: "priority scheduling disabled",
			exposition: `# TYPE sglang:num_queue_reqs gauge
sglang:num_queue_reqs{model_name="test",tp_rank="0"} 5
# TYPE sglang:num_running_reqs gauge
sglang:num_running_reqs{model_name="test",tp_rank="0"} 4
`,
			want: `# HELP gen_ai_server_request_queued [ALPHA] Number of requests admitted by the server but not yet scheduled into a batch.
# TYPE gen_ai_server_request_queued gauge
gen_ai_server_request_queued{model_name="test",tp_rank="0"} 5
# HELP gen_ai_server_request_running [ALPHA] Number of requests executing forward passes.
# TYPE gen_ai_server_request_running gauge
gen_ai_server_request_running{model_name="test",tp_rank="0"} 4
`,
		},
		{
			// SGLang merges --extra-metric-labels over its default labels, so a custom priority replaces the empty total label.
			// The bundled profile then exports nothing rather than a value it cannot tell apart from a breakdown.
			name: "custom priority label",
			exposition: `# TYPE sglang:num_queue_reqs gauge
sglang:num_queue_reqs{model_name="test",tp_rank="0",priority="gold"} 5
# TYPE sglang:num_running_reqs gauge
sglang:num_running_reqs{model_name="test",tp_rank="0",priority="gold"} 4
`,
			want: "",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c, err := New(context.Background(), fakeScraper{exposition: test.exposition}, prof, testScrapeTimeout)
			require.NoError(t, err)
			require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(test.want),
				"gen_ai_server_request_queued", "gen_ai_server_request_running"))
		})
	}
}

// A custom profile that selects the deployment's own priority value recovers the total, as the SGLang profile documents.
func TestCollectSGLangCustomPriorityProfile(t *testing.T) {
	prof := &profile.Profile{Name: "sglang", Signals: map[string]string{
		"gen_ai.server.request.queued": `sglang:num_queue_reqs{priority="gold"}`,
	}}
	exposition := `# TYPE sglang:num_queue_reqs gauge
sglang:num_queue_reqs{model_name="test",tp_rank="0",priority="gold"} 5
sglang:num_queue_reqs{model_name="test",tp_rank="0",priority="0"} 3
sglang:num_queue_reqs{model_name="test",tp_rank="0",priority="1"} 2
`
	c, err := New(context.Background(), fakeScraper{exposition: exposition}, prof, testScrapeTimeout)
	require.NoError(t, err)
	require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(
		`# HELP gen_ai_server_request_queued [ALPHA] Number of requests admitted by the server but not yet scheduled into a batch.
# TYPE gen_ai_server_request_queued gauge
gen_ai_server_request_queued{model_name="test",priority="gold",tp_rank="0"} 5
`), "gen_ai_server_request_queued"))
}

func TestCollectHistogramSelector(t *testing.T) {
	exposition := vllmExpositionTiny + `vllm:e2e_request_latency_seconds_bucket{model_name="other",le="0.5"} 0
vllm:e2e_request_latency_seconds_bucket{model_name="other",le="+Inf"} 1
vllm:e2e_request_latency_seconds_count{model_name="other"} 1
vllm:e2e_request_latency_seconds_sum{model_name="other"} 0.9
`
	prof := &profile.Profile{Name: queryEngineName, Signals: map[string]string{
		queryDurationSignal: `vllm:e2e_request_latency_seconds{model_name="tiny"}`,
	}}
	c, err := New(context.Background(), fakeScraper{exposition: exposition}, prof, testScrapeTimeout)
	require.NoError(t, err)
	want := `# HELP gen_ai_server_request_duration_seconds [ALPHA] Generative AI server request duration such as time-to-last byte or last output token.
# TYPE gen_ai_server_request_duration_seconds histogram
gen_ai_server_request_duration_seconds_bucket{model_name="tiny",le="0.5"} 1
gen_ai_server_request_duration_seconds_bucket{model_name="tiny",le="1"} 2
gen_ai_server_request_duration_seconds_bucket{model_name="tiny",le="+Inf"} 3
gen_ai_server_request_duration_seconds_sum{model_name="tiny"} 4.5
gen_ai_server_request_duration_seconds_count{model_name="tiny"} 3
`
	require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(want)))
}

func TestNewRejectsInvalidPromQL(t *testing.T) {
	const wantSelector = "must be an instant-vector selector"
	const wantCurrentScrape = "time modifiers are unsupported"
	const wantMatching = "vector matching modifiers are unsupported"
	tests := []struct{ signal, expression, errorText string }{
		{queryRunningSignal, "sum(", "parse error"},
		{queryRunningSignal, `{state=~".*"}`, "non-empty matcher"},
		{queryRunningSignal, "1 + 2", wantSelector},
		{queryRunningSignal, "engine:total - engine:waiting", wantSelector},
		{queryRunningSignal, "sum(engine:requests)", wantSelector},
		{queryRunningSignal, "engine:requests[5m]", wantSelector},
		{queryRunningSignal, "engine:requests[5m:]", wantSelector},
		{queryRunningSignal, "engine:requests offset -5m", wantCurrentScrape},
		{queryRunningSignal, "engine:requests @ 0", wantCurrentScrape},
		{queryRunningSignal, "engine:requests @ end()", wantCurrentScrape},
		{queryDurationSignal, "sum(engine:latency)", wantSelector},
		{queryRunningSignal, "engine:a * engine:b", wantSelector},
		{queryRunningSignal, "engine:a or engine:b", wantSelector},
		{queryRunningSignal, "engine:a + 1", wantSelector},
		{queryRunningSignal, "engine:a + sum(engine:b)", wantSelector},
		{queryRunningSignal, "(engine:a + engine:b)", wantSelector},
		{queryRunningSignal, "engine:a + (engine:b + engine:c)", wantSelector},
		{queryRunningSignal, "engine:a + on() engine:b", wantMatching},
		{queryRunningSignal, "engine:a + ignoring() engine:b", wantMatching},
		{queryRunningSignal, "engine:a + fill(0) engine:b", "fill modifiers"},
		{queryRunningSignal, "engine:a + on(model) engine:b", wantMatching},
		{queryRunningSignal, "engine:a + ignoring(rank) engine:b", wantMatching},
		{queryRunningSignal, "engine:a + on(model) group_left engine:b", wantMatching},
		{queryRunningSignal, "engine:a + ignoring() group_left engine:b", wantMatching},
		{queryRunningSignal, "engine:a + engine:b offset 5m", wantCurrentScrape},
		{queryRunningSignal, "engine:a @ 0 + engine:b", wantCurrentScrape},
		{queryRunningSignal, "engine:a + engine:b smoothed", wantCurrentScrape},
		{queryRunningSignal, "engine:a + engine:b offset step()", wantCurrentScrape},
		{queryRunningSignal, "sum(engine:a) + engine:b", "instant-vector selector, or a sum"},
		{queryRunningSignal, "engine:a anchored + engine:b", wantCurrentScrape},
		{queryRunningSignal, "engine:requests smoothed", wantCurrentScrape},
		{queryDurationSignal, "engine:a + engine:b", "only gauge signals"},
	}
	for _, test := range tests {
		t.Run(test.expression, func(t *testing.T) {
			prof := &profile.Profile{Name: queryEngineName, Signals: map[string]string{test.signal: test.expression}}
			_, err := New(context.Background(), fakeScraper{}, prof, testScrapeTimeout)
			require.ErrorContains(t, err, test.errorText)
			require.ErrorContains(t, err, test.signal)
		})
	}
}

// A counter signal takes one selector, whether the other terms are counters or gauges.
func TestNewMappingRejectsCounterSums(t *testing.T) {
	_, err := newMapping(testCounterSignal, "engine:prompt_tokens_total")
	require.NoError(t, err)
	for _, expression := range []string{
		"engine:prompt_tokens_total + engine:generation_tokens_total",
		"engine:prompt_tokens_total + engine:queued",
	} {
		t.Run(expression, func(t *testing.T) {
			_, err := newMapping(testCounterSignal, expression)
			require.ErrorContains(t, err, "only gauge signals")
			require.ErrorContains(t, err, testCounterSignal.Name)
		})
	}
}

// sumExposition holds gauges that report parts of one quantity per rank, as SGLang's waiting and grammar queues do.
const sumExposition = `# TYPE engine:queued gauge
engine:queued{model="a",rank="0",priority=""} 5
engine:queued{model="a",rank="0",priority="1"} 5
engine:queued{model="a",rank="1",priority=""} 2
# TYPE engine:grammar gauge
engine:grammar{model="a",rank="0",priority=""} 1
engine:grammar{model="a",rank="1",priority=""} 3
# TYPE engine:transfer gauge
engine:transfer{model="a",rank="0"} 4
engine:transfer{model="a",rank="1"} 0
# TYPE engine:bootstrap gauge
engine:bootstrap{model="a",rank="0"} 1
# TYPE engine:role gauge
engine:role{model="a",rank="0",role="decode"} 1
engine:role{model="a",rank="1",role="decode"} 1
# TYPE engine:counter counter
engine:counter{model="a",rank="0"} 1
engine:counter{model="a",rank="1"} 1
`

// queuedPlusGrammar adds every queued series to the grammar queue.
const queuedPlusGrammar = "engine:queued + engine:grammar"

func TestCollectSums(t *testing.T) {
	const queuedHeader = "# HELP gen_ai_server_request_queued [ALPHA] Number of requests admitted by the server but not yet scheduled into a batch.\n" +
		"# TYPE gen_ai_server_request_queued gauge\n"
	tests := []struct{ name, expression, samples string }{
		{
			name:       "two terms",
			expression: `engine:queued{priority=""} + engine:grammar`,
			samples: `gen_ai_server_request_queued{model="a",rank="0"} 6
gen_ai_server_request_queued{model="a",rank="1"} 5
`,
		},
		{
			// An empty label is absent, so a term without the label matches a term that selects it as empty.
			name:       "empty label matches absent label",
			expression: `engine:queued{priority=""} + engine:grammar + engine:transfer`,
			samples: `gen_ai_server_request_queued{model="a",rank="0"} 10
gen_ai_server_request_queued{model="a",rank="1"} 5
`,
		},
		{
			// A literal zero offset is the current scrape, the same as no offset, so it is accepted as for one selector.
			name:       "zero offset",
			expression: `engine:queued{priority=""} + engine:grammar offset 0`,
			samples: `gen_ai_server_request_queued{model="a",rank="0"} 6
gen_ai_server_request_queued{model="a",rank="1"} 5
`,
		},
		{name: "every term absent", expression: "engine:missing + engine:alsomissing"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var logs strings.Builder
			logger := funcr.New(func(_, message string) { logs.WriteString(message) }, funcr.Options{})
			prof := &profile.Profile{Name: queryEngineName, Signals: map[string]string{queryQueuedSignal: test.expression}}
			c, err := New(context.Background(), fakeScraper{exposition: sumExposition}, prof, testScrapeTimeout, WithLogger(logger))
			require.NoError(t, err)
			want := ""
			if test.samples != "" {
				want = queuedHeader + test.samples
			}
			require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(want)))
			// A sum with no series is an empty result, not an error.
			require.Empty(t, logs.String())
		})
	}
}

// The name matcher rejects other families anyway, so only the work saved shows that a sum skips them unread.
func TestSumSkipsOtherFamilies(t *testing.T) {
	signal := contract.Signals[queryQueuedSignal]
	m, err := newMapping(signal, `engine:queued{priority=""} + engine:grammar`)
	require.NoError(t, err)
	allocs := func(exposition string) float64 {
		families, err := fakeScraper{exposition: exposition}.Scrape(context.Background())
		require.NoError(t, err)
		return testing.AllocsPerRun(10, func() { _, _ = m.selectMetrics(families) })
	}
	unrelated := "# TYPE engine:unrelated gauge\n" + strings.Repeat("engine:unrelated{rank=\"0\"} 1\n", 1000)
	// Reading the unrelated family would cost at least one allocation for each of its 1000 series.
	require.Less(t, allocs(sumExposition+unrelated)-allocs(sumExposition), 100.0)
}

// A sum that cannot pair every series with one series of each other term exports nothing for that signal,
// because a partial sum would be a plausible but wrong queue depth.
func TestCollectRejectsSums(t *testing.T) {
	const mismatch = "do not select the same label sets"
	tests := []struct{ name, expression, errorText string }{
		{"second term lacks a series", `engine:queued{priority=""} + engine:bootstrap`, mismatch},
		{"second term has an extra series", `engine:bootstrap + engine:queued{priority=""}`, mismatch},
		{"second term is absent", "engine:grammar + engine:missing", mismatch},
		{"first term is absent", "engine:missing + engine:grammar", mismatch},
		{"extra label", "engine:grammar + engine:role", mismatch},
		{"breakdown series", queuedPlusGrammar, mismatch},
		{"non-gauge term", "engine:grammar + engine:counter", "cannot provide"},
		{"series counted twice", "engine:grammar + engine:grammar", "more than one term"},
		{"duplicate label set in a term", `{__name__=~"engine:(grammar|transfer)"} + engine:queued{priority=""}`, "duplicate label set"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var logs strings.Builder
			logger := funcr.New(func(_, message string) { logs.WriteString(message) }, funcr.Options{})
			prof := &profile.Profile{Name: queryEngineName, Signals: map[string]string{
				queryQueuedSignal:  test.expression,
				queryRunningSignal: "engine:transfer",
			}}
			c, err := New(context.Background(), fakeScraper{exposition: sumExposition}, prof, testScrapeTimeout, WithLogger(logger))
			require.NoError(t, err)
			// The refused sum must not take the other signals down with it.
			want := `# HELP gen_ai_server_request_running [ALPHA] Number of requests executing forward passes.
# TYPE gen_ai_server_request_running gauge
gen_ai_server_request_running{model="a",rank="0"} 4
gen_ai_server_request_running{model="a",rank="1"} 0
`
			require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(want)))
			require.Contains(t, logs.String(), test.errorText)
			require.Contains(t, logs.String(), queryQueuedSignal)
		})
	}
}

// Names shared by the tests that build metric families directly.
const (
	queuedFamily  = "engine:queued"
	grammarFamily = "engine:grammar"
	rankLabel     = "rank"
)

// familyScraper returns families built by the test, for payloads the text exposition format cannot produce.
type familyScraper map[string]*dto.MetricFamily

func (f familyScraper) Scrape(context.Context) (map[string]*dto.MetricFamily, error) { return f, nil }

func TestCollectRejectsSumWithoutGaugeData(t *testing.T) {
	gauge := func(name string, value *dto.Gauge) *dto.MetricFamily {
		labelName, labelValue, metricType := rankLabel, "0", dto.MetricType_GAUGE
		return &dto.MetricFamily{Name: &name, Type: &metricType, Metric: []*dto.Metric{{
			Label: []*dto.LabelPair{{Name: &labelName, Value: &labelValue}},
			Gauge: value,
		}}}
	}
	one := 1.0
	for name, grammar := range map[string]*dto.Gauge{"no payload": nil, "no value": {}} {
		t.Run(name, func(t *testing.T) {
			var logs strings.Builder
			logger := funcr.New(func(_, message string) { logs.WriteString(message) }, funcr.Options{})
			scraper := familyScraper{
				queuedFamily:  gauge(queuedFamily, &dto.Gauge{Value: &one}),
				grammarFamily: gauge(grammarFamily, grammar),
			}
			prof := &profile.Profile{Name: queryEngineName, Signals: map[string]string{queryQueuedSignal: queuedPlusGrammar}}
			c, err := New(context.Background(), scraper, prof, testScrapeTimeout, WithLogger(logger))
			require.NoError(t, err)
			require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader("")))
			require.Contains(t, logs.String(), "without gauge data")
		})
	}
}

func TestCollectRejectsSumThatCannotBuild(t *testing.T) {
	gauge := func(name, rank string, value float64) *dto.MetricFamily {
		labelName, metricType := rankLabel, dto.MetricType_GAUGE
		return &dto.MetricFamily{Name: &name, Type: &metricType, Metric: []*dto.Metric{{
			Label: []*dto.LabelPair{{Name: &labelName, Value: &rank}},
			Gauge: &dto.Gauge{Value: &value},
		}}}
	}
	var logs strings.Builder
	logger := funcr.New(func(_, message string) { logs.WriteString(message) }, funcr.Options{})
	// A label value that is not valid UTF-8 passes the term checks, and the metric built from the total is refused.
	scraper := familyScraper{
		queuedFamily:      gauge(queuedFamily, "\xff", 1),
		grammarFamily:     gauge(grammarFamily, "\xff", 2),
		"engine:requests": gauge("engine:requests", "0", 4),
	}
	prof := &profile.Profile{Name: queryEngineName, Signals: map[string]string{
		queryQueuedSignal:  queuedPlusGrammar,
		queryRunningSignal: "engine:requests",
	}}
	c, err := New(context.Background(), scraper, prof, testScrapeTimeout, WithLogger(logger))
	require.NoError(t, err)
	want := `# HELP gen_ai_server_request_running [ALPHA] Number of requests executing forward passes.
# TYPE gen_ai_server_request_running gauge
gen_ai_server_request_running{rank="0"} 4
`
	require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(want)))
	require.Contains(t, logs.String(), "building '"+queryQueuedSignal+"'")
}

func TestCollectSumKeepsQuotedLabelSetsApartAndAddsInOrder(t *testing.T) {
	exposition := `# TYPE engine:a gauge
engine:a{a="x,b=y"} 1
# TYPE engine:b gauge
engine:b{a="x",b="y"} 2
# TYPE engine:big gauge
engine:big{rank="0"} 1e16
# TYPE engine:negative gauge
engine:negative{rank="0"} -1e16
# TYPE engine:one gauge
engine:one{rank="0"} 1
`
	var logs strings.Builder
	logger := funcr.New(func(_, message string) { logs.WriteString(message) }, funcr.Options{})
	prof := &profile.Profile{Name: queryEngineName, Signals: map[string]string{
		queryQueuedSignal: "engine:a + engine:b",
		// Adding left to right gives 1; any other order loses the 1 to rounding.
		queryRunningSignal: "engine:big + engine:negative + engine:one",
	}}
	c, err := New(context.Background(), fakeScraper{exposition: exposition}, prof, testScrapeTimeout, WithLogger(logger))
	require.NoError(t, err)
	want := `# HELP gen_ai_server_request_running [ALPHA] Number of requests executing forward passes.
# TYPE gen_ai_server_request_running gauge
gen_ai_server_request_running{rank="0"} 1
`
	require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(want)))
	require.Contains(t, logs.String(), "do not select the same label sets")
}

func TestCollectSumNamesARepeatedSampleInOneTerm(t *testing.T) {
	gauge := func(name string, values ...float64) *dto.MetricFamily {
		labelName, rank, metricType := rankLabel, "0", dto.MetricType_GAUGE
		family := &dto.MetricFamily{Name: &name, Type: &metricType}
		for _, value := range values {
			family.Metric = append(family.Metric, &dto.Metric{
				Label: []*dto.LabelPair{{Name: &labelName, Value: &rank}},
				Gauge: &dto.Gauge{Value: &value},
			})
		}
		return family
	}
	var logs strings.Builder
	logger := funcr.New(func(_, message string) { logs.WriteString(message) }, funcr.Options{})
	scraper := familyScraper{
		queuedFamily:  gauge(queuedFamily, 1, 2),
		grammarFamily: gauge(grammarFamily, 3),
	}
	prof := &profile.Profile{Name: queryEngineName, Signals: map[string]string{queryQueuedSignal: queuedPlusGrammar}}
	c, err := New(context.Background(), scraper, prof, testScrapeTimeout, WithLogger(logger))
	require.NoError(t, err)
	require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader("")))
	require.Contains(t, logs.String(), "duplicate label set")
	require.NotContains(t, logs.String(), "more than one term")
}
