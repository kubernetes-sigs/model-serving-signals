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

// Package e2e verifies the metrics exporter end to end against simulated
// inference engines. hack/test-e2e.sh creates a kind cluster and loads the
// images; this test does the rest. For each engine in E2E_ENGINES it deploys the
// Dynamo mocker + exporter pod, reaches it through the API server's port-forward,
// drives inference load, and checks every contract signal against the native
// metric that feeds it.
//
// The test controls timing: it first lets a batch of requests complete
// (populating histograms), then holds one request in-flight so the running
// gauge is non-zero while both endpoints are scraped.
//
// The test is engine-agnostic: the engine profile is the only source of truth
// for which native metric maps to which contract signal, so adding an engine
// means adding a profile, not changing this code.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
	"sigs.k8s.io/model-serving-signals/pkg/profile"
	"sigs.k8s.io/model-serving-signals/pkg/translator"
)

const (
	// go test runs in the package directory.
	profilesDir    = "../../config/profiles"
	defaultEngines = "vllm sglang trt-llm"
	warmupCount    = 5
	scrapeTimeout  = 5 * time.Second
)

// TestExporterMatchesEngine runs the check once per engine. Engines run one at
// a time because they share the pod name and the cluster.
func TestExporterMatchesEngine(t *testing.T) {
	c := newCluster(t)
	engines := os.Getenv("E2E_ENGINES")
	if engines == "" {
		engines = defaultEngines
	}
	for _, engine := range strings.Fields(engines) {
		t.Run(engine, func(t *testing.T) {
			prof, err := profile.New(filepath.Join(profilesDir, engine+".yaml"))
			if err != nil {
				t.Fatalf("load profile: %v", err)
			}
			pod := mockerPod(t, engine)
			c.deploy(t, pod)

			ep := c.endpoints(t, pod.Name)
			waitServable(t, ep, mockerModel)
			checkExporter(t, prof, ep, mockerModel)
		})
	}
}

func TestRealEngine(t *testing.T) {
	engine := os.Getenv("E2E_REAL_ENGINE")
	if engine == "" {
		t.Skip("E2E_REAL_ENGINE is unset; run `make test-e2e-gpu`")
	}
	pod := os.Getenv("E2E_REAL_POD")
	if pod == "" {
		t.Fatal("E2E_REAL_POD is unset; the harness must pass the deployed pod name")
	}
	model := os.Getenv("E2E_REAL_MODEL")
	if model == "" {
		t.Fatal("E2E_REAL_MODEL is unset; the harness must pass the served model name")
	}

	c := newCluster(t) // skips unless E2E_KUBE_CONTEXT is set
	prof, err := profile.New(filepath.Join(profilesDir, engine+".yaml"))
	if err != nil {
		t.Fatalf("load profile for %q: %v", engine, err)
	}
	ep := c.endpointsWithPorts(t, pod, endpointPorts{
		inference:     envPort(t, "E2E_REAL_INFERENCE_PORT", 8000),
		engineMetrics: envPort(t, "E2E_REAL_ENGINE_METRICS_PORT", 8000),
		exporter:      envPort(t, "E2E_REAL_EXPORTER_PORT", 9464),
	})

	waitServable(t, ep, model)
	waitForInference(t, ep, model, 5*time.Minute)
	checkExporter(t, prof, ep, model)
}

// envPort reads a TCP port from the environment, falling back to the default.
func envPort(t *testing.T, name string, fallback int) int {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		t.Fatalf("invalid %s %q: must be a TCP port", name, value)
	}
	return port
}

// checkExporter proves the full scrape -> map -> emit path: for every profile
// mapping, the exporter's contract series must exactly match the engine's
// native metric that feeds it, including its label set. For signals with
// attributes, each mapping is checked against its own slice of the family.
func checkExporter(t *testing.T, prof *profile.Profile, ep endpoints, model string) {
	t.Helper()
	if len(prof.Signals) == 0 {
		t.Fatal("profile declares no signals")
	}
	engineScraper := translator.NewHTTPScraperWithClient(ep.client, ep.host, ep.ports.engineMetrics, metricsPath)
	exporterScraper := translator.NewHTTPScraperWithClient(ep.client, ep.host, ep.ports.exporter, metricsPath)
	completionsURL := ep.inferenceURL("/v1/completions")

	// Phase 1: let a batch of requests complete so histograms are populated.
	for i := 0; i < warmupCount; i++ {
		if err := infer(t.Context(), ep.client, completionsURL, model, 16); err != nil {
			t.Fatalf("warmup inference request: %v", err)
		}
	}

	// Phase 2: hold one request in-flight so the running gauge is > 0, then
	// scrape both endpoints as close together as possible.
	var wg sync.WaitGroup
	wg.Add(1)
	inflightCtx, cancelInflight := context.WithCancel(t.Context())
	defer func() { cancelInflight(); wg.Wait() }()
	go func() {
		defer wg.Done()
		// The mocker's slowed decode keeps this request running long enough to observe.
		_ = infer(inflightCtx, ep.client, completionsURL, model, 256)
	}()

	const runningSignal = "gen_ai.server.request.running"
	runningNative, ok := prof.Signals[runningSignal]
	if !ok {
		t.Fatalf("profile does not map %q; cannot gate on in-flight requests", runningSignal)
	}
	waitForRunning(t, engineScraper, parseSelector(t, runningNative), scrapeTimeout)

	ctx, cancel := context.WithTimeout(t.Context(), scrapeTimeout)
	defer cancel()
	native, err := engineScraper.Scrape(ctx)
	if err != nil {
		t.Fatalf("scrape engine: %v", err)
	}
	emitted, err := exporterScraper.Scrape(ctx)
	if err != nil {
		t.Fatalf("scrape exporter: %v", err)
	}

	mappings, err := prof.Mappings()
	if err != nil {
		t.Fatalf("profile mappings: %v", err)
	}
	for _, m := range mappings {
		t.Run(mappingName(m), func(t *testing.T) {
			nativeFam, ok := selectNative(native, parseSelector(t, m.PromQL))
			if !ok {
				t.Fatalf("engine emitted no series matching %q (did the inference requests reach it?)", m.PromQL)
			}
			contractFam, ok := emitted[m.Signal.PrometheusName]
			if !ok {
				t.Fatalf("exporter did not emit contract metric %q", m.Signal.PrometheusName)
			}
			mappingFam, err := mappingSeries(m, contractFam)
			if err != nil {
				t.Fatal(err)
			}
			compareFamilies(t, m.Signal, nativeFam, mappingFam)
		})
	}
}

// waitForRunning polls the engine until the series the running mapping selects sum to > 0, so the
// in-flight request is actually observable before the test scrapes.
func waitForRunning(t *testing.T, scraper translator.Scraper, selector *parser.VectorSelector, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		families, err := scraper.Scrape(ctx)
		cancel()
		if err == nil {
			if fam, ok := selectNative(families, selector); ok && gaugeTotal(fam) > 0 {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q > 0; no request stayed in-flight", selector)
}

// parseSelector parses a profile mapping as the instant-vector selector the translator accepts.
func parseSelector(t *testing.T, mapping string) *parser.VectorSelector {
	t.Helper()
	expr, err := parser.NewParser(parser.Options{}).ParseExpr(mapping)
	if err != nil {
		t.Fatalf("parse mapping %q: %v", mapping, err)
	}
	selector, ok := expr.(*parser.VectorSelector)
	if !ok {
		t.Fatalf("mapping %q is not an instant-vector selector", mapping)
	}
	return selector
}

// selectNative returns the native series a mapping selects, so the comparison sees exactly what the exporter
// should translate.
// An absent label matches the empty string, as in PromQL.
func selectNative(families map[string]*dto.MetricFamily, selector *parser.VectorSelector) (*dto.MetricFamily, bool) {
	var selected *dto.MetricFamily
	for name, family := range families {
		if selector.Name != "" && name != selector.Name {
			continue
		}
		for _, m := range family.GetMetric() {
			ls := map[string]string{model.MetricNameLabel: name}
			for _, l := range m.GetLabel() {
				ls[l.GetName()] = l.GetValue()
			}
			if !matchesAll(selector.LabelMatchers, ls) {
				continue
			}
			if selected == nil {
				selected = &dto.MetricFamily{Name: family.Name, Help: family.Help, Type: family.Type}
			}
			selected.Metric = append(selected.Metric, m)
		}
	}
	return selected, selected != nil
}

func matchesAll(matchers []*labels.Matcher, ls map[string]string) bool {
	for _, matcher := range matchers {
		if !matcher.Matches(ls[matcher.Name]) {
			return false
		}
	}
	return true
}

// infer sends a single completion request to the frontend.
func infer(ctx context.Context, client *http.Client, completionsURL, model string, maxTokens int) error {
	body, _ := json.Marshal(map[string]any{
		"model":      model,
		"prompt":     "hello",
		"max_tokens": maxTokens,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, completionsURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %s from %s", resp.Status, completionsURL)
	}
	return nil
}

const (
	inferenceAttemptTimeout = 30 * time.Second
	inferenceRetryInterval  = time.Second
	inferenceResponseLimit  = 1 << 20
)

func waitForInference(t *testing.T, ep endpoints, model string, timeout time.Duration) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()

	var lastDetail string
	for {
		attemptCtx, cancelAttempt := context.WithTimeout(ctx, inferenceAttemptTimeout)
		ready, detail, err := inferenceReadyAttempt(attemptCtx, ep, model)
		cancelAttempt()

		if err != nil {
			t.Fatalf("inference readiness probe failed: %v", err)
		}
		if ready {
			return
		}
		lastDetail = detail

		timer := time.NewTimer(inferenceRetryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			t.Fatalf(
				"model %q did not complete inference within %s; last attempt: %s",
				model,
				timeout,
				lastDetail,
			)
		case <-timer.C:
		}
	}
}

func inferenceReadyAttempt(
	ctx context.Context,
	ep endpoints,
	model string,
) (ready bool, retryDetail string, err error) {
	requestBody, err := json.Marshal(map[string]any{
		"model":      model,
		"prompt":     "readiness probe",
		"max_tokens": 1,
	})
	if err != nil {
		return false, "", fmt.Errorf("marshal inference probe: %w", err)
	}

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		ep.inferenceURL("/v1/completions"),
		bytes.NewReader(requestBody),
	)
	if err != nil {
		return false, "", fmt.Errorf("create inference probe: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := ep.client.Do(req)
	if err != nil {
		// During startup, the endpoint may not yet accept connections.
		return false, err.Error(), nil
	}
	defer func() { _ = resp.Body.Close() }()

	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, inferenceResponseLimit))
	if err != nil {
		return false, err.Error(), nil
	}

	detail := strings.TrimSpace(string(responseBody))
	if len(detail) > 512 {
		detail = detail[:512]
	}

	if resp.StatusCode >= http.StatusInternalServerError {
		return false, fmt.Sprintf("HTTP %s: %s", resp.Status, detail), nil
	}
	if resp.StatusCode != http.StatusOK {
		return false, "", fmt.Errorf("inference probe returned HTTP %s: %s", resp.Status, detail)
	}

	var result struct {
		Choices []struct {
			FinishReason *string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(responseBody, &result); err != nil {
		return false, "", fmt.Errorf("decode inference response: %w", err)
	}
	if len(result.Choices) == 0 || result.Choices[0].FinishReason == nil {
		return false, "", fmt.Errorf("HTTP 200 response had no completed choice: %s", detail)
	}

	return true, "", nil
}

// compareFamilies asserts the emitted contract family carries exactly the
// native family's series, matched by label set, with identical values. The
// exporter carries native labels over unchanged, so every native series must
// have a counterpart. Engines may split one metric into several series (for
// example SGLang's is_streaming label), so series are compared one by one
// rather than assuming a single series per family.
func compareFamilies(t *testing.T, signal *contract.Signal, native, emitted *dto.MetricFamily) {
	t.Helper()
	n, e := seriesByLabels(native), seriesByLabels(emitted)
	if !assert.ElementsMatch(t, sortedKeys(n), sortedKeys(e), "label sets differ between native and exporter") {
		return
	}
	for key, nm := range n {
		compareSeries(t, signal, key, nm, e[key])
	}
}

// mappingName names a mapping's subtest after its signal and attribute values, e.g.
// gen_ai.server.request.phase.duration{gen_ai.inference.phase=prefill}.
func mappingName(m profile.Mapping) string {
	if len(m.Attributes) == 0 {
		return m.Signal.Name
	}
	pairs := make([]string, 0, len(m.Attributes))
	for name, value := range m.Attributes {
		pairs = append(pairs, name+"="+value)
	}
	sort.Strings(pairs)
	return m.Signal.Name + "{" + strings.Join(pairs, ",") + "}"
}

// mappingSeries returns the series of an emitted contract family that one mapping produced. Mappings of a
// signal with attributes share one family, so it keeps the series whose attribute labels match the mapping
// and drops those labels, leaving the native label set for compareFamilies.
func mappingSeries(m profile.Mapping, emitted *dto.MetricFamily) (*dto.MetricFamily, error) {
	want := make(map[string]string, len(m.Attributes))
	for name, value := range m.Attributes {
		attribute, ok := m.Signal.Attribute(name)
		if !ok {
			return nil, fmt.Errorf("signal %q has no attribute %q", m.Signal.Name, name)
		}
		want[attribute.PrometheusName] = value
	}
	selected := &dto.MetricFamily{Name: emitted.Name, Help: emitted.Help, Type: emitted.Type}
	for _, metric := range emitted.GetMetric() {
		matched := 0
		labels := make([]*dto.LabelPair, 0, len(metric.GetLabel()))
		for _, l := range metric.GetLabel() {
			value, isAttribute := want[l.GetName()]
			if !isAttribute {
				labels = append(labels, l)
				continue
			}
			if l.GetValue() == value {
				matched++
			}
		}
		if matched != len(want) {
			continue
		}
		selected.Metric = append(selected.Metric, &dto.Metric{
			Label:       labels,
			Gauge:       metric.Gauge,
			Counter:     metric.Counter,
			Summary:     metric.Summary,
			Untyped:     metric.Untyped,
			Histogram:   metric.Histogram,
			TimestampMs: metric.TimestampMs,
		})
	}
	return selected, nil
}

// compareSeries asserts one emitted series equals its native counterpart,
// dispatching on the contract signal's instrument type.
func compareSeries(t *testing.T, signal *contract.Signal, labels string, native, emitted *dto.Metric) {
	t.Helper()
	switch signal.MetricTypeName {
	case "gauge":
		assertEqual(t, fmt.Sprintf("{%s} gauge value", labels), native.GetGauge().GetValue(), emitted.GetGauge().GetValue())
	case "histogram":
		n, e := native.GetHistogram(), emitted.GetHistogram()
		if n == nil || e == nil {
			t.Fatalf("{%s} is not a histogram on both sides", labels)
		}
		assertEqual(t, fmt.Sprintf("{%s} histogram sample count", labels), float64(n.GetSampleCount()), float64(e.GetSampleCount()))
		assertEqual(t, fmt.Sprintf("{%s} histogram sample sum", labels), n.GetSampleSum(), e.GetSampleSum())
		assertBuckets(t, labels, n, e)
	default:
		t.Fatalf("unsupported contract instrument type %q for signal %q", signal.MetricTypeName, signal.Name)
	}
}

// seriesByLabels indexes a family's series by a sorted, stringified label set
// so two families can be compared regardless of series order.
// Empty-valued labels are skipped because Prometheus treats them as absent and the exporter drops them.
func seriesByLabels(fam *dto.MetricFamily) map[string]*dto.Metric {
	series := make(map[string]*dto.Metric, len(fam.GetMetric()))
	for _, m := range fam.GetMetric() {
		pairs := make([]string, 0, len(m.GetLabel()))
		for _, l := range m.GetLabel() {
			if l.GetValue() == "" {
				continue
			}
			pairs = append(pairs, l.GetName()+"="+l.GetValue())
		}
		sort.Strings(pairs)
		series[strings.Join(pairs, ",")] = m
	}
	return series
}

func sortedKeys(m map[string]*dto.Metric) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// gaugeTotal sums the gauge value across all series in a family.
func gaugeTotal(fam *dto.MetricFamily) float64 {
	var total float64
	for _, m := range fam.GetMetric() {
		total += m.GetGauge().GetValue()
	}
	return total
}

// assertBuckets checks the two histograms have identical cumulative buckets.
func assertBuckets(t *testing.T, labels string, native, emitted *dto.Histogram) {
	t.Helper()
	nb, eb := native.GetBucket(), emitted.GetBucket()
	if len(nb) != len(eb) {
		t.Fatalf("{%s} bucket count mismatch: native %d, emitted %d", labels, len(nb), len(eb))
	}
	for i := range nb {
		boundary := nb[i].GetUpperBound()
		if eb[i].GetUpperBound() != boundary {
			t.Errorf("{%s} bucket %d boundary mismatch: native le=%g, emitted le=%g", labels, i, boundary, eb[i].GetUpperBound())
			continue
		}
		assertEqual(t, fmt.Sprintf("{%s} bucket le=%g cumulative count", labels, boundary),
			float64(nb[i].GetCumulativeCount()), float64(eb[i].GetCumulativeCount()))
	}
}

func assertEqual(t *testing.T, what string, want, got float64) {
	t.Helper()
	// Tiny delta for float sums that round-trip through text exposition; integer counts compare exactly within it.
	assert.InDelta(t, want, got, 1e-9, "%s mismatch: native=%v exporter=%v", what, want, got)
}

// phaseFamily is an exporter family with two mappings of the phase signal and one series without the attribute.
const phaseFamily = `# TYPE gen_ai_server_request_phase_duration_seconds gauge
gen_ai_server_request_phase_duration_seconds{gen_ai_inference_phase="prefill",model_name="tiny"} 1
gen_ai_server_request_phase_duration_seconds{gen_ai_inference_phase="decode",model_name="tiny"} 2
gen_ai_server_request_phase_duration_seconds{model_name="tiny"} 3
`

func TestMappingSeries(t *testing.T) {
	phase := contract.Signals[contract.RequestPhaseDurationSignal]
	running := contract.Signals["gen_ai.server.request.running"]

	tests := []struct {
		name        string
		mapping     profile.Mapping
		expected    map[string]float64 // label set without attributes -> value
		expectedErr string
	}{
		{
			name:     "signal without attributes keeps every series",
			mapping:  profile.Mapping{Signal: running, Attributes: map[string]string{}},
			expected: map[string]float64{"gen_ai_inference_phase=prefill,model_name=tiny": 1, "gen_ai_inference_phase=decode,model_name=tiny": 2, "model_name=tiny": 3},
		},
		{
			name:     "keeps the mapping's series and drops the attribute label",
			mapping:  profile.Mapping{Signal: phase, Attributes: map[string]string{contract.RequestPhaseAttribute: "decode"}},
			expected: map[string]float64{"model_name=tiny": 2},
		},
		{
			name:     "no series for an unmapped value",
			mapping:  profile.Mapping{Signal: phase, Attributes: map[string]string{contract.RequestPhaseAttribute: "queue"}},
			expected: map[string]float64{},
		},
		{
			name:        "attribute the signal does not declare",
			mapping:     profile.Mapping{Signal: running, Attributes: map[string]string{contract.RequestPhaseAttribute: "queue"}},
			expectedErr: "has no attribute",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parser := expfmt.NewTextParser(model.UTF8Validation)
			families, err := parser.TextToMetricFamilies(strings.NewReader(phaseFamily))
			require.NoError(t, err)

			got, err := mappingSeries(test.mapping, families["gen_ai_server_request_phase_duration_seconds"])

			if test.expectedErr != "" {
				require.ErrorContains(t, err, test.expectedErr)
				return
			}
			require.NoError(t, err)
			values := map[string]float64{}
			for key, m := range seriesByLabels(got) {
				values[key] = m.GetGauge().GetValue()
			}
			require.Equal(t, test.expected, values)
		})
	}
}

func TestMappingName(t *testing.T) {
	phase := contract.Signals[contract.RequestPhaseDurationSignal]
	running := contract.Signals["gen_ai.server.request.running"]

	require.Equal(t, "gen_ai.server.request.running", mappingName(profile.Mapping{Signal: running, Attributes: map[string]string{}}))
	require.Equal(t, "gen_ai.server.request.phase.duration{gen_ai.inference.phase=prefill}",
		mappingName(profile.Mapping{Signal: phase, Attributes: map[string]string{contract.RequestPhaseAttribute: "prefill"}}))
}
