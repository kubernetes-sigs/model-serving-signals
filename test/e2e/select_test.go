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
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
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
	const totalKey = `{model_name="test"}`
	tests := []struct {
		mapping string
		total   float64
		keys    []string
	}{
		{mapping: `sglang:num_running_reqs{priority=""}`, total: 4, keys: []string{totalKey}},
		{mapping: `sglang:num_queue_reqs{priority=""}`, total: 2, keys: []string{totalKey}},
		{mapping: `sglang:num_running_reqs{priority="1"}`, total: 3, keys: []string{`{model_name="test", priority="1"}`}},
		{mapping: "sglang:num_queue_reqs", total: 2, keys: []string{totalKey}},
	}
	for _, test := range tests {
		t.Run(test.mapping, func(t *testing.T) {
			fam, ok := selectNative(families, parseSelector(t, test.mapping))
			require.True(t, ok)
			assert.InDelta(t, test.total, gaugeTotal(fam), 0)
			assert.Equal(t, test.keys, sortedKeys(seriesByLabels(fam)))
		})
	}

	_, ok := selectNative(families, parseSelector(t, `sglang:num_running_reqs{priority="gold"}`))
	assert.False(t, ok, "a selector that matches no series must report the native metric as missing")
}

// TestSelectMappingSum pins how the e2e check evaluates a mapping that adds gauge selectors.
func TestSelectMappingSum(t *testing.T) {
	textParser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := textParser.TextToMetricFamilies(strings.NewReader(
		`# TYPE sglang:num_queue_reqs gauge
sglang:num_queue_reqs{model_name="test",tp_rank="0",priority=""} 2
sglang:num_queue_reqs{model_name="test",tp_rank="0",priority="1"} 2
sglang:num_queue_reqs{model_name="test",tp_rank="1",priority=""} 1
# TYPE sglang:num_grammar_queue_reqs gauge
sglang:num_grammar_queue_reqs{model_name="test",tp_rank="0",priority=""} 3
sglang:num_grammar_queue_reqs{model_name="test",tp_rank="1",priority=""} 0
# TYPE sglang:num_decode_transfer_queue_reqs gauge
sglang:num_decode_transfer_queue_reqs{model_name="test",tp_rank="0"} 4
# TYPE sglang:num_requests_total counter
sglang:num_requests_total{model_name="test",tp_rank="0",priority=""} 1
sglang:num_requests_total{model_name="test",tp_rank="1",priority=""} 1
`))
	require.NoError(t, err)

	fam, ok, err := selectMapping(families, parseMapping(t, `sglang:num_queue_reqs{priority=""} + sglang:num_grammar_queue_reqs`))
	require.NoError(t, err)
	require.True(t, ok)
	series := seriesByLabels(fam)
	rank0, rank1 := `{model_name="test", tp_rank="0"}`, `{model_name="test", tp_rank="1"}`
	assert.Equal(t, []string{rank0, rank1}, sortedKeys(series))
	assert.InDelta(t, 5, series[rank0].GetGauge().GetValue(), 0)
	assert.InDelta(t, 1, series[rank1].GetGauge().GetValue(), 0)

	_, ok, err = selectMapping(families, parseMapping(t, "sglang:missing + sglang:alsomissing"))
	require.NoError(t, err)
	assert.False(t, ok, "a sum whose terms match no series must report the native metric as missing")

	// The exporter refuses these sums, so the check must not compute a value for them either.
	for _, mapping := range []string{
		`sglang:num_queue_reqs{priority=""} + sglang:num_decode_transfer_queue_reqs`,
		"sglang:num_queue_reqs + sglang:num_grammar_queue_reqs",
		"sglang:num_grammar_queue_reqs + sglang:missing",
		"sglang:missing + sglang:num_grammar_queue_reqs",
		"sglang:num_grammar_queue_reqs + sglang:num_requests_total",
	} {
		_, _, err := selectMapping(families, parseMapping(t, mapping))
		assert.Error(t, err, mapping)
	}

	// The exporter keeps these label sets apart, so a comma inside a value must not make them one series.
	collide, err := textParser.TextToMetricFamilies(strings.NewReader(
		`# TYPE engine:a gauge
engine:a{a="x,b=y"} 1
# TYPE engine:b gauge
engine:b{a="x",b="y"} 2
`))
	require.NoError(t, err)
	_, _, err = selectMapping(collide, parseMapping(t, "engine:a + engine:b"))
	assert.ErrorContains(t, err, "different label sets")

	// The final comparison keeps the two label sets apart too, so losing one of them is caught.
	both, err := textParser.TextToMetricFamilies(strings.NewReader(
		`# TYPE engine:a gauge
engine:a{a="x,b=y"} 1
engine:a{a="x",b="y"} 2
`))
	require.NoError(t, err)
	assert.Len(t, seriesByLabels(both["engine:a"]), 2)

	// One term that selects the same label set from two families is refused, as the exporter refuses it.
	twice := parse2(t, `# TYPE engine:x gauge
engine:x{rank="0"} 1
# TYPE engine:y gauge
engine:y{rank="0"} 1
# TYPE engine:z gauge
engine:z{rank="0"} 1
`)
	_, _, err = selectMapping(twice, parseMapping(t, `{__name__=~"engine:x|engine:y"} + engine:z`))
	assert.ErrorContains(t, err, "twice")

	// A gauge sample without a value is refused rather than read as 0.
	name, rank, gaugeType, one := "engine:novalue", "0", dto.MetricType_GAUGE, 1.0
	rankName := "rank"
	noValue := map[string]*dto.MetricFamily{
		"engine:value": {Name: strPtr("engine:value"), Type: &gaugeType, Metric: []*dto.Metric{{
			Label: []*dto.LabelPair{{Name: &rankName, Value: &rank}}, Gauge: &dto.Gauge{Value: &one}}}},
		name: {Name: &name, Type: &gaugeType, Metric: []*dto.Metric{{
			Label: []*dto.LabelPair{{Name: &rankName, Value: &rank}}, Gauge: &dto.Gauge{}}}},
	}
	_, _, err = selectMapping(noValue, parseMapping(t, "engine:value + engine:novalue"))
	assert.ErrorContains(t, err, "without a gauge value")
	noValue[name].Metric[0].Gauge = nil
	_, _, err = selectMapping(noValue, parseMapping(t, "engine:value + engine:novalue"))
	assert.ErrorContains(t, err, "without a gauge value")

	// A series counted by two terms, and a regex that selects a gauge and a counter, are refused as in the exporter.
	for _, mapping := range []string{
		"sglang:num_grammar_queue_reqs + sglang:num_grammar_queue_reqs",
		`sglang:num_queue_reqs{priority=""} + {__name__=~"sglang:num_grammar_queue_reqs|sglang:num_requests_total"}`,
		`{__name__=~"sglang:num_requests_total|sglang:num_grammar_queue_reqs"} + sglang:num_queue_reqs{priority=""}`,
	} {
		_, _, err := selectMapping(families, parseMapping(t, mapping))
		assert.Error(t, err, mapping)
	}

	// A single selector keeps the exact family selectNative returns, histograms included.
	single, ok, err := selectMapping(families, parseMapping(t, `sglang:num_queue_reqs{priority=""}`))
	require.NoError(t, err)
	require.True(t, ok)
	want, _ := selectNative(families, parseSelector(t, `sglang:num_queue_reqs{priority=""}`))
	assert.Equal(t, want, single)
}

func strPtr(s string) *string { return &s }

func parse2(t *testing.T, exposition string) map[string]*dto.MetricFamily {
	t.Helper()
	textParser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := textParser.TextToMetricFamilies(strings.NewReader(exposition))
	require.NoError(t, err)
	return families
}

// scrapeFunc is a scraper whose answer can depend on the attempt.
type scrapeFunc func(context.Context) (map[string]*dto.MetricFamily, error)

func (f scrapeFunc) Scrape(ctx context.Context) (map[string]*dto.MetricFamily, error) { return f(ctx) }

// TestPollRunning pins what the running gate reports and how it paces its attempts.
// It runs on a fake clock, so every attempt and log is counted exactly.
func TestPollRunning(t *testing.T) {
	families := parse2(t, `# TYPE engine:busy gauge
engine:busy 1
# TYPE engine:idle gauge
engine:idle 0
# TYPE engine:other gauge
engine:other{rank="2"} 1
`)
	const short, long = 250 * time.Millisecond, 5 * time.Second
	const always = 1000
	const busy, idle = "engine:busy", "engine:idle"
	const neverRan, scrapeErr = "no request stayed in-flight", "scrape:"
	tests := []struct {
		name, mapping string
		failures      int // scrapes that fail before one succeeds
		hang          bool
		timeout       time.Duration
		wantErr       string
		attempts      int
		logs          int
	}{
		// Either term alone being above zero must open the gate, so the gate reads every term.
		{name: "first term runs", mapping: busy + " + " + idle, timeout: short, attempts: 1},
		{name: "second term runs", mapping: idle + " + " + busy, timeout: short, attempts: 1},
		{name: "scrape recovers", mapping: busy, failures: 2, timeout: short, attempts: 3, logs: 1},
		{name: "idle", mapping: idle, timeout: short, wantErr: neverRan, attempts: 3, logs: 1},
		{name: "idle for longer", mapping: idle, timeout: long, wantErr: neverRan, attempts: 50, logs: 5},
		// A failure that later clears must not be reported as the reason for an idle engine.
		{name: "idle after a failure", mapping: idle, failures: 1, timeout: short, wantErr: neverRan, attempts: 3, logs: 1},
		{name: "mapping refused", mapping: busy + " + engine:other", timeout: short, wantErr: "mapping:", attempts: 3, logs: 1},
		{name: "scrape fails", mapping: busy, failures: always, timeout: short, wantErr: scrapeErr, attempts: 3, logs: 1},
		{name: "scrape hangs", mapping: busy, hang: true, timeout: short, wantErr: scrapeErr, attempts: 2, logs: 1},
		{name: "scrape hangs for longer", mapping: busy, hang: true, timeout: long, wantErr: scrapeErr, attempts: 5, logs: 4},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				attempts, logs := 0, 0
				var released <-chan struct{}
				scraper := scrapeFunc(func(ctx context.Context) (map[string]*dto.MetricFamily, error) {
					// The fake clock stands still in a busy loop, so the loop has to be stopped here.
					if attempts++; attempts > test.attempts {
						t.Fatalf("attempt %d after %s, want %d", attempts, time.Since(start), test.attempts)
					}
					if released != nil {
						select {
						case <-released:
						default:
							t.Error("the previous attempt's context is still open")
						}
					}
					released = ctx.Done()
					if test.hang {
						<-ctx.Done()
						return nil, ctx.Err()
					}
					if attempts <= test.failures {
						return nil, errors.New("connection refused")
					}
					return families, nil
				})
				err := pollRunning(scraper, test.mapping, parseMapping(t, test.mapping), test.timeout, func(format string, args ...any) {
					logs++
					// A state logged only once the wait is over is no progress report.
					assert.Less(t, time.Since(start), test.timeout)
					message := fmt.Sprintf(format, args...)
					assert.Contains(t, message, test.mapping)
					// A failing wait must say why while it is still waiting.
					if test.wantErr != neverRan {
						assert.Contains(t, message, test.wantErr)
					}
				})
				assert.Equal(t, test.attempts, attempts)
				assert.Equal(t, test.logs, logs)
				if test.wantErr == "" {
					require.NoError(t, err)
					return
				}
				require.ErrorContains(t, err, test.wantErr)
				assert.Equal(t, test.timeout, time.Since(start), "the wait must end at its deadline")
			})
		})
	}
}

// TestCheckExporterSum drives the whole check with a summed mapping, which no checked-in profile has yet.
// The first term is idle, so reading only that term would never open the running gate.
func TestCheckExporterSum(t *testing.T) {
	serve := func(body string) (host string, port int32) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
		t.Cleanup(server.Close)
		addr := server.Listener.Addr().(*net.TCPAddr)
		return addr.IP.String(), int32(addr.Port)
	}
	const signal = "gen_ai.server.request.running"
	emitted := contract.Signals[signal].PrometheusName
	host, engine := serve("# TYPE engine:idle gauge\nengine:idle 0\n# TYPE engine:busy gauge\nengine:busy 1\n")
	_, exporter := serve("# TYPE " + emitted + " gauge\n" + emitted + " 1\n")
	ep := endpoints{client: http.DefaultClient, host: host, ports: endpointPorts{inference: engine, engineMetrics: engine, exporter: exporter}}
	checkExporter(t, &profile.Profile{Signals: map[string]string{signal: "engine:idle + engine:busy"}}, ep, "test")
}

func TestMappingTerms(t *testing.T) {
	terms, err := mappingTerms("engine:a + engine:b + engine:c")
	require.NoError(t, err)
	names := make([]string, 0, len(terms))
	for _, term := range terms {
		names = append(names, term.Name)
	}
	assert.Equal(t, []string{"engine:a", "engine:b", "engine:c"}, names)

	for mapping, want := range map[string]string{
		"engine:a +":               "parse mapping",
		"engine:a + 1":             "not an instant-vector selector",
		"sum(engine:a) + engine:b": "not an instant-vector selector or a sum",
		"engine:a * engine:b":      "not an instant-vector selector or a sum",
	} {
		_, err := mappingTerms(mapping)
		assert.ErrorContains(t, err, want, mapping)
	}
}

// fakeReporter records what a comparison reports instead of failing the test.
type fakeReporter struct{ errors, fatals []string }

func (*fakeReporter) Helper() {}
func (f *fakeReporter) Errorf(format string, args ...any) {
	f.errors = append(f.errors, fmt.Sprintf(format, args...))
}
func (f *fakeReporter) Fatalf(format string, args ...any) {
	f.fatals = append(f.fatals, fmt.Sprintf(format, args...))
}

// rank0Five is an emitted series that holds the rank 0 total of the sum below.
const rank0Five = "X{rank=\"0\"} 5\n"

// TestCheckSignalSum pins that the final comparison checks a sum, not one of its terms.
func TestCheckSignalSum(t *testing.T) {
	parse := func(exposition string) map[string]*dto.MetricFamily { return parse2(t, exposition) }
	native := parse(`# TYPE engine:queued gauge
engine:queued{rank="0"} 2
engine:queued{rank="1"} 1
# TYPE engine:grammar gauge
engine:grammar{rank="0"} 3
engine:grammar{rank="1"} 0
# TYPE engine:other gauge
engine:other{rank="9"} 1
# TYPE engine:idle gauge
engine:idle 0
# TYPE engine:total counter
engine:total 0
`)
	signal := contract.Signals["gen_ai.server.request.queued"]
	require.NotNil(t, signal)
	const mapping = "engine:queued + engine:grammar"
	tests := []struct {
		name, mapping, emitted string
		emittedType            string // gauge when empty
		wantError, wantFatal   string
	}{
		{name: "sum matches", mapping: mapping, emitted: "X{rank=\"0\"} 5\nX{rank=\"1\"} 1\n"},
		{name: "first term only", mapping: mapping, emitted: "X{rank=\"0\"} 2\nX{rank=\"1\"} 1\n", wantError: "mismatch"},
		{name: "series missing", mapping: mapping, emitted: rank0Five, wantError: "label sets differ"},
		{name: "terms disagree", mapping: "engine:queued + engine:other", emitted: rank0Five, wantFatal: "evaluate mapping"},
		{name: "not parsed", mapping: "engine:queued + 1", emitted: rank0Five, wantFatal: "not an instant-vector selector"},
		{name: "not emitted", mapping: mapping, wantFatal: "did not emit"},
		// The last duplicate holds the right total, so only the repetition gives it away.
		{name: "emitted twice", mapping: mapping, emitted: "X{rank=\"0\"} 9\nX{rank=\"0\"} 5\nX{rank=\"1\"} 1\n", wantFatal: "repeats a label set"},
		{name: "selected twice", mapping: `{__name__=~"engine:(queued|grammar)"}`, emitted: "X{rank=\"0\"} 3\nX{rank=\"1\"} 0\n", wantFatal: "repeats a label set"},
		// A series without a gauge payload reads as 0, which would equal an idle engine.
		{name: "emitted as a counter", mapping: "engine:idle", emittedType: "counter", emitted: "X 0\n", wantFatal: "not a gauge on both sides"},
		{name: "selects a counter", mapping: "engine:total", emitted: "X 0\n", wantFatal: "not a gauge on both sides"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var fam *dto.MetricFamily
			if test.emitted != "" {
				exposition := "# TYPE X " + cmp.Or(test.emittedType, "gauge") + "\n" + test.emitted
				fam = parse(strings.ReplaceAll(exposition, "X", signal.PrometheusName))[signal.PrometheusName]
			}
			r := &fakeReporter{}
			checkSignal(r, signal, test.mapping, native, fam)
			if test.wantError == "" && test.wantFatal == "" {
				assert.Empty(t, r.errors)
				assert.Empty(t, r.fatals)
			}
			if test.wantError != "" {
				require.NotEmpty(t, r.errors)
				assert.Contains(t, strings.Join(r.errors, "\n"), test.wantError)
			}
			if test.wantFatal != "" {
				require.NotEmpty(t, r.fatals)
				assert.Contains(t, r.fatals[0], test.wantFatal)
			}
		})
	}
}
