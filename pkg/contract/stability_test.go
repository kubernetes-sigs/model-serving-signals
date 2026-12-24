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

package contract

import (
	"flag"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/prometheus/otlptranslator"
	"k8s.io/component-base/metrics"
	"sigs.k8s.io/yaml"
)

var update = flag.Bool("update", false, "update the golden contract signals file")

// goldenSignal is the reviewable snapshot of a contract signal. Its stability level is carried in the
// Description prefix (e.g. "[ALPHA] ..."), so bumping a signal's stability shows up as a diff here too.
type goldenSignal struct {
	Name           string            `json:"name"`
	Unit           string            `json:"unit"`
	Type           string            `json:"type"`
	PrometheusName string            `json:"prometheusName"`
	Description    string            `json:"description"`
	Attributes     []goldenAttribute `json:"attributes,omitempty"`
}

// goldenAttribute is the reviewable snapshot of a contract attribute, so changing its name or allowed values
// shows up as a diff too.
type goldenAttribute struct {
	Name           string   `json:"name"`
	PrometheusName string   `json:"prometheusName"`
	Values         []string `json:"values"`
}

// TestSignalsGolden locks the contract: any change to a signal's name, unit, type, Prometheus name,
// description, or stability must be an explicit, reviewed change to the golden file. Regenerate it with
// `make update-contract-golden` and review the resulting diff.
func TestSignalsGolden(t *testing.T) {
	golden := filepath.Join("testdata", "signals.yaml")

	snapshot := make([]goldenSignal, 0, len(Signals))
	for _, s := range Signals {
		snapshot = append(snapshot, goldenSignal{
			Name:           s.Name,
			Unit:           s.Unit,
			Type:           s.MetricTypeName,
			PrometheusName: s.PrometheusName,
			Description:    s.Description,
			Attributes:     goldenAttributes(s.Attributes),
		})
	}
	sort.Slice(snapshot, func(i, j int) bool { return snapshot[i].Name < snapshot[j].Name })

	got, err := yaml.Marshal(snapshot)
	if err != nil {
		t.Fatalf("failed to marshal contract signals: %v", err)
	}

	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatalf("failed to update golden file: %v", err)
		}
	}

	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("failed to read golden file (create it with `make update-contract-golden`): %v", err)
	}

	if string(got) != string(want) {
		t.Errorf("contract signals differ from the golden file; if this change is intended, regenerate it with `make update-contract-golden` and review the diff.\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func goldenAttributes(attributes []Attribute) []goldenAttribute {
	golden := make([]goldenAttribute, 0, len(attributes))
	for _, a := range attributes {
		golden = append(golden, goldenAttribute(a))
	}
	return golden
}

// TestCounterSignal covers what the golden file does not yet: no contract signal is a counter.
func TestCounterSignal(t *testing.T) {
	signal, err := newSignal("gen_ai.server.test.tokens", "{token}", otlptranslator.MetricTypeMonotonicCounter, "Test token counter.", metrics.ALPHA)
	if err != nil {
		t.Fatal(err)
	}
	if signal.PrometheusName != "gen_ai_server_test_tokens_total" || signal.MetricTypeName != "counter" {
		t.Errorf("PrometheusName = %s, MetricTypeName = %s; want gen_ai_server_test_tokens_total, counter", signal.PrometheusName, signal.MetricTypeName)
	}
}

func TestAttributes(t *testing.T) {
	signal := Signals[RequestPhaseDurationSignal]
	attr, ok := signal.Attribute(RequestPhaseAttribute)
	if !ok {
		t.Fatalf("signal %s does not declare attribute %s", RequestPhaseDurationSignal, RequestPhaseAttribute)
	}
	if want := "gen_ai_inference_phase"; attr.PrometheusName != want {
		t.Errorf("PrometheusName = %s, want %s", attr.PrometheusName, want)
	}
	for _, phase := range []string{"queue", "prefill", "decode"} {
		if !attr.Allows(phase) {
			t.Errorf("attribute %s does not allow %q", RequestPhaseAttribute, phase)
		}
	}
	if attr.Allows("inference") {
		t.Errorf("attribute %s allows %q, which overlaps prefill and decode", RequestPhaseAttribute, "inference")
	}
	if _, ok := Signals["gen_ai.server.request.duration"].Attribute(RequestPhaseAttribute); ok {
		t.Errorf("signal gen_ai.server.request.duration unexpectedly declares %s", RequestPhaseAttribute)
	}
}

func TestNewSignalRejectsAttributeWithoutValues(t *testing.T) {
	_, err := newSignal("gen_ai.test", secondsUnit, otlptranslator.MetricTypeHistogram, "test", metrics.ALPHA, attribute{name: "gen_ai.test.attr"})
	if err == nil {
		t.Fatal("expected an error for an attribute without values")
	}
}

func TestNewSignalRejectsInvalidAttributeName(t *testing.T) {
	_, err := newSignal("gen_ai.test", secondsUnit, otlptranslator.MetricTypeHistogram, "test", metrics.ALPHA, attribute{name: "", values: []string{"a"}})
	if err == nil {
		t.Fatal("expected an error for an attribute with an empty name")
	}
}
