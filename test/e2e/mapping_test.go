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
	"github.com/stretchr/testify/require"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
	"sigs.k8s.io/model-serving-signals/pkg/profile"
)

// phaseFamily is an exporter family with two mappings of the phase signal and one series without the attribute.
const phaseFamily = `# TYPE gen_ai_server_request_phase_duration_seconds gauge
gen_ai_server_request_phase_duration_seconds{gen_ai_server_request_phase="prefill",model_name="tiny"} 1
gen_ai_server_request_phase_duration_seconds{gen_ai_server_request_phase="decode",model_name="tiny"} 2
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
			expected: map[string]float64{"gen_ai_server_request_phase=prefill,model_name=tiny": 1, "gen_ai_server_request_phase=decode,model_name=tiny": 2, "model_name=tiny": 3},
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
	require.Equal(t, "gen_ai.server.request.phase.duration{gen_ai.server.request.phase=prefill}",
		mappingName(profile.Mapping{Signal: phase, Attributes: map[string]string{contract.RequestPhaseAttribute: "prefill"}}))
}
