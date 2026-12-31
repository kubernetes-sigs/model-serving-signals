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
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/wait"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
	"sigs.k8s.io/model-serving-signals/pkg/profile"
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

// checkExporter proves the full scrape -> map -> emit path: for every profile
// mapping, the exporter's contract series must exactly match the engine's
// native metric that feeds it, including its label set. For signals with
// attributes, each mapping is checked against its own slice of the family.
func checkExporter(t *testing.T, prof *profile.Profile, ep endpoints, model string) {
	t.Helper()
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
	waitForRunning(t, ep, parseSelector(t, runningNative), scrapeTimeout)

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

	mappings, err := prof.Mappings()
	if err != nil {
		t.Fatalf("profile mappings: %v", err)
	}
	for _, m := range mappings {
		t.Run(mappingName(m), func(t *testing.T) {
			nativeFam, ok := selectNative(native, parseSelector(t, m.PromQL))
			if !ok {
				t.Fatalf("engine emitted no series matching '%s' (did the inference requests reach it?)", m.PromQL)
			}
			contractFam, ok := emitted[m.Signal.PrometheusName]
			if !ok {
				t.Fatalf("exporter did not emit contract metric '%s'", m.Signal.PrometheusName)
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
func waitForRunning(t *testing.T, ep endpoints, selector *parser.VectorSelector, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		families, err := ep.scrape(ctx, ep.engineMetricsURL())
		cancel()
		if err == nil {
			if fam, ok := selectNative(families, selector); ok && gaugeTotal(fam) > 0 {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for '%q' > 0; no request stayed in-flight", selector)
}

// parseSelector parses a profile mapping as the instant-vector selector the translator accepts.
func parseSelector(t *testing.T, mapping string) *parser.VectorSelector {
	t.Helper()
	expr, err := parser.NewParser(parser.Options{}).ParseExpr(mapping)
	if err != nil {
		t.Fatalf("parse mapping '%s': %v", mapping, err)
	}
	selector, ok := expr.(*parser.VectorSelector)
	if !ok {
		t.Fatalf("mapping '%s' is not an instant-vector selector", mapping)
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
		attribute, ok := m.Signal.Attributes[name]
		if !ok {
			return nil, fmt.Errorf("signal '%s' has no attribute '%s'", m.Signal.Name, name)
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
const (
	phaseSignalName = "gen_ai.server.request.phase.duration"
	phaseAttribute  = "gen_ai.inference.phase"
)

const phaseFamily = `# TYPE gen_ai_server_request_phase_duration_seconds gauge
gen_ai_server_request_phase_duration_seconds{gen_ai_inference_phase="prefill",model_name="tiny"} 1
gen_ai_server_request_phase_duration_seconds{gen_ai_inference_phase="decode",model_name="tiny"} 2
gen_ai_server_request_phase_duration_seconds{model_name="tiny"} 3
`

func TestMappingSeries(t *testing.T) {
	phase := contract.Signals[phaseSignalName]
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
			mapping:  profile.Mapping{Signal: phase, Attributes: map[string]string{phaseAttribute: "decode"}},
			expected: map[string]float64{"model_name=tiny": 2},
		},
		{
			name:     "no series for an unmapped value",
			mapping:  profile.Mapping{Signal: phase, Attributes: map[string]string{phaseAttribute: "queue"}},
			expected: map[string]float64{},
		},
		{
			name:        "attribute the signal does not declare",
			mapping:     profile.Mapping{Signal: running, Attributes: map[string]string{phaseAttribute: "queue"}},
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
	phase := contract.Signals[phaseSignalName]
	running := contract.Signals["gen_ai.server.request.running"]

	require.Equal(t, "gen_ai.server.request.running", mappingName(profile.Mapping{Signal: running, Attributes: map[string]string{}}))
	require.Equal(t, "gen_ai.server.request.phase.duration{gen_ai.inference.phase=prefill}",
		mappingName(profile.Mapping{Signal: phase, Attributes: map[string]string{phaseAttribute: "prefill"}}))
}
