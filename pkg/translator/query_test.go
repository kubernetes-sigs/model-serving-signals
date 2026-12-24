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

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
	"sigs.k8s.io/model-serving-signals/pkg/profile"
)

const (
	queryRunningSignal  = "gen_ai.server.request.running"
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

const (
	phaseHelp = "# HELP gen_ai_server_request_phase_duration_seconds [ALPHA] Time a request spends in one phase on the server, broken down by phase: queue, prefill or decode. Each request records one observation per phase, so compute quantiles per phase; a quantile across all phases does not describe any request.\n" +
		"# TYPE gen_ai_server_request_phase_duration_seconds histogram\n"
	prefillKey = `gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="prefill"}`
	// prefillMetric and decodeMetric are the native per-phase histograms in phaseExposition.
	prefillMetric = "engine:prefill_seconds"
	decodeMetric  = "engine:decode_seconds"
	decodeKey     = `gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="decode"}`

	// phaseExposition has one histogram per phase, as vLLM exposes them.
	phaseExposition = `# TYPE engine:prefill_seconds histogram
engine:prefill_seconds_bucket{model_name="tiny",le="1"} 1
engine:prefill_seconds_bucket{model_name="tiny",le="+Inf"} 2
engine:prefill_seconds_sum{model_name="tiny"} 2.5
engine:prefill_seconds_count{model_name="tiny"} 2
# TYPE engine:decode_seconds histogram
engine:decode_seconds_bucket{model_name="tiny",le="1"} 0
engine:decode_seconds_bucket{model_name="tiny",le="+Inf"} 2
engine:decode_seconds_sum{model_name="tiny"} 7
engine:decode_seconds_count{model_name="tiny"} 2
`
	// stagedExposition has one histogram with its own stage label, as other engines may expose it.
	stagedExposition = `# TYPE engine:phase_seconds histogram
engine:phase_seconds_bucket{stage="prefill",le="1"} 1
engine:phase_seconds_bucket{stage="prefill",le="+Inf"} 1
engine:phase_seconds_sum{stage="prefill"} 0.5
engine:phase_seconds_count{stage="prefill"} 1
engine:phase_seconds_bucket{stage="decode",le="1"} 0
engine:phase_seconds_bucket{stage="decode",le="+Inf"} 1
engine:phase_seconds_sum{stage="decode"} 3
engine:phase_seconds_count{stage="decode"} 1
`
)

func TestCollectAttributes(t *testing.T) {
	tests := []struct {
		name       string
		exposition string
		signals    map[string]string
		samples    string
	}{
		{
			name:       "one native metric per attribute value",
			exposition: phaseExposition,
			signals:    map[string]string{prefillKey: prefillMetric, decodeKey: decodeMetric},
			samples: `gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="decode",model_name="tiny",le="1"} 0
gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="decode",model_name="tiny",le="+Inf"} 2
gen_ai_server_request_phase_duration_seconds_sum{gen_ai_inference_phase="decode",model_name="tiny"} 7
gen_ai_server_request_phase_duration_seconds_count{gen_ai_inference_phase="decode",model_name="tiny"} 2
gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="prefill",model_name="tiny",le="1"} 1
gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="prefill",model_name="tiny",le="+Inf"} 2
gen_ai_server_request_phase_duration_seconds_sum{gen_ai_inference_phase="prefill",model_name="tiny"} 2.5
gen_ai_server_request_phase_duration_seconds_count{gen_ai_inference_phase="prefill",model_name="tiny"} 2
`,
		},
		{
			name:       "partial support maps one value",
			exposition: phaseExposition,
			signals:    map[string]string{prefillKey: prefillMetric},
			samples: `gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="prefill",model_name="tiny",le="1"} 1
gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="prefill",model_name="tiny",le="+Inf"} 2
gen_ai_server_request_phase_duration_seconds_sum{gen_ai_inference_phase="prefill",model_name="tiny"} 2.5
gen_ai_server_request_phase_duration_seconds_count{gen_ai_inference_phase="prefill",model_name="tiny"} 2
`,
		},
		{
			// Series in one family may carry different label names; Prometheus registries accept that.
			name: "native metrics with different label names",
			exposition: `# TYPE engine:prefill_seconds histogram
engine:prefill_seconds_bucket{model_name="tiny",le="+Inf"} 1
engine:prefill_seconds_sum{model_name="tiny"} 1
engine:prefill_seconds_count{model_name="tiny"} 1
# TYPE engine:decode_seconds histogram
engine:decode_seconds_bucket{engine="0",model_name="tiny",le="+Inf"} 2
engine:decode_seconds_sum{engine="0",model_name="tiny"} 4
engine:decode_seconds_count{engine="0",model_name="tiny"} 2
`,
			signals: map[string]string{prefillKey: prefillMetric, decodeKey: decodeMetric},
			samples: `gen_ai_server_request_phase_duration_seconds_bucket{engine="0",gen_ai_inference_phase="decode",model_name="tiny",le="+Inf"} 2
gen_ai_server_request_phase_duration_seconds_sum{engine="0",gen_ai_inference_phase="decode",model_name="tiny"} 4
gen_ai_server_request_phase_duration_seconds_count{engine="0",gen_ai_inference_phase="decode",model_name="tiny"} 2
gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="prefill",model_name="tiny",le="+Inf"} 1
gen_ai_server_request_phase_duration_seconds_sum{gen_ai_inference_phase="prefill",model_name="tiny"} 1
gen_ai_server_request_phase_duration_seconds_count{gen_ai_inference_phase="prefill",model_name="tiny"} 1
`,
		},
		{
			name:       "one native metric with its own stage label",
			exposition: stagedExposition,
			signals:    map[string]string{prefillKey: `engine:phase_seconds{stage="prefill"}`, decodeKey: `engine:phase_seconds{stage="decode"}`},
			samples: `gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="decode",stage="decode",le="1"} 0
gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="decode",stage="decode",le="+Inf"} 1
gen_ai_server_request_phase_duration_seconds_sum{gen_ai_inference_phase="decode",stage="decode"} 3
gen_ai_server_request_phase_duration_seconds_count{gen_ai_inference_phase="decode",stage="decode"} 1
gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="prefill",stage="prefill",le="1"} 1
gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="prefill",stage="prefill",le="+Inf"} 1
gen_ai_server_request_phase_duration_seconds_sum{gen_ai_inference_phase="prefill",stage="prefill"} 0.5
gen_ai_server_request_phase_duration_seconds_count{gen_ai_inference_phase="prefill",stage="prefill"} 1
`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			prof := &profile.Profile{Name: queryEngineName, Signals: test.signals}
			c, err := New(context.Background(), fakeScraper{exposition: test.exposition}, prof, testScrapeTimeout)
			require.NoError(t, err)
			require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(phaseHelp+test.samples)))
		})
	}
}

func TestCollectRejectsNativeLabelClashingWithAttribute(t *testing.T) {
	exposition := `# TYPE engine:prefill_seconds histogram
engine:prefill_seconds_bucket{gen_ai_inference_phase="native",le="+Inf"} 1
engine:prefill_seconds_sum{gen_ai_inference_phase="native"} 1
engine:prefill_seconds_count{gen_ai_inference_phase="native"} 1
` + phaseExposition[len("# TYPE engine:prefill_seconds histogram\n"):]
	var logs strings.Builder
	logger := funcr.New(func(_, message string) { logs.WriteString(message) }, funcr.Options{})
	prof := &profile.Profile{Name: queryEngineName, Signals: map[string]string{
		prefillKey: `engine:prefill_seconds{gen_ai_inference_phase="native"}`,
		decodeKey:  decodeMetric,
	}}
	c, err := New(context.Background(), fakeScraper{exposition: exposition}, prof, testScrapeTimeout, WithLogger(logger))
	require.NoError(t, err)
	// The clashing mapping is dropped; the other mapping of the same signal still emits.
	want := phaseHelp + `gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="decode",model_name="tiny",le="1"} 0
gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="decode",model_name="tiny",le="+Inf"} 2
gen_ai_server_request_phase_duration_seconds_sum{gen_ai_inference_phase="decode",model_name="tiny"} 7
gen_ai_server_request_phase_duration_seconds_count{gen_ai_inference_phase="decode",model_name="tiny"} 2
`
	require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(want)))
	require.Contains(t, logs.String(), "clashes with the contract attribute")
}

func TestNewRejectsInvalidSignalKeys(t *testing.T) {
	tests := []struct{ key, errorText string }{
		{"gen_ai.server.request.phase.duration", "requires attribute"},
		{`gen_ai.server.request.phase.duration{"gen_ai.inference.phase"!="queue"}`, "only '=' is allowed"},
		{`gen_ai.server.request.running{"gen_ai.inference.phase"="queue"}`, "has no attribute"},
	}
	for _, test := range tests {
		t.Run(test.key, func(t *testing.T) {
			prof := &profile.Profile{Name: queryEngineName, Signals: map[string]string{test.key: "engine:requests"}}
			_, err := New(context.Background(), fakeScraper{}, prof, testScrapeTimeout)
			require.ErrorContains(t, err, test.errorText)
			require.ErrorContains(t, err, "profile '"+queryEngineName+"'")
		})
	}
}

func TestNewRejectsUndeclaredAttribute(t *testing.T) {
	// profile.Mappings never returns this, but the translator must not emit a label the contract does not declare.
	_, err := newMapping(profile.Mapping{
		Signal:     contract.Signals[queryRunningSignal],
		Attributes: map[string]string{contract.RequestPhaseAttribute: "queue"},
		PromQL:     "engine:requests",
	})
	require.ErrorContains(t, err, "has no attribute")
}

func TestCollectRejectsDuplicateSeriesAcrossMappings(t *testing.T) {
	// A valid profile cannot produce two mappings with the same attribute values, so build them by hand
	// to check that series are deduplicated across all mappings of a signal, not just within one.
	signal := contract.Signals[contract.RequestPhaseDurationSignal]
	newPrefill := func(promQL string) mapping {
		m, err := newMapping(profile.Mapping{
			Signal:     signal,
			Attributes: map[string]string{contract.RequestPhaseAttribute: "prefill"},
			PromQL:     promQL,
		})
		require.NoError(t, err)
		return m
	}
	var logs strings.Builder
	logger := funcr.New(func(_, message string) { logs.WriteString(message) }, funcr.Options{})
	c := &Collector{
		ctx:      context.Background(),
		scraper:  fakeScraper{exposition: phaseExposition},
		mappings: []mapping{newPrefill(prefillMetric), newPrefill(decodeMetric)},
		timeout:  testScrapeTimeout,
		logger:   logger,
	}
	// The first mapping wins; the second would emit the same label set and is dropped.
	want := phaseHelp + `gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="prefill",model_name="tiny",le="1"} 1
gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="prefill",model_name="tiny",le="+Inf"} 2
gen_ai_server_request_phase_duration_seconds_sum{gen_ai_inference_phase="prefill",model_name="tiny"} 2.5
gen_ai_server_request_phase_duration_seconds_count{gen_ai_inference_phase="prefill",model_name="tiny"} 2
`
	require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(want)))
	require.Contains(t, logs.String(), "duplicate label set")
}

func TestCollectRejectedMappingLeavesNoLabelSets(t *testing.T) {
	// The first mapping selects a valid series and a clashing one, so it is rejected. Its valid series must not
	// count as already emitted, or the second mapping's identical series would be dropped as a duplicate.
	const exposition = `# TYPE engine:ok_seconds histogram
engine:ok_seconds_bucket{model_name="tiny",le="+Inf"} 1
engine:ok_seconds_sum{model_name="tiny"} 1
engine:ok_seconds_count{model_name="tiny"} 1
# TYPE engine:clash_seconds histogram
engine:clash_seconds_bucket{gen_ai_inference_phase="x",le="+Inf"} 1
engine:clash_seconds_sum{gen_ai_inference_phase="x"} 1
engine:clash_seconds_count{gen_ai_inference_phase="x"} 1
# TYPE engine:other_seconds histogram
engine:other_seconds_bucket{model_name="tiny",le="+Inf"} 5
engine:other_seconds_sum{model_name="tiny"} 5
engine:other_seconds_count{model_name="tiny"} 5
`
	signal := contract.Signals[contract.RequestPhaseDurationSignal]
	newPrefill := func(promQL string) mapping {
		m, err := newMapping(profile.Mapping{
			Signal:     signal,
			Attributes: map[string]string{contract.RequestPhaseAttribute: "prefill"},
			PromQL:     promQL,
		})
		require.NoError(t, err)
		return m
	}
	c := &Collector{
		ctx:     context.Background(),
		scraper: fakeScraper{exposition: exposition},
		mappings: []mapping{
			newPrefill(`{__name__=~"engine:(ok|clash)_seconds"}`),
			newPrefill("engine:other_seconds"),
		},
		timeout: testScrapeTimeout,
		logger:  logr.Discard(),
	}
	want := phaseHelp + `gen_ai_server_request_phase_duration_seconds_bucket{gen_ai_inference_phase="prefill",model_name="tiny",le="+Inf"} 5
gen_ai_server_request_phase_duration_seconds_sum{gen_ai_inference_phase="prefill",model_name="tiny"} 5
gen_ai_server_request_phase_duration_seconds_count{gen_ai_inference_phase="prefill",model_name="tiny"} 5
`
	// Families are visited in map order, so repeat to cover the order where the valid series comes first.
	for range 20 {
		require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(want)))
	}
}
