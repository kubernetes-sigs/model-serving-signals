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

package e2e

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
	"sigs.k8s.io/model-serving-signals/pkg/profile"
)

// TestSelectNative runs without a cluster and pins how the e2e check reads a selector mapping.
func TestSelectNative(t *testing.T) {
	textParser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := textParser.TextToMetricFamilies(strings.NewReader(
		`# TYPE sglang:num_running_reqs gauge
sglang:num_running_reqs{model_name="test",priority=""} 4
sglang:num_running_reqs{model_name="test",priority="0"} 1
sglang:num_running_reqs{model_name="test",priority="1"} 3
# TYPE sglang:num_queue_reqs gauge
sglang:num_queue_reqs{model_name="test"} 2
`))
	require.NoError(t, err)

	// The empty priority label must not appear in the comparison key, because the exporter drops it.
	const totalKey = `model_name="test"`
	tests := []struct {
		mapping string
		total   float64
		keys    []string
	}{
		{mapping: `sglang:num_running_reqs{priority=""}`, total: 4, keys: []string{totalKey}},
		{mapping: `sglang:num_queue_reqs{priority=""}`, total: 2, keys: []string{totalKey}},
		{mapping: `sglang:num_running_reqs{priority="1"}`, total: 3, keys: []string{`model_name="test", priority="1"`}},
		{mapping: "sglang:num_queue_reqs", total: 2, keys: []string{totalKey}},
	}
	for _, test := range tests {
		t.Run(test.mapping, func(t *testing.T) {
			fam, ok := selectNative(families, mappingTerms(t, test.mapping)[0])
			require.True(t, ok)
			assert.InDelta(t, test.total, gaugeTotal(fam), 0)
			assert.Equal(t, test.keys, sortedKeys(seriesByLabels(fam)))
		})
	}

	_, ok := selectNative(families, mappingTerms(t, `sglang:num_running_reqs{priority="gold"}`)[0])
	assert.False(t, ok, "a selector that matches no series must report the native metric as missing")
}

func parseMetrics(t *testing.T, exposition string) map[string]*dto.MetricFamily {
	t.Helper()
	textParser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := textParser.TextToMetricFamilies(strings.NewReader(exposition))
	require.NoError(t, err)
	return families
}

// TestSelectMappingSum pins how the e2e check evaluates a mapping that adds gauge selectors.
func TestSelectMappingSum(t *testing.T) {
	families := parseMetrics(t, `# TYPE engine:queued gauge
engine:queued{rank="0",priority=""} 2
engine:queued{rank="0",priority="1"} 2
engine:queued{rank="1",priority=""} 1
# TYPE engine:grammar gauge
engine:grammar{rank="0",priority=""} 3
engine:grammar{rank="1",priority=""} 0
# TYPE engine:transfer gauge
engine:transfer{rank="0"} 4
engine:transfer{rank="1"} 1
# TYPE engine:rank0 gauge
engine:rank0{rank="0"} 1
# TYPE engine:total counter
engine:total{rank="0"} 1
engine:total{rank="1"} 1
# TYPE engine:comma gauge
engine:comma{a="x,b=y"} 1
# TYPE engine:pair gauge
engine:pair{a="x",b="y"} 2
# TYPE engine:novalue gauge
engine:novalue{rank="0"} 1
# TYPE engine:nogauge gauge
engine:nogauge{rank="0"} 1
# TYPE engine:repeated gauge
engine:repeated{rank="0"} 1
engine:repeated{rank="0"} 1
`)
	// The text format cannot express a gauge sample without a value or a payload.
	families["engine:novalue"].Metric[0].Gauge.Value = nil
	families["engine:nogauge"].Metric[0].Gauge = nil

	fam, ok, err := selectMapping(families, mappingTerms(t, `engine:queued{priority=""} + engine:grammar + engine:transfer`))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, dto.MetricType_GAUGE, fam.GetType())
	series := seriesByLabels(fam)
	require.Equal(t, []string{`rank="0"`, `rank="1"`}, sortedKeys(series))
	assert.InDelta(t, 9, series[`rank="0"`].GetGauge().GetValue(), 0)
	assert.InDelta(t, 2, series[`rank="1"`].GetGauge().GetValue(), 0)

	// The exporter refuses these sums, so the check must not compute a value for them either.
	const mismatch, noValue = "different label sets", "without a gauge value"
	for mapping, want := range map[string]string{
		"engine:grammar + engine:rank0":                           mismatch,
		"engine:rank0 + engine:grammar":                           mismatch,
		"engine:queued + engine:grammar":                          mismatch,
		"engine:missing + engine:grammar":                         mismatch,
		"engine:comma + engine:pair":                              mismatch,
		"engine:rank0 + engine:novalue":                           noValue,
		"engine:rank0 + engine:nogauge":                           noValue,
		"engine:grammar + engine:total":                           "not a gauge",
		"engine:grammar + engine:grammar":                         "more than one term",
		`{__name__=~"engine:(grammar|transfer)"} + engine:queued`: "twice",
		"engine:repeated + engine:rank0":                          "twice",
		`engine:grammar + {__name__=~"engine:(transfer|total)"}`:  "not a gauge",
	} {
		_, _, err := selectMapping(families, mappingTerms(t, mapping))
		assert.ErrorContains(t, err, want, mapping)
	}
}

// fakeRunner records what a check reports instead of failing the test.
type fakeRunner struct{ failures, logs []string }

func (*fakeRunner) Helper()                  {}
func (*fakeRunner) Context() context.Context { return context.Background() }
func (f *fakeRunner) Logf(format string, args ...any) {
	f.logs = append(f.logs, fmt.Sprintf(format, args...))
}
func (f *fakeRunner) Errorf(format string, args ...any) {
	f.failures = append(f.failures, fmt.Sprintf(format, args...))
}

// Fatalf ends the goroutine that Run started, as testing.T does.
func (f *fakeRunner) Fatalf(format string, args ...any) {
	f.Errorf(format, args...)
	runtime.Goexit()
}

func (f *fakeRunner) Run(_ string, check func(*fakeRunner)) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		check(f)
	}()
	<-done
	return len(f.failures) == 0
}

func TestMappingTermsRejectsInvalidSyntax(t *testing.T) {
	r := &fakeRunner{}
	r.Run("", func(r *fakeRunner) {
		mappingTerms(r, "engine:a +")
		r.Errorf("not reached")
	})
	require.Len(t, r.failures, 1)
	assert.Contains(t, r.failures[0], "parse mapping")
}

// curlFunc answers requests in place of the client pod.
type curlFunc func(ctx context.Context, url string) (string, error)

func (f curlFunc) curl(ctx context.Context, url string, _ []byte) (string, error) { return f(ctx, url) }

// The engine serves its metrics on a path of its own, so a check that assumes /metrics fails.
const (
	inferenceURL       = "http://pod:1/v1/chat/completions"
	engineMetricsURL   = "http://pod:2/native"
	exporterMetricsURL = "http://pod:3/metrics"
)

func fakeEndpoints(curl curlFunc) endpoints {
	ports := endpointPorts{inference: 1, engineMetrics: 2, exporterMetrics: 3}
	return endpoints{cluster: curl, host: "pod", ports: ports, engineMetricsPath: "/native"}
}

// TestWaitForRunning pins what the running gate reports and how it paces its attempts.
// It runs on a fake clock, so every attempt and log is counted exactly.
func TestWaitForRunning(t *testing.T) {
	const engineMetrics = `# TYPE engine:busy gauge
engine:busy 1
# TYPE engine:idle gauge
engine:idle 0
# TYPE engine:other gauge
engine:other{rank="2"} 1
`
	const short, long = 250 * time.Millisecond, 5 * time.Second
	const always = 1000
	const busy, idle = "engine:busy", "engine:idle"
	const neverRan, refused, hung = "no request was seen in-flight", "connection refused", "deadline exceeded"
	tests := []struct {
		name, mapping string
		failures      int // scrapes that fail before one succeeds
		hang          bool
		parse         time.Duration // time a scrape takes that its context does not bound
		timeout       time.Duration
		want          string // the failure, or empty when the gate opens
		attempts      int
		logs          int
	}{
		// Either term alone being above zero must open the gate, so the gate reads every term.
		{name: "first term runs", mapping: busy + " + " + idle, timeout: short, attempts: 1, logs: 1},
		{name: "second term runs", mapping: idle + " + " + busy, timeout: short, attempts: 1, logs: 1},
		{name: "scrape recovers", mapping: busy, failures: 2, timeout: short, attempts: 3, logs: 1},
		{name: "idle", mapping: idle, timeout: short, want: neverRan, attempts: 3, logs: 1},
		{name: "idle for longer", mapping: idle, timeout: long, want: neverRan, attempts: 50, logs: 5},
		{name: "idle after a failure", mapping: idle, failures: 1, timeout: short, want: neverRan, attempts: 3, logs: 1},
		{name: "running too late", mapping: busy, parse: 2 * short, timeout: short, want: neverRan, attempts: 1, logs: 1},
		{name: "mapping refused", mapping: busy + " + engine:other", timeout: short, want: "different label sets", attempts: 3, logs: 1},
		{name: "scrape fails", mapping: busy, failures: always, timeout: short, want: refused, attempts: 3, logs: 1},
		{name: "scrape hangs", mapping: busy, hang: true, timeout: short, want: hung, attempts: 1, logs: 1},
		{name: "scrape hangs for longer", mapping: busy, hang: true, timeout: long, want: hung, attempts: 5, logs: 5},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &fakeRunner{}
				start := time.Now()
				attempts := 0
				var lastErr func() error
				ep := fakeEndpoints(func(ctx context.Context, url string) (string, error) {
					assert.Equal(t, engineMetricsURL, url)
					// The fake clock stands still in a busy loop, so the loop has to be stopped here.
					if attempts++; attempts > test.attempts {
						r.Fatalf("attempt %d after %s", attempts, time.Since(start))
					}
					assert.NotEmpty(t, r.logs, "a slow first scrape must not be a silent wait")
					if lastErr != nil {
						assert.Error(t, lastErr(), "the previous attempt's context is still open")
					}
					lastErr = ctx.Err
					time.Sleep(test.parse)
					if test.hang {
						<-ctx.Done()
						return "", ctx.Err()
					}
					if attempts <= test.failures {
						return "", errors.New(refused)
					}
					return engineMetrics, nil
				})
				r.Run("", func(r *fakeRunner) { waitForRunning(r, ep, test.mapping, test.timeout) })
				assert.Equal(t, test.attempts, attempts)
				assert.Error(t, lastErr(), "the last attempt's context is still open")
				require.Len(t, r.logs, test.logs)
				assert.Contains(t, r.logs[0], test.mapping)
				if test.want == "" {
					assert.Empty(t, r.failures)
					return
				}
				require.Len(t, r.failures, 1)
				assert.Contains(t, r.failures[0], test.want)
				assert.Equal(t, max(test.timeout, test.parse), time.Since(start), "only work the scrape's context does not bound may outlast the deadline")
				if test.want == hung && test.logs > 1 {
					assert.Contains(t, r.logs[1], hung, "a failing wait must say why while it is still waiting")
				}
			})
		})
	}
}

// TestCheckExporter drives the whole check against canned endpoints, since no checked-in profile has a sum yet.
func TestCheckExporter(t *testing.T) {
	const engineMetrics = `# TYPE engine:idle gauge
engine:idle 0
# TYPE engine:queued gauge
engine:queued{rank="0"} 2
engine:queued{rank="1"} 1
# TYPE engine:grammar gauge
engine:grammar{rank="0"} 3
engine:grammar{rank="1"} 0
# TYPE engine:total counter
engine:total 0
# TYPE engine:latency histogram
engine:latency_bucket{le="1"} 1
engine:latency_bucket{le="+Inf"} 2
engine:latency_sum 3
engine:latency_count 2
# TYPE engine:active gauge
engine:active `
	const running, queued, duration = "gen_ai.server.request.running", "gen_ai.server.request.queued", "gen_ai.server.request.duration"
	const sum, active = "engine:queued + engine:grammar", "engine:idle + engine:active"
	const gauge, histogram = "# TYPE X gauge\n", "# TYPE X histogram\nX_bucket{le=\"1\"} 1\nX_bucket{le=\"+Inf\"} 2\nX_count 2\n"
	const rank0, rank1 = "X{rank=\"0\"} 5\n", "X{rank=\"1\"} 1\n"
	const noGauge, repeats = "no gauge value on both sides", "repeats a label set"
	// The gate needs a second scrape because the engine is idle on the first, and the comparison scrapes both sides.
	const compared = "engine>engine>engine>exporter"
	tests := []struct {
		name, signal, mapping string
		emitted               string // X stands for the contract metric
		want                  string // the only failure, or empty when the check passes
		scrapes               string
	}{
		{"sum matches", queued, sum, gauge + rank0 + rank1, "", compared},
		{"histogram matches", duration, "engine:latency", histogram + "X_sum 3\n", "", compared},
		{"histogram differs", duration, "engine:latency", histogram + "X_sum 4\n", "{} histogram sample sum mismatch", compared},
		{"first term only", queued, sum, gauge + "X{rank=\"0\"} 2\n" + rank1, `{rank="0"} gauge value mismatch`, compared},
		{"series missing", queued, sum, gauge + rank0, "label sets differ", compared},
		// The last duplicate holds the right total, so only the repetition gives it away.
		{"emitted twice", queued, sum, gauge + "X{rank=\"0\"} 9\n" + rank0 + rank1, repeats, compared},
		{"selected twice", queued, `{__name__=~"engine:(queued|grammar)"}`, gauge + rank0 + rank1, repeats, compared},
		// A counter has no gauge payload and reads as 0, which would equal an idle engine.
		{"emitted as a counter", queued, "engine:idle", "# TYPE X counter\nX 0\n", noGauge, compared},
		{"selects a counter", queued, "engine:total", gauge + "X 0\n", noGauge, compared},
		{"terms disagree", queued, "engine:queued + engine:idle", gauge + rank0, "evaluate mapping", compared},
		{"not in the engine", queued, "engine:missing + engine:alsomissing", gauge + rank0, "engine emitted no series", compared},
		{"single selector not in the engine", queued, "engine:missing", gauge + rank0, "engine emitted no series", compared},
		{"not emitted", queued, sum, "", "did not emit", compared},
		// The exporter would not start with these, so nothing may be sent for them.
		{"syntax error", queued, "engine:queued +", "", "parse error", ""},
		{"matching modifier", queued, "engine:queued + on() engine:grammar", "", "vector matching modifiers", ""},
		{"offset", queued, "engine:queued offset 5m + engine:grammar", "", "time modifiers", ""},
		// A gate that never opens must stop the check before the exporter is scraped.
		{"never running", running, "engine:idle", "", "timed out waiting", "engine" + strings.Repeat(">engine", 49)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var scrapes []string
				var inferences atomic.Int32 // the held request runs in its own goroutine
				ep := fakeEndpoints(func(_ context.Context, url string) (string, error) {
					switch url {
					case inferenceURL:
						inferences.Add(1)
						return "", nil
					case engineMetricsURL:
						// Scrapes take time, so a gate that stops pausing still reaches its deadline on the fake clock.
						time.Sleep(time.Millisecond)
						scrapes = append(scrapes, "engine")
						return engineMetrics + fmt.Sprintln(min(len(scrapes)-1, 1)), nil
					case exporterMetricsURL:
						scrapes = append(scrapes, "exporter")
						return strings.ReplaceAll(gauge+"X 1\n", "X", contract.Signals[running].PrometheusName) +
							strings.ReplaceAll(test.emitted, "X", contract.Signals[test.signal].PrometheusName), nil
					}
					return "", fmt.Errorf("unexpected request to %s", url)
				})
				signals := map[string]string{running: active}
				signals[test.signal] = test.mapping
				r := &fakeRunner{}
				r.Run("", func(r *fakeRunner) {
					checkExporter(r, &profile.Profile{Signals: signals}, ep, "test")
				})
				assert.Equal(t, test.scrapes, strings.Join(scrapes, ">"))
				wantInferences := warmupCount + 1
				if test.scrapes == "" {
					wantInferences = 0
				}
				assert.EqualValues(t, wantInferences, inferences.Load(), "inference requests")
				if test.want == "" {
					assert.Empty(t, r.failures)
					return
				}
				require.Len(t, r.failures, 1)
				assert.Contains(t, r.failures[0], test.want)
			})
		})
	}
}

// A gauge without a value reads as 0, and the text format of the endpoints above cannot express one.
func TestCompareSeriesNeedsGaugeValues(t *testing.T) {
	one := 1.0
	set, unset := &dto.Metric{Gauge: &dto.Gauge{Value: &one}}, &dto.Metric{Gauge: &dto.Gauge{}}
	for _, pair := range [][2]*dto.Metric{{set, unset}, {unset, set}} {
		r := &fakeRunner{}
		r.Run("", func(r *fakeRunner) {
			compareSeries(r, contract.Signals["gen_ai.server.request.queued"], "", pair[0], pair[1])
		})
		require.Len(t, r.failures, 1)
		assert.Contains(t, r.failures[0], "no gauge value on both sides")
	}
}
