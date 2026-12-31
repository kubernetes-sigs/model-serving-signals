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
	"fmt"
	"strings"
	"testing"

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

// One request with 10 input tokens, 4 of them cached, and 3 output tokens, as each engine exposes it.
func TestCollectTokenCounters(t *testing.T) {
	const (
		input    = "gen_ai.server.usage.input_tokens"
		cached   = "gen_ai.server.usage.cache_read.input_tokens"
		computed = "gen_ai.server.usage.computed.input_tokens"
		output   = "gen_ai.server.usage.output_tokens"
	)
	tests := []struct {
		profile, exposition string
		want                map[string]string // sample labels and value, by signal
	}{
		{
			profile: "vllm.yaml",
			exposition: `# TYPE vllm:prompt_tokens_total counter
vllm:prompt_tokens_total{engine="0",model_name="m"} 10
# TYPE vllm:prompt_tokens_by_source_total counter
vllm:prompt_tokens_by_source_total{engine="0",model_name="m",source="local_compute"} 6
vllm:prompt_tokens_by_source_total{engine="0",model_name="m",source="local_cache_hit"} 3
vllm:prompt_tokens_by_source_total{engine="0",model_name="m",source="external_kv_transfer"} 1
# TYPE vllm:prompt_tokens_cached_total counter
vllm:prompt_tokens_cached_total{engine="0",model_name="m"} 4
# TYPE vllm:generation_tokens_total counter
vllm:generation_tokens_total{engine="0",model_name="m"} 3
`,
			want: map[string]string{
				input:    `{engine="0",model_name="m"} 10`,
				cached:   `{engine="0",model_name="m"} 4`,
				computed: `{engine="0",model_name="m",source="local_compute"} 6`,
				output:   `{engine="0",model_name="m"} 3`,
			},
		},
		{
			profile: "sglang.yaml",
			exposition: `# TYPE sglang:prefill_effective_tokens_total counter
sglang:prefill_effective_tokens_total{mode="input",model_name="m"} 6
sglang:prefill_effective_tokens_total{mode="device_hit",model_name="m"} 4
sglang:prefill_effective_tokens_total{mode="host_hit",model_name="m"} 0
sglang:prefill_effective_tokens_total{mode="storage_hit",model_name="m"} 0
`,
			want: map[string]string{computed: `{mode="input",model_name="m"} 6`},
		},
		{
			profile: "trt-llm.yaml",
			exposition: `# TYPE trtllm_prompt_tokens_total counter
trtllm_prompt_tokens_total{engine_type="pytorch",model_name="m"} 10
# TYPE trtllm_prompt_cached_tokens_total counter
trtllm_prompt_cached_tokens_total{engine_type="pytorch",model_name="m"} 4
# TYPE trtllm_generation_tokens_total counter
trtllm_generation_tokens_total{engine_type="pytorch",model_name="m"} 3
`,
			want: map[string]string{
				input:  `{engine_type="pytorch",model_name="m"} 10`,
				cached: `{engine_type="pytorch",model_name="m"} 4`,
				output: `{engine_type="pytorch",model_name="m"} 3`,
			},
		},
	}
	for _, test := range tests {
		t.Run(test.profile, func(t *testing.T) {
			prof, err := profile.New("../../config/profiles/" + test.profile)
			require.NoError(t, err)
			c, err := New(context.Background(), fakeScraper{exposition: test.exposition}, prof, testScrapeTimeout)
			require.NoError(t, err)
			var want strings.Builder
			for name, sample := range test.want {
				signal := contract.Signals[name]
				fmt.Fprintf(&want, "# HELP %[1]s %[2]s\n# TYPE %[1]s counter\n%[1]s%[3]s\n", signal.PrometheusName, signal.Description, sample)
			}
			require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(want.String())))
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
