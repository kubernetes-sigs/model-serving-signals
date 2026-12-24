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

// Package contract defines the model-serving signal contract.
// It is the single place where contract signals are defined; all other packages import them from here.
package contract

import (
	"fmt"
	"slices"

	"github.com/prometheus/otlptranslator"
	"go.opentelemetry.io/otel/semconv/v1.41.0/genaiconv"
	"k8s.io/component-base/metrics"
)

var (
	// Signals holds every contract signal, keyed by name. Populated in init function.
	Signals = map[string]*Signal{}

	// otelMetricNamer applies the OpenTelemetry-to-Prometheus naming rules used by Prometheus itself:
	// dots become underscores and unit/type suffixes (e.g. "_seconds", "_total") are appended.
	otelMetricNamer = otlptranslator.NewMetricNamer("", otlptranslator.UnderscoreEscapingWithSuffixes)

	// otelLabelNamer turns attribute names into Prometheus label names, e.g. dots become underscores.
	otelLabelNamer = otlptranslator.LabelNamer{}
)

const (
	// requestCounterUnit is the OTel annotation unit for request counts.
	requestCounterUnit = "{request}"
	// ratioUnit is the OTel unit for a dimensionless ratio.
	ratioUnit = "1"
	// secondsUnit is the OTel unit for durations.
	secondsUnit = "s"

	// RequestPhaseDurationSignal is the time a request spends in each phase, split by RequestPhaseAttribute.
	RequestPhaseDurationSignal = "gen_ai.server.request.phase.duration"
	// RequestPhaseAttribute is the phase a RequestPhaseDurationSignal series belongs to.
	RequestPhaseAttribute = "gen_ai.inference.phase"
)

// init registers the contract signals. Adding a signal to the contract means adding it here.
func init() {
	// Signals adopted verbatim from the OpenTelemetry GenAI semantic conventions.
	// semconv v1.41.0 is the last opentelemetry-go release that ships GenAI conventions; they have since moved to
	// https://github.com/open-telemetry/semantic-conventions-genai, which has no Go package yet.
	mustRegister(newSignalFromGenAiInstrument(genaiconv.ServerRequestDuration{}, otlptranslator.MetricTypeHistogram, metrics.ALPHA))
	mustRegister(newSignalFromGenAiInstrument(genaiconv.ServerTimeToFirstToken{}, otlptranslator.MetricTypeHistogram, metrics.ALPHA))
	mustRegister(newSignalFromGenAiInstrument(genaiconv.ServerTimePerOutputToken{}, otlptranslator.MetricTypeHistogram, metrics.ALPHA))

	// Signals defined by this project following the OpenTelemetry GenAI naming conventions until OpenTelemetry standardizes equivalents.
	mustRegister(newSignal("gen_ai.server.request.queued", requestCounterUnit, otlptranslator.MetricTypeGauge, "Number of requests admitted by the server but not yet scheduled into a batch.", metrics.ALPHA))
	mustRegister(newSignal("gen_ai.server.request.running", requestCounterUnit, otlptranslator.MetricTypeGauge, "Number of requests executing forward passes.", metrics.ALPHA))
	mustRegister(newSignal("gen_ai.server.kv_cache.utilization", ratioUnit, otlptranslator.MetricTypeGauge, "Fraction of the device KV cache in use by requests, from 0 to 1. Engines may count in fixed-size blocks or tokens; a partly filled block counts as used. Cached entries that can be evicted count as free. When an engine reports several series (for example per KV pool or data-parallel rank), combine them with max, not sum.", metrics.ALPHA))
	mustRegister(newSignal(RequestPhaseDurationSignal, secondsUnit, otlptranslator.MetricTypeHistogram, "Time a request spends in one phase on the server, broken down by phase: queue, prefill or decode. Each request records one observation per phase, so compute quantiles per phase; a quantile across all phases does not describe any request.", metrics.ALPHA,
		attribute{name: RequestPhaseAttribute, values: []string{"queue", "prefill", "decode"}}))
}

// mustRegister adds a signal to Signals. It panics on error, since init has no caller to return it to.
func mustRegister(s *Signal, err error) {
	if err != nil {
		panic(err)
	}
	Signals[s.Name] = s
}

func newSignalFromGenAiInstrument(i genaiconvInstrument, t otlptranslator.MetricType, stability metrics.StabilityLevel) (*Signal, error) {
	return newSignal(i.Name(), i.Unit(), t, i.Description(), stability)
}

// attribute declares a contract attribute and the values it may take.
type attribute struct {
	name   string
	values []string
}

// newSignal builds a contract signal. The description is prefixed with the stability level, e.g. "[ALPHA] ...",
// following the Kubernetes metrics convention for HELP text.
func newSignal(name string, unit string, metricType otlptranslator.MetricType, description string, stability metrics.StabilityLevel, attributes ...attribute) (*Signal, error) {
	metric := otlptranslator.Metric{Name: name, Unit: unit, Type: metricType}
	prometheusName, err := otelMetricNamer.Build(metric)
	if err != nil {
		// Contract signal names are static and validated by tests, so this is a programming error.
		return nil, fmt.Errorf("contract signal '%s' has an invalid name: %w", name, err)
	}

	metricTypeName := typeName(metricType)

	attrs := make([]Attribute, 0, len(attributes))
	for _, a := range attributes {
		attr, err := newAttribute(a)
		if err != nil {
			return nil, fmt.Errorf("contract signal '%s': %w", name, err)
		}
		attrs = append(attrs, attr)
	}

	return &Signal{
		Metric:         metric,
		Description:    fmt.Sprintf("[%s] %s", stability, description),
		PrometheusName: prometheusName,
		MetricTypeName: metricTypeName,
		Attributes:     attrs,
	}, nil
}

// newAttribute builds a contract attribute with its Prometheus label name.
func newAttribute(a attribute) (Attribute, error) {
	if len(a.values) == 0 {
		return Attribute{}, fmt.Errorf("attribute '%s' declares no values", a.name)
	}
	prometheusName, err := otelLabelNamer.Build(a.name)
	if err != nil {
		return Attribute{}, fmt.Errorf("attribute '%s' has an invalid name: %w", a.name, err)
	}
	return Attribute{Name: a.name, PrometheusName: prometheusName, Values: slices.Clone(a.values)}, nil
}

// typeName returns a human-readable name for an instrument type, for logs and error messages.
func typeName(t otlptranslator.MetricType) string {
	switch t {
	case otlptranslator.MetricTypeHistogram:
		return "histogram"
	case otlptranslator.MetricTypeGauge:
		return "gauge"
	case otlptranslator.MetricTypeMonotonicCounter:
		return "counter"
	default:
		return "unknown"
	}
}

// IsSignal reports whether the given name is a contract signal.
func IsSignal(name string) bool {
	_, ok := Signals[name]
	return ok
}

// genaiconvInstrument is the common shape of the generated genaiconv metric types.
type genaiconvInstrument interface {
	Name() string
	Unit() string
	Description() string
}

// Signal describes one contract signal using OpenTelemetry metric semantics.
type Signal struct {
	otlptranslator.Metric
	Description    string
	PrometheusName string
	MetricTypeName string
	// Attributes are added to every series of the signal. Profiles set their values; native labels
	// are still passed through.
	Attributes []Attribute
}

// Attribute is a contract attribute with a fixed set of allowed values.
type Attribute struct {
	// Name is the OpenTelemetry attribute name, e.g. "gen_ai.inference.phase".
	Name string
	// PrometheusName is the label name the attribute is exported under, e.g. "gen_ai_inference_phase".
	PrometheusName string
	// Values lists the values the attribute may take.
	Values []string
}

// Attribute returns the signal's attribute with the given name, and whether the signal declares it.
func (s *Signal) Attribute(name string) (Attribute, bool) {
	for _, a := range s.Attributes {
		if a.Name == name {
			return a, true
		}
	}
	return Attribute{}, false
}

// Allows reports whether value is one of the attribute's allowed values.
func (a Attribute) Allows(value string) bool {
	return slices.Contains(a.Values, value)
}

// String returns a compact description of the signal for logs and error messages.
func (s *Signal) String() string {
	return fmt.Sprintf("{Name: %s, Unit: %s, Type: %s}", s.Name, s.Unit, s.MetricTypeName)
}
