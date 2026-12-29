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

// Package e2e verifies the metrics exporter end to end against simulated or
// real inference engines. hack/test-e2e.sh selects the cluster, a new kind
// cluster or the current kubeconfig context; this test does the rest. It
// deploys the YAML files in E2E_MANIFEST_DIR (engine + exporter), reaches their
// Service with curl from a client pod, drives inference load, and checks every
// contract signal in the profile E2E_PROFILE against the native metric that
// feeds it.
//
// The test controls timing: it first lets a batch of requests complete
// (populating histograms), then holds one request in-flight so the running
// gauge is non-zero while both endpoints are scraped.
//
// The test is engine-agnostic: the engine profile is the only source of truth
// for which native metric maps to which contract signal, so adding an engine
// means adding a profile and a manifest directory, not changing this code.
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/util/wait"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
	"sigs.k8s.io/model-serving-signals/pkg/profile"
	"sigs.k8s.io/model-serving-signals/pkg/translator"
)

const (
	// curlClientDir holds the curl client pod the test sends its requests from.
	curlClientDir = "../testdata"
	warmupCount   = 5
	scrapeTimeout = 5 * time.Second
	// A real engine lists its model before it can serve it.
	inferenceTimeout = 10 * time.Minute
)

// TestExporterMatchesEngine deploys the manifests in E2E_MANIFEST_DIR, checks
// the exporter against the engine profile in E2E_PROFILE, and deletes them.
// Both are paths, absolute or relative to this package's directory.
func TestExporterMatchesEngine(t *testing.T) {
	c := newCluster(t)
	p, err := profile.New(requireEnv(t, "E2E_PROFILE"))
	if err != nil {
		t.Fatalf("load profile: %v", err)
	}
	manifests := loadManifestsFromDir(t, requireEnv(t, "E2E_MANIFEST_DIR"))
	curlManifests := loadManifestsFromDir(t, curlClientDir)
	t.Cleanup(func() { c.cleanup(t, curlManifests) })
	c.deploy(t, curlManifests)

	t.Cleanup(func() { c.cleanup(t, manifests) })
	c.deploy(t, manifests)

	ep := c.serviceEndpoints(t, manifests)
	model := waitForModel(t, ep)
	waitForInference(t, ep, model, inferenceTimeout)
	checkExporter(t, p, ep, model)
}

// waitForInference polls until a completion request succeeds.
func waitForInference(t *testing.T, ep endpoints, model string, timeout time.Duration) {
	t.Helper()
	var lastErr error
	err := wait.PollUntilContextTimeout(t.Context(), time.Second, timeout, true, func(ctx context.Context) (bool, error) {
		lastErr = infer(ctx, ep, model, 1)
		return lastErr == nil, nil
	})
	if err != nil {
		t.Fatalf("model '%s' did not complete inference within '%s'; last attempt error: %v", model, timeout, lastErr)
	}
}

// infer sends a single chat completion request to the frontend.
func infer(ctx context.Context, ep endpoints, model string, maxTokens int) error {
	body, _ := json.Marshal(map[string]any{
		"model":      model,
		"messages":   []map[string]string{{"role": "user", "content": "hello"}},
		"max_tokens": maxTokens,
	})
	_, err := ep.cluster.curl(ctx, ep.inferenceURL("/v1/chat/completions"), body)
	return err
}

// checkExporter proves the full scrape -> map -> emit path: for every signal
// the profile declares, the exporter's contract metric must exactly match the
// engine's native metric that feeds it, including its label set.
func checkExporter[T runner[T]](t T, prof *profile.Profile, ep endpoints, model string) {
	t.Helper()
	if len(prof.Signals) == 0 {
		t.Fatalf("profile declares no signals")
	}

	// The exporter refuses to start with a mapping it does not support, so this check must not evaluate one either.
	// Building the collector only validates the profile, so it needs no scraper.
	if _, err := translator.New(t.Context(), nil, prof, scrapeTimeout); err != nil {
		t.Fatalf("the exporter refuses this profile: %v", err)
	}

	// Phase 1: let a batch of requests complete so histograms are populated.
	for range warmupCount {
		if err := infer(t.Context(), ep, model, 16); err != nil {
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
		_ = infer(inflightCtx, ep, model, 256)
	}()

	const runningSignal = "gen_ai.server.request.running"
	runningNative, ok := prof.Signals[runningSignal]
	if !ok {
		t.Fatalf("profile does not map '%s'; cannot gate on in-flight requests", runningSignal)
	}
	waitForRunning(t, ep, runningNative, scrapeTimeout)

	ctx, cancel := context.WithTimeout(t.Context(), scrapeTimeout)
	defer cancel()
	native, err := ep.scrape(ctx, ep.engineMetricsURL())
	if err != nil {
		t.Fatalf("scrape engine: %v", err)
	}
	emitted, err := ep.scrape(ctx, ep.exporterMetricsURL())
	if err != nil {
		t.Fatalf("scrape exporter: %v", err)
	}

	for signalName, mapping := range prof.Signals {
		signal, ok := contract.Signals[signalName]
		if !ok {
			t.Errorf("profile maps '%s' which is not a contract signal", signalName)
			continue
		}
		contractName := signal.PrometheusName

		t.Run(signalName, func(t T) {
			nativeFam, ok, err := selectMapping(native, mappingTerms(t, mapping))
			if err != nil {
				t.Fatalf("evaluate mapping '%s': %v", mapping, err)
			}
			if !ok {
				t.Fatalf("engine emitted no series matching '%s' (did the inference requests reach it?)", mapping)
			}
			contractFam, ok := emitted[contractName]
			if !ok {
				t.Fatalf("exporter did not emit contract metric '%s'", contractName)
			}
			compareFamilies(t, signal, nativeFam, contractFam)
		})
	}
}

// waitForRunning polls the engine until the series the running mapping selects sum to > 0, so the
// in-flight request is actually observable before the test scrapes.
// It logs before the first attempt and then about once a second, so a slow scrape is not a silent wait.
// The timeout governs which results are accepted: work that ctx does not bound, such as parsing, can return later.
func waitForRunning(t reporter, ep endpoints, mapping string, timeout time.Duration) {
	t.Helper()
	terms := mappingTerms(t, mapping)
	deadline := time.Now().Add(timeout)
	var nextLog time.Time
	// Only the last attempt's error is kept, so a recovered failure is not blamed for an idle engine.
	var lastErr error
	for time.Now().Before(deadline) {
		if !time.Now().Before(nextLog) {
			t.Logf("waiting for '%s' > 0; last error: %v", mapping, lastErr)
			nextLog = time.Now().Add(time.Second)
		}
		ctx, cancel := context.WithTimeout(context.Background(), min(time.Second, time.Until(deadline)))
		families, err := ep.scrape(ctx, ep.engineMetricsURL())
		cancel()
		var running *dto.MetricFamily
		if err == nil {
			running, _, err = selectMapping(families, terms)
		}
		if err == nil && gaugeTotal(running) > 0 && time.Now().Before(deadline) {
			return
		}
		lastErr = err
		time.Sleep(min(100*time.Millisecond, time.Until(deadline)))
	}
	if lastErr != nil {
		t.Fatalf("timed out waiting for '%s' > 0; last error: %v", mapping, lastErr)
	}
	t.Fatalf("timed out waiting for '%s' > 0; no request was seen in-flight in time", mapping)
}

// mappingTerms returns the selectors of a profile mapping in order, one for a plain mapping.
// checkExporter has the translator validate the profile first, so + is the only operator that can join them.
func mappingTerms(t reporter, mapping string) []*parser.VectorSelector {
	t.Helper()
	expr, err := parser.NewParser(parser.Options{}).ParseExpr(mapping)
	if err != nil {
		t.Fatalf("parse mapping '%s': %v", mapping, err)
	}
	var terms []*parser.VectorSelector
	parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
		if selector, ok := node.(*parser.VectorSelector); ok {
			terms = append(terms, selector)
		}
		return nil
	})
	return terms
}

// selectMapping returns the native series a mapping should export.
// A single selector returns the series it selects unchanged.
// A sum returns one gauge series per label set, holding the total of the terms' values.
// It fails when the terms are not all gauges or do not select the same label sets, as the exporter then exports
// nothing and the comparison would otherwise report a missing metric instead of the reason.
func selectMapping(families map[string]*dto.MetricFamily, terms []*parser.VectorSelector) (*dto.MetricFamily, bool, error) {
	if len(terms) == 1 {
		fam, ok := selectNative(families, terms[0])
		return fam, ok, nil
	}
	var sum map[string]*dto.Metric
	counted := map[string]bool{}
	for i, term := range terms {
		series, err := sumTerm(families, term, counted)
		if err != nil {
			return nil, false, err
		}
		if i == 0 {
			sum = series
			continue
		}
		if !assert.ObjectsAreEqual(sortedKeys(sum), sortedKeys(series)) {
			return nil, false, fmt.Errorf("terms %q and %q select different label sets: %v and %v",
				terms[0], term, sortedKeys(sum), sortedKeys(series))
		}
		for key, m := range series {
			total := sum[key].GetGauge().GetValue() + m.GetGauge().GetValue()
			sum[key] = &dto.Metric{Label: sum[key].GetLabel(), Gauge: &dto.Gauge{Value: &total}}
		}
	}
	if len(sum) == 0 {
		return nil, false, nil
	}
	gauge := dto.MetricType_GAUGE
	fam := &dto.MetricFamily{Type: &gauge}
	for _, m := range sum {
		fam.Metric = append(fam.Metric, m)
	}
	return fam, true, nil
}

// sumTerm returns the gauge series one term of a sum selects, keyed by their non-empty labels.
// It checks each selected family on its own, since a __name__ regex can select a gauge and a counter at once.
// A native series another term already selected is refused, as the exporter refuses it, because it would be counted twice.
func sumTerm(families map[string]*dto.MetricFamily, term *parser.VectorSelector, counted map[string]bool) (map[string]*dto.Metric, error) {
	series := map[string]*dto.Metric{}
	for name, family := range families {
		for _, m := range family.GetMetric() {
			ls := map[string]string{model.MetricNameLabel: name}
			for _, l := range m.GetLabel() {
				ls[l.GetName()] = l.GetValue()
			}
			if !matchesAll(term.LabelMatchers, ls) {
				continue
			}
			if family.GetType() != dto.MetricType_GAUGE {
				return nil, fmt.Errorf("term %q selects %s, a %s, not a gauge", term, name, family.GetType())
			}
			if !hasGaugeValue(m) {
				return nil, fmt.Errorf("term %q selects a %s sample without a gauge value", term, name)
			}
			// A repeat inside this term is reported as such before overlap with other terms, as in the exporter.
			key := labelKey(m)
			if _, dup := series[key]; dup {
				return nil, fmt.Errorf("term %q selects the label set {%s} twice", term, key)
			}
			native := labels.FromMap(ls).String()
			if counted[native] {
				return nil, fmt.Errorf("native series %s is selected by more than one term", native)
			}
			counted[native] = true
			series[key] = m
		}
	}
	return series, nil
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

// compareFamilies asserts the emitted contract family carries exactly the
// native family's series, matched by label set, with identical values. The
// exporter carries native labels over unchanged, so every native series must
// have a counterpart. Engines may split one metric into several series (for
// example SGLang's is_streaming label), so series are compared one by one
// rather than assuming a single series per family.
func compareFamilies(t reporter, signal *contract.Signal, native, emitted *dto.MetricFamily) {
	t.Helper()
	n, e := seriesByLabels(native), seriesByLabels(emitted)
	// The maps keep one series per label set, so a repeated one would go uncompared.
	if len(n) != len(native.GetMetric()) || len(e) != len(emitted.GetMetric()) {
		t.Fatalf("%q repeats a label set in the native or the exporter's series", signal.PrometheusName)
	}
	if !assert.ElementsMatch(t, sortedKeys(n), sortedKeys(e), "label sets differ between native and exporter") {
		return
	}
	for key, nm := range n {
		compareSeries(t, signal, key, nm, e[key])
	}
}

// reporter is the part of testing.T the checks use, so their verdicts can be tested without a cluster.
type reporter interface {
	Helper()
	Logf(format string, args ...any)
	Errorf(format string, args ...any)
	Fatalf(format string, args ...any)
}

// runner adds what checkExporter needs, where T is the type its subtests receive.
type runner[T any] interface {
	reporter
	Context() context.Context
	Run(name string, f func(T)) bool
}

// hasGaugeValue tells a gauge that reads 0 from a sample of another type or without a value, which also read as 0.
func hasGaugeValue(m *dto.Metric) bool {
	g := m.GetGauge()
	return g != nil && g.Value != nil
}

// compareSeries asserts one emitted series equals its native counterpart,
// dispatching on the contract signal's instrument type.
func compareSeries(t reporter, signal *contract.Signal, labels string, native, emitted *dto.Metric) {
	t.Helper()
	switch signal.MetricTypeName {
	case "gauge":
		if !hasGaugeValue(native) || !hasGaugeValue(emitted) {
			t.Fatalf("{%s} has no gauge value on both sides", labels)
		}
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

// seriesByLabels indexes a family's series by their label set so two families can be compared regardless of
// series order.
func seriesByLabels(fam *dto.MetricFamily) map[string]*dto.Metric {
	series := make(map[string]*dto.Metric, len(fam.GetMetric()))
	for _, m := range fam.GetMetric() {
		series[labelKey(m)] = m
	}
	return series
}

// labelKey renders a series' label set without the braces and with quoted values, so a="x,b=y" and a="x", b="y" stay apart.
// Empty-valued labels are skipped because Prometheus treats them as absent and the exporter drops them.
func labelKey(m *dto.Metric) string {
	ls := make(map[string]string, len(m.GetLabel()))
	for _, l := range m.GetLabel() {
		if l.GetValue() != "" {
			ls[l.GetName()] = l.GetValue()
		}
	}
	return strings.Trim(labels.FromMap(ls).String(), "{}")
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
func assertBuckets(t reporter, labels string, native, emitted *dto.Histogram) {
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

func assertEqual(t reporter, what string, want, got float64) {
	t.Helper()
	// Tiny delta for float sums that round-trip through text exposition; integer counts compare exactly within it.
	assert.InDelta(t, want, got, 1e-9, "%s mismatch: native=%v exporter=%v", what, want, got)
}
