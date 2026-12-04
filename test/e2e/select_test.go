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
	"strings"
	"testing"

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
sglang:num_running_reqs{model_name="test",priority="None"} 2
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
		{mapping: `sglang:num_running_reqs{priority!~"-?[0-9]+|None"}`, total: 4, keys: []string{totalKey}},
		{mapping: `sglang:num_queue_reqs{priority!~"-?[0-9]+|None"}`, total: 2, keys: []string{totalKey}},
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
