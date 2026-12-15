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
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
	"sigs.k8s.io/yaml"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
)

// Profile maps the contract signals onto the engine's native metrics.
// A contract signal that is absent from Signals is one the engine does not provide.
type Profile struct {
	// Name identifies the engine, e.g. "vllm".
	Name string `json:"name"`
	// Signals maps contract signals to PromQL instant-vector selectors.
	// Histogram signals select native histogram families to preserve their buckets.
	//
	// If the signal has attributes, the key also sets their values, e.g.
	// `gen_ai.server.request.phase.duration{"gen_ai.server.request.phase"="prefill"}`, and the signal
	// gets one entry per value.
	Signals map[string]string `json:"signals"`
}

// Mapping is one parsed profile entry.
type Mapping struct {
	// Signal is the contract signal the mapping provides.
	Signal *contract.Signal
	// Attributes maps attribute names to the values this entry sets. Empty for signals without attributes.
	Attributes map[string]string
	// PromQL selects the engine's native metric.
	PromQL string
}

// Mappings parses and checks every profile entry, sorted by key. It returns all problems it finds at once.
func (p *Profile) Mappings() ([]Mapping, error) {
	keys := slices.Sorted(maps.Keys(p.Signals))
	mappings := make([]Mapping, 0, len(keys))
	seen := make(map[string]string, len(keys))
	var errs []error
	for _, key := range keys {
		m, err := newMapping(key, p.Signals[key])
		if err != nil {
			errs = append(errs, err)
			continue
		}
		canonical := m.Signal.Name + labels.FromMap(m.Attributes).String()
		if previous, exists := seen[canonical]; exists {
			errs = append(errs, fmt.Errorf("'%s' and '%s' map the same series of signal '%s'", previous, key, m.Signal.Name))
			continue
		}
		seen[canonical] = key
		mappings = append(mappings, m)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return mappings, nil
}

// New creates a new Profile from the yaml file in the given filepath.
func New(filepath string) (*Profile, error) {
	bytes, err := os.ReadFile(filepath)
	if err != nil {
		return nil, fmt.Errorf("failed to read profile from path '%s': %w", filepath, err)
	}
	profile := &Profile{}
	if err := yaml.UnmarshalStrict(bytes, profile); err != nil {
		return nil, fmt.Errorf("invalid profile yaml '%s': %w", filepath, err)
	}
	if err := validate(profile); err != nil {
		return nil, fmt.Errorf("invalid profile: %w", err)
	}

	return profile, nil
}

// validate checks that the profile is well formed and maps only contract signals.
func validate(profile *Profile) error {
	var errs []error
	if profile.Name == "" {
		errs = append(errs, errors.New("name is required"))
	}
	if len(profile.Signals) == 0 {
		errs = append(errs, errors.New("signals map must contain at least one signal"))
	}
	if _, err := profile.Mappings(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// newMapping parses and checks one profile entry.
func newMapping(key, promQL string) (Mapping, error) {
	name, attributes, err := parseKey(key)
	if err != nil {
		return Mapping{}, err
	}
	signal, ok := contract.Signals[name]
	if !ok {
		return Mapping{}, fmt.Errorf("'%s' is not a contract signal", name)
	}
	if err := validateAttributes(signal, attributes); err != nil {
		return Mapping{}, err
	}
	if promQL == "" {
		return Mapping{}, fmt.Errorf("the value for signal '%s' is empty", key)
	}
	return Mapping{Signal: signal, Attributes: attributes, PromQL: promQL}, nil
}

// parseKey splits a key into the signal name and its attribute values. The braces are parsed as a PromQL
// selector; the name before them is not, because PromQL can't parse an unquoted dotted name.
func parseKey(key string) (string, map[string]string, error) {
	attributes := map[string]string{}
	open := strings.IndexByte(key, '{')
	if open < 0 {
		return strings.TrimSpace(key), attributes, nil
	}
	name := strings.TrimSpace(key[:open])
	if name == "" {
		return "", nil, fmt.Errorf("'%s' must start with a contract signal name", key)
	}
	matchers, err := parser.NewParser(parser.Options{}).ParseMetricSelector(key[open:])
	if err != nil {
		return "", nil, fmt.Errorf("'%s' has invalid attributes: %w", key, err)
	}
	for _, m := range matchers {
		if m.Name == model.MetricNameLabel {
			return "", nil, fmt.Errorf("'%s' must name the signal before the braces, not inside them", key)
		}
		// The key sets values rather than matching them, so only '=' makes sense here.
		if m.Type != labels.MatchEqual {
			return "", nil, fmt.Errorf("'%s' sets attribute '%s' with '%s'; only '=' is allowed", key, m.Name, m.Type)
		}
		if _, exists := attributes[m.Name]; exists {
			return "", nil, fmt.Errorf("'%s' sets attribute '%s' more than once", key, m.Name)
		}
		attributes[m.Name] = m.Value
	}
	return name, attributes, nil
}

// validateAttributes checks that the entry sets every attribute the signal declares, and nothing else, with allowed values.
func validateAttributes(signal *contract.Signal, attributes map[string]string) error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(attributes)) {
		declared, ok := signal.Attribute(name)
		if !ok {
			errs = append(errs, fmt.Errorf("signal '%s' has no attribute '%s'", signal.Name, name))
			continue
		}
		if value := attributes[name]; !declared.Allows(value) {
			errs = append(errs, fmt.Errorf("attribute '%s' of signal '%s' does not allow '%s'; allowed values: %s",
				name, signal.Name, value, strings.Join(declared.Values, ", ")))
		}
	}
	for _, declared := range signal.Attributes {
		if _, ok := attributes[declared.Name]; !ok {
			errs = append(errs, fmt.Errorf("signal '%s' requires attribute '%s'", signal.Name, declared.Name))
		}
	}
	return errors.Join(errs...)
}
