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

package contract

import (
	"testing"

	"github.com/prometheus/otlptranslator"
	"k8s.io/component-base/metrics"
)

func TestPrometheusName(t *testing.T) {
	tests := map[string]struct {
		signal string
		want   string
	}{
		"request duration gets unit suffix": {"gen_ai.server.request.duration", "gen_ai_server_request_duration_seconds"},
		"time to first token":               {"gen_ai.server.time_to_first_token", "gen_ai_server_time_to_first_token_seconds"},
		"unit gauge has no suffix":          {"gen_ai.server.request.queued", "gen_ai_server_request_queued"},
		"ratio gauge gets ratio suffix":     {"gen_ai.server.kv_cache.utilization", "gen_ai_server_kv_cache_utilization_ratio"},
		"counter gets total suffix":         {"gen_ai.server.usage.input_tokens", "gen_ai_server_usage_input_tokens_total"},
		"counter with a nested namespace":   {"gen_ai.server.usage.cache_read.input_tokens", "gen_ai_server_usage_cache_read_input_tokens_total"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			signal, ok := Signals[tc.signal]
			if !ok {
				t.Fatalf("signal %s is not registered", tc.signal)
			}
			if got := signal.PrometheusName; got != tc.want {
				t.Errorf("PrometheusName = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestDescriptionHasStability(t *testing.T) {
	signal := Signals["gen_ai.server.request.queued"]
	want := "[ALPHA] Number of requests admitted by the server but not yet scheduled into a batch."
	if got := signal.Description; got != want {
		t.Errorf("Description = %q, want %q", got, want)
	}
}

func TestCounterSignal(t *testing.T) {
	signal, err := newSignal("gen_ai.server.test.tokens", "{token}", otlptranslator.MetricTypeMonotonicCounter, "Test token counter.", metrics.ALPHA)
	if err != nil {
		t.Fatal(err)
	}
	if signal.PrometheusName != "gen_ai_server_test_tokens_total" || signal.MetricTypeName != "counter" {
		t.Errorf("PrometheusName = %s, MetricTypeName = %s; want gen_ai_server_test_tokens_total, counter", signal.PrometheusName, signal.MetricTypeName)
	}
}
