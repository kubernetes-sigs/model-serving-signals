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
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/otlptranslator"
	"sigs.k8s.io/model-serving-signals/pkg/contract"
	"sigs.k8s.io/model-serving-signals/pkg/profile"
)

const (
	testScrapeTimeout = 5 * time.Second

	vllmExpositionTiny = `# HELP vllm:e2e_request_latency_seconds Histogram of e2e request latency in seconds.
# TYPE vllm:e2e_request_latency_seconds histogram
vllm:e2e_request_latency_seconds_bucket{model_name="tiny",le="0.5"} 1
vllm:e2e_request_latency_seconds_bucket{model_name="tiny",le="1.0"} 2
vllm:e2e_request_latency_seconds_bucket{model_name="tiny",le="+Inf"} 3
vllm:e2e_request_latency_seconds_count{model_name="tiny"} 3
vllm:e2e_request_latency_seconds_sum{model_name="tiny"} 4.5
`

	vllmKVCacheExposition = `# HELP vllm:kv_cache_usage_perc KV-cache usage. 1 means 100 percent usage.
# TYPE vllm:kv_cache_usage_perc gauge
vllm:kv_cache_usage_perc{engine="0",model_name="tiny"} 0.25
`

	vllmPromptTokensExposition = `# HELP vllm:prompt_tokens_total Number of prefill tokens processed.
# TYPE vllm:prompt_tokens_total counter
vllm:prompt_tokens_total{engine="0",model_name="tiny"} 42
`
)

var (
	vllmProfile = &profile.Profile{
		Name: "vllm",
		Signals: map[string]string{
			"gen_ai.server.request.duration": "vllm:e2e_request_latency_seconds",
		},
	}
)

// fakeScraper returns a fixed exposition, as an engine would.
type fakeScraper struct {
	exposition string
	err        error
}

func (f fakeScraper) Scrape(context.Context) (map[string]*dto.MetricFamily, error) {
	if f.err != nil {
		return nil, f.err
	}
	return parse(strings.NewReader(f.exposition))
}

func TestCollectHistogram(t *testing.T) {

	c, err := New(context.Background(), fakeScraper{exposition: vllmExpositionTiny}, vllmProfile, testScrapeTimeout)
	if err != nil {
		t.Fatal(err)
	}
	want := `# HELP gen_ai_server_request_duration_seconds [ALPHA] Generative AI server request duration such as time-to-last byte or last output token.
# TYPE gen_ai_server_request_duration_seconds histogram
gen_ai_server_request_duration_seconds_bucket{model_name="tiny",le="0.5"} 1
gen_ai_server_request_duration_seconds_bucket{model_name="tiny",le="1"} 2
gen_ai_server_request_duration_seconds_bucket{model_name="tiny",le="+Inf"} 3
gen_ai_server_request_duration_seconds_sum{model_name="tiny"} 4.5
gen_ai_server_request_duration_seconds_count{model_name="tiny"} 3
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(want)); err != nil {
		t.Fatal(err)
	}
}

func TestCollectScrapeErrorYieldsNothing(t *testing.T) {
	c, err := New(context.Background(), fakeScraper{err: errors.New("connection refused")}, vllmProfile, testScrapeTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if n := testutil.CollectAndCount(c); n != 0 {
		t.Errorf("collected %d metrics after a scrape failure, want 0", n)
	}
}

func TestCollectGauge(t *testing.T) {
	kvProfile := &profile.Profile{
		Name:    "vllm",
		Signals: map[string]string{"gen_ai.server.kv_cache.utilization": "vllm:kv_cache_usage_perc"},
	}
	c, err := New(context.Background(), fakeScraper{exposition: vllmKVCacheExposition}, kvProfile, testScrapeTimeout)
	if err != nil {
		t.Fatal(err)
	}
	want := `# HELP gen_ai_server_kv_cache_utilization_ratio [ALPHA] Fraction of the device KV cache in use by requests, from 0 to 1. Engines may count in fixed-size blocks or tokens; a partly filled block counts as used. Cached entries that can be evicted count as free. When an engine reports several series (for example per KV pool or data-parallel rank), combine them with max, not sum.
# TYPE gen_ai_server_kv_cache_utilization_ratio gauge
gen_ai_server_kv_cache_utilization_ratio{engine="0",model_name="tiny"} 0.25
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(want)); err != nil {
		t.Fatal(err)
	}
}

// testCounterSignal stands in for a contract counter, since the contract does not define one yet.
var testCounterSignal = &contract.Signal{
	Metric: otlptranslator.Metric{
		Name: "gen_ai.server.test.tokens",
		Unit: "{token}",
		Type: otlptranslator.MetricTypeMonotonicCounter,
	},
	Description:    "[ALPHA] Test token counter.",
	PrometheusName: "gen_ai_server_test_tokens_total",
	MetricTypeName: "counter",
}

func TestCollectCounter(t *testing.T) {
	// New resolves the signals in contract.Signals, so the test counter joins them for this test.
	contract.Signals[testCounterSignal.Name] = testCounterSignal
	t.Cleanup(func() { delete(contract.Signals, testCounterSignal.Name) })
	counterProfile := &profile.Profile{
		Name:    vllmProfile.Name,
		Signals: map[string]string{testCounterSignal.Name: "vllm:prompt_tokens_total"},
	}
	c, err := New(context.Background(), fakeScraper{exposition: vllmPromptTokensExposition}, counterProfile, testScrapeTimeout)
	if err != nil {
		t.Fatal(err)
	}
	want := `# HELP gen_ai_server_test_tokens_total [ALPHA] Test token counter.
# TYPE gen_ai_server_test_tokens_total counter
gen_ai_server_test_tokens_total{engine="0",model_name="tiny"} 42
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(want)); err != nil {
		t.Fatal(err)
	}
}

func TestCounterRejectsNativeGauge(t *testing.T) {
	m, err := newMapping(profile.Mapping{Signal: testCounterSignal, PromQL: "vllm:kv_cache_usage_perc"})
	if err != nil {
		t.Fatal(err)
	}
	families, err := parse(strings.NewReader(vllmKVCacheExposition))
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.selectMetrics(families, map[string]struct{}{})
	if err == nil || !strings.Contains(err.Error(), "is a 'GAUGE', which cannot provide 'counter' signal") {
		t.Errorf("selectMetrics error = %v, want the native gauge rejected for a counter signal", err)
	}
}
