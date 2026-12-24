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
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/model"
	"github.com/prometheus/otlptranslator"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
	"github.com/stretchr/testify/assert"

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

// checkExporter proves the full scrape -> map -> emit path: for every signal
// the profile declares, the exporter's contract metric must exactly match the
// engine's native metric that feeds it, including its label set.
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
	// The in-flight request keeps adding to the counters, so they are bounded by a second engine scrape.
	nativeAfter, err := engineScraper.Scrape(ctx)
	if err != nil {
		t.Fatalf("scrape engine after the exporter: %v", err)
	}

	for signalName, mapping := range prof.Signals {
		signal, ok := contract.Signals[signalName]
		if !ok {
			t.Errorf("profile maps %q which is not a contract signal", signalName)
			continue
		}
		contractName := signal.PrometheusName

		t.Run(signalName, func(t *testing.T) {
			nativeFam, ok := selectNative(native, parseSelector(t, mapping))
			if !ok {
				t.Fatalf("engine emitted no series matching %q (did the inference requests reach it?)", mapping)
			}
			contractFam, ok := emitted[contractName]
			if !ok {
				t.Fatalf("exporter did not emit contract metric %q", contractName)
			}
			if signal.Type == otlptranslator.MetricTypeMonotonicCounter {
				nativeAfterFam, _ := selectNative(nativeAfter, parseSelector(t, mapping))
				if err := checkCounter(nativeFam, contractFam, nativeAfterFam); err != nil {
					t.Error(err)
				}
				return
			}
			compareFamilies(t, signal, nativeFam, contractFam)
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

// checkCounter reports the emitted series that do not lie between two native scrapes, one taken before the exporter's
// scrape and one after it.
func checkCounter(before, emitted, after *dto.MetricFamily) error {
	b, e, a := seriesByLabels(before), seriesByLabels(emitted), seriesByLabels(after)
	if native, got := sortedKeys(b), sortedKeys(e); !slices.Equal(native, got) {
		return fmt.Errorf("label sets differ: native %v, exporter %v", native, got)
	}
	var errs []error
	for _, key := range sortedKeys(e) {
		low, got, high := b[key].GetCounter().GetValue(), e[key].GetCounter().GetValue(), a[key].GetCounter().GetValue()
		if got < low || got > high {
			errs = append(errs, fmt.Errorf("{%s} counter is %v in the exporter, but went from %v to %v in the engine", key, got, low, high))
		}
	}
	return errors.Join(errs...)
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
