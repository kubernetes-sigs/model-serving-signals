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
	"github.com/stretchr/testify/require"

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
	require.Contains(t, logs.String(), "Mapping returned no metrics")
	require.Contains(t, logs.String(), queryRunningSignal)
	require.Contains(t, logs.String(), "native")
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
