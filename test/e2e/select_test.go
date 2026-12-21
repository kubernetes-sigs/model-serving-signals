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
	"strings"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// staticScraper returns the same families on every scrape.
type staticScraper map[string]*dto.MetricFamily

func (s staticScraper) Scrape(context.Context) (map[string]*dto.MetricFamily, error) { return s, nil }

// flakyScraper fails its first scrapes and then returns families.
type flakyScraper struct {
	failures int
	families map[string]*dto.MetricFamily
}

func (f *flakyScraper) Scrape(context.Context) (map[string]*dto.MetricFamily, error) {
	if f.failures > 0 {
		f.failures--
		return nil, errors.New("connection refused")
	}
	return f.families, nil
}

func strPtr(s string) *string { return &s }

// TestPollRunning pins what the running gate reports, so a refused mapping is not read as an idle engine.
func TestPollRunning(t *testing.T) {
	textParser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := textParser.TextToMetricFamilies(strings.NewReader(
		`# TYPE engine:a gauge
engine:a{rank="0"} 0
engine:a{rank="1"} 0
# TYPE engine:b gauge
engine:b{rank="0"} 0
engine:b{rank="1"} 1
# TYPE engine:c gauge
engine:c{rank="2"} 1
# TYPE engine:idle gauge
engine:idle{rank="0"} 0
`))
	require.NoError(t, err)
	var logs []string
	logf := func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	const wait = 1200 * time.Millisecond

	// Only the sum of the two terms is above zero.
	require.NoError(t, pollRunning(staticScraper(families), "engine:a + engine:b", parseMapping(t, "engine:a + engine:b"), wait, logf))

	err = pollRunning(staticScraper(families), "engine:a + engine:c", parseMapping(t, "engine:a + engine:c"), wait, logf)
	require.ErrorContains(t, err, "last error: mapping:")
	require.NotEmpty(t, logs, "the wait must report progress before it times out")

	err = pollRunning(&flakyScraper{failures: 1000, families: families}, "engine:idle", parseMapping(t, "engine:idle"), wait, logf)
	require.ErrorContains(t, err, "last error: scrape:")

	// A failure that later clears must not be reported as the reason for an idle engine.
	err = pollRunning(&flakyScraper{failures: 1, families: families}, "engine:idle", parseMapping(t, "engine:idle"), wait, logf)
	require.ErrorContains(t, err, "no request stayed in-flight")
}
