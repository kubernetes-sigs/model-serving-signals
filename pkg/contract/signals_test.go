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

// TestNewSignal checks the names and the description that newSignal builds.
// The signals registered in the contract are locked by TestSignalsGolden.
func TestNewSignal(t *testing.T) {
	tests := map[string]struct {
		name               string
		unit               string
		metricType         otlptranslator.MetricType
		wantPrometheusName string
		wantMetricTypeName string
	}{
		"request duration gets unit suffix": {"gen_ai.server.request.duration", "s", otlptranslator.MetricTypeHistogram, "gen_ai_server_request_duration_seconds", "histogram"},
		"time to first token":               {"gen_ai.server.time_to_first_token", "s", otlptranslator.MetricTypeHistogram, "gen_ai_server_time_to_first_token_seconds", "histogram"},
		"unit gauge has no suffix":          {"gen_ai.server.request.queued", "{request}", otlptranslator.MetricTypeGauge, "gen_ai_server_request_queued", "gauge"},
		"ratio gauge gets ratio suffix":     {"gen_ai.server.kv_cache.utilization", "1", otlptranslator.MetricTypeGauge, "gen_ai_server_kv_cache_utilization_ratio", "gauge"},
		"counter gets total suffix":         {"gen_ai.server.test.tokens", "{token}", otlptranslator.MetricTypeMonotonicCounter, "gen_ai_server_test_tokens_total", "counter"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			signal, err := newSignal(tc.name, tc.unit, tc.metricType, "Test signal.", metrics.ALPHA)
			if err != nil {
				t.Fatal(err)
			}
			if got := signal.PrometheusName; got != tc.wantPrometheusName {
				t.Errorf("PrometheusName = %s, want %s", got, tc.wantPrometheusName)
			}
			if got := signal.MetricTypeName; got != tc.wantMetricTypeName {
				t.Errorf("MetricTypeName = %s, want %s", got, tc.wantMetricTypeName)
			}
			if got, want := signal.Description, "[ALPHA] Test signal."; got != want {
				t.Errorf("Description = %q, want %q", got, want)
			}
		})
	}
}
