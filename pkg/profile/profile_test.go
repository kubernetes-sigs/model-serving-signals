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

package profile

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
)

const (
	// requestDurationSignal is the contract signal the test profiles map.
	requestDurationSignal = "gen_ai.server.request.duration"
	// requestDurationMetric is the test metric that provides requestDurationSignal.
	requestDurationMetric = "test:e2e_request_latency_seconds"
	// prefillMetric is the test metric that provides the prefill phase.
	prefillMetric = "test:prefill_seconds"
	// anyMetric and otherMetric stand in for native metrics in cases that fail before they are used.
	anyMetric   = "test:a"
	otherMetric = "test:b"
)

func TestNew(t *testing.T) {
	tests := []struct {
		name            string
		yaml            string
		path            string // when set, New reads this path instead of a file written from yaml
		expectedProfile *Profile
		expectedErr     string // substring of the expected error; empty when New should succeed
	}{
		{
			name: "Valid profile",
			yaml: `
name: test
signals:
  gen_ai.server.request.duration: test:e2e_request_latency_seconds
  gen_ai.server.request.running: test:num_requests_running
`,
			expectedProfile: &Profile{
				Name: "test",
				Signals: map[string]string{
					requestDurationSignal:           requestDurationMetric,
					"gen_ai.server.request.running": "test:num_requests_running",
				},
			},
		},
		{
			name: "Missing name",
			yaml: `
signals:
  gen_ai.server.request.duration: test:e2e_request_latency_seconds
`,
			expectedErr: "name is required",
		},
		{
			name: "No signals",
			yaml: `
name: test
`,
			expectedErr: "at least one signal",
		},
		{
			name: "Unknown signal",
			yaml: `
name: test
signals:
  foo.bar: test:e2e_request_latency_seconds
`,
			expectedErr: "not a contract signal",
		},
		{
			name: "Empty PromQL",
			yaml: `
name: test
signals:
  gen_ai.server.request.duration: ""
`,
			expectedErr: "is empty",
		},
		{
			name: "Invalid fields",
			yaml: `
name: test
extra: 1
signals:
  gen_ai.server.request.duration: test:e2e_request_latency_seconds
`,
			expectedErr: "invalid profile yaml",
		},
		{
			name: "Invalid attribute key",
			yaml: `
name: test
signals:
  'gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="inference"}': test:a
`,
			expectedErr: "invalid profile: attribute 'gen_ai.inference.phase'",
		},
		{
			name:        "Missing file",
			path:        filepath.Join(t.TempDir(), "does-not-exist.yaml"),
			expectedErr: "failed to read profile",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.path == "" { // if no test path set, create it in temp dir
				test.path = filepath.Join(t.TempDir(), "profile.yaml")
				require.NoError(t, os.WriteFile(test.path, []byte(test.yaml), 0o600))
			}

			profile, err := New(test.path)

			if test.expectedErr != "" {
				require.ErrorContains(t, err, test.expectedErr)
				require.Nil(t, profile)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.expectedProfile, profile)
		})
	}
}

func TestMappings(t *testing.T) {
	const (
		prefillKey = `gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="prefill"}`
		decodeKey  = `gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="decode"}`
		queueKey   = `gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="queue"}`
	)
	phaseSignal := contract.Signals[contract.RequestPhaseDurationSignal]
	durationSignal := contract.Signals[requestDurationSignal]

	tests := []struct {
		name             string
		signals          map[string]string
		expectedMappings []Mapping
		expectedErr      string // substring of the expected error; empty when Mappings should succeed
	}{
		{
			name:    "Signal without attributes",
			signals: map[string]string{requestDurationSignal: requestDurationMetric},
			expectedMappings: []Mapping{
				{Signal: durationSignal, Attributes: map[string]string{}, PromQL: requestDurationMetric},
			},
		},
		{
			name: "One mapping per attribute value, ordered by key",
			signals: map[string]string{
				prefillKey: prefillMetric,
				decodeKey:  "test:decode_seconds",
			},
			expectedMappings: []Mapping{
				{Signal: phaseSignal, Attributes: map[string]string{contract.RequestPhaseAttribute: "decode"}, PromQL: "test:decode_seconds"},
				{Signal: phaseSignal, Attributes: map[string]string{contract.RequestPhaseAttribute: "prefill"}, PromQL: prefillMetric},
			},
		},
		{
			name:    "Whitespace around the selector",
			signals: map[string]string{`gen_ai.server.request.phase.duration { "gen_ai.inference.phase" = "queue" }`: "test:queue_seconds"},
			expectedMappings: []Mapping{
				{Signal: phaseSignal, Attributes: map[string]string{contract.RequestPhaseAttribute: "queue"}, PromQL: "test:queue_seconds"},
			},
		},
		{
			name:        "Same series written twice",
			signals:     map[string]string{queueKey: anyMetric, `gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="queue" }`: otherMetric},
			expectedErr: "map the same series",
		},
		{
			name:        "Required attribute missing",
			signals:     map[string]string{contract.RequestPhaseDurationSignal: prefillMetric},
			expectedErr: "requires attribute 'gen_ai.inference.phase'",
		},
		{
			name:        "Value not allowed",
			signals:     map[string]string{`gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="inference"}`: anyMetric},
			expectedErr: "does not allow 'inference'",
		},
		{
			name:        "Attribute not declared by the signal",
			signals:     map[string]string{`gen_ai.server.request.duration{"gen_ai.inference.phase"="queue"}`: anyMetric},
			expectedErr: "has no attribute 'gen_ai.inference.phase'",
		},
		{
			name:        "Unknown attribute",
			signals:     map[string]string{`gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="queue",stage="x"}`: anyMetric},
			expectedErr: "has no attribute 'stage'",
		},
		{
			name:        "Non-equality matcher",
			signals:     map[string]string{`gen_ai.server.request.phase.duration{"gen_ai.inference.phase"=~"queue"}`: anyMetric},
			expectedErr: "only '=' is allowed",
		},
		{
			name:        "Attribute set twice",
			signals:     map[string]string{`gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="queue","gen_ai.inference.phase"="decode"}`: anyMetric},
			expectedErr: "more than once",
		},
		{
			name:        "Signal name inside the braces",
			signals:     map[string]string{`{"gen_ai.server.request.phase.duration","gen_ai.inference.phase"="queue"}`: anyMetric},
			expectedErr: "must start with a contract signal name",
		},
		{
			name:        "Metric name matcher after the signal name",
			signals:     map[string]string{`gen_ai.server.request.phase.duration{__name__="x","gen_ai.inference.phase"="queue"}`: anyMetric},
			expectedErr: "not inside them",
		},
		{
			// The PromQL parser accepts unquoted dotted label names, so this sets the same attribute as the quoted form.
			name:    "Unquoted dotted attribute",
			signals: map[string]string{`gen_ai.server.request.phase.duration{gen_ai.inference.phase="queue"}`: anyMetric},
			expectedMappings: []Mapping{
				{Signal: phaseSignal, Attributes: map[string]string{contract.RequestPhaseAttribute: "queue"}, PromQL: anyMetric},
			},
		},
		{
			name:        "Unterminated braces",
			signals:     map[string]string{`gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="queue"`: anyMetric},
			expectedErr: "invalid attributes",
		},
		{
			name:        "Empty attribute value",
			signals:     map[string]string{`gen_ai.server.request.phase.duration{"gen_ai.inference.phase"=""}`: anyMetric},
			expectedErr: "does not allow ''",
		},
		{
			name:        "Empty attribute value next to a valid one",
			signals:     map[string]string{`gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="queue",stage=""}`: anyMetric},
			expectedErr: "has no attribute 'stage'",
		},
		{
			name:        "Empty PromQL for an attribute mapping",
			signals:     map[string]string{queueKey: ""},
			expectedErr: "is empty",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			profile := &Profile{Name: "test", Signals: test.signals}

			mappings, err := profile.Mappings()

			if test.expectedErr != "" {
				require.ErrorContains(t, err, test.expectedErr)
				require.Nil(t, mappings)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.expectedMappings, mappings)
		})
	}
}

func TestNewWithAttributes(t *testing.T) {
	// Keys with quoted attribute names must be quoted again in yaml.
	const profileYAML = `
name: test
signals:
  gen_ai.server.request.duration: test:e2e_request_latency_seconds
  'gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="prefill"}': test:prefill_seconds
  'gen_ai.server.request.phase.duration{"gen_ai.inference.phase"="decode"}': test:decode_seconds
`
	path := filepath.Join(t.TempDir(), "profile.yaml")
	require.NoError(t, os.WriteFile(path, []byte(profileYAML), 0o600))

	profile, err := New(path)
	require.NoError(t, err)

	mappings, err := profile.Mappings()
	require.NoError(t, err)
	require.Len(t, mappings, 3)
}
