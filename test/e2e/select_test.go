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
	"fmt"
	"strings"
	"testing"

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
	const totalKey = "model_name=test"
	tests := []struct {
		mapping string
		total   float64
		keys    []string
	}{
		{mapping: `sglang:num_running_reqs{priority=""}`, total: 4, keys: []string{totalKey}},
		{mapping: `sglang:num_queue_reqs{priority=""}`, total: 2, keys: []string{totalKey}},
		{mapping: `sglang:num_running_reqs{priority="1"}`, total: 3, keys: []string{"model_name=test,priority=1"}},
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

// TestCheckCounter runs without a cluster and pins which exporter values the e2e check accepts while a request adds tokens.
func TestCheckCounter(t *testing.T) {
	family := func(labels string, value int) *dto.MetricFamily {
		textParser := expfmt.NewTextParser(model.UTF8Validation)
		families, err := textParser.TextToMetricFamilies(strings.NewReader(fmt.Sprintf("# TYPE tokens_total counter\ntokens_total%s %d\n", labels, value)))
		require.NoError(t, err)
		return families["tokens_total"]
	}
	tests := []struct {
		name                   string
		before, emitted, after int
		want                   string
	}{
		{name: "idle", before: 5, emitted: 5, after: 5},
		{name: "grew between scrapes", before: 5, emitted: 7, after: 9},
		{name: "behind the engine", before: 5, emitted: 4, after: 9, want: "went from 5 to 9"},
		{name: "ahead of the engine", before: 5, emitted: 10, after: 9, want: "went from 5 to 9"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := checkCounter(family("", test.before), family("", test.emitted), family("", test.after))
			if test.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, test.want)
		})
	}
	t.Run("other labels", func(t *testing.T) {
		native := family(`{mode="input"}`, 5)
		require.ErrorContains(t, checkCounter(native, family("", 5), native), "label sets differ")
	})
}
