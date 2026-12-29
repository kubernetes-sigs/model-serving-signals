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

package translator

import (
	"fmt"
	"maps"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
	"sigs.k8s.io/model-serving-signals/pkg/profile"
)

// newMapping parses a profile entry's PromQL and turns its attributes into Prometheus labels.
func newMapping(pm profile.Mapping) (mapping, error) {
	signal, source := pm.Signal, pm.PromQL
	convert, err := converterFor(signal)
	if err != nil {
		return mapping{}, err
	}
	expr, err := parser.NewParser(parser.Options{}).ParseExpr(source)
	if err != nil {
		return mapping{}, fmt.Errorf("signal '%s': %w", signal.Name, err)
	}
	selector, ok := expr.(*parser.VectorSelector)
	if !ok {
		return mapping{}, fmt.Errorf("signal '%s': mapping must be an instant-vector selector over the current scrape", signal.Name)
	}
	if selector.OriginalOffset != 0 || selector.OriginalOffsetExpr != nil || selector.Timestamp != nil || selector.StartOrEnd != 0 {
		return mapping{}, fmt.Errorf("signal '%s': time modifiers are unsupported because mappings only see the current scrape", signal.Name)
	}
	attributes, err := attributeLabels(signal, pm.Attributes)
	if err != nil {
		return mapping{}, err
	}
	return mapping{signal: signal, attributes: attributes, native: source, convert: convert, selector: selector}, nil
}

// attributeLabels turns contract attribute values, keyed by attribute name, into Prometheus labels.
func attributeLabels(signal *contract.Signal, values map[string]string) (prometheus.Labels, error) {
	labels := make(prometheus.Labels, len(values))
	for name, value := range values {
		attribute, ok := signal.Attributes[name]
		if !ok {
			return nil, fmt.Errorf("signal '%s' has no attribute '%s'", signal.Name, name)
		}
		labels[attribute.PrometheusName] = value
	}
	return labels, nil
}

// selectMetrics filters whole metric families, preserving classic histogram samples and types.
// seen holds the output label sets already emitted for the signal, across all of its mappings. It is only
// updated when the whole mapping succeeds, so a rejected mapping leaves nothing behind.
func (m mapping) selectMetrics(families map[string]*dto.MetricFamily, seen map[string]struct{}) ([]prometheus.Metric, error) {
	var metrics []prometheus.Metric
	added := make(map[string]struct{})
	for _, family := range families {
		if m.selector.Name != "" && family.GetName() != m.selector.Name {
			continue
		}
		selected := &dto.MetricFamily{Name: family.Name, Help: family.Help, Type: family.Type}
		for _, sample := range family.GetMetric() {
			ls := labelsOf(sample)
			ls[string(model.MetricNameLabel)] = family.GetName()
			if matches(m.selector.LabelMatchers, ls) {
				delete(ls, string(model.MetricNameLabel))
				if err := m.addAttributes(ls); err != nil {
					return nil, err
				}
				if err := m.checkLabels(seen, added, ls); err != nil {
					return nil, err
				}
				selected.Metric = append(selected.Metric, sample)
			}
		}
		if len(selected.Metric) == 0 {
			continue
		}
		converted, err := m.convert(m.signal, m.attributes, selected)
		if err != nil {
			return nil, err
		}
		metrics = append(metrics, converted...)
	}
	maps.Copy(seen, added)
	return metrics, nil
}

// addAttributes adds the mapping's attribute labels to a native label set. If a native label already has
// the same name it returns an error, because keeping either value would silently drop the other.
func (m mapping) addAttributes(ls map[string]string) error {
	for name, value := range m.attributes {
		if _, exists := ls[name]; exists {
			return fmt.Errorf("signal '%s': native label '%s' clashes with the contract attribute of the same name", m.signal.Name, name)
		}
		ls[name] = value
	}
	return nil
}

// checkLabels rejects series that collide when renamed to the contract metric, either with series from the
// signal's other mappings (seen) or with earlier series of this mapping (added).
func (m mapping) checkLabels(seen, added map[string]struct{}, ls map[string]string) error {
	key := labels.FromMap(ls).String()
	_, inSeen := seen[key]
	_, inAdded := added[key]
	if inSeen || inAdded {
		return fmt.Errorf("signal '%s': duplicate label set %s after removing the native metric name", m.signal.Name, key)
	}
	added[key] = struct{}{}
	return nil
}

func matches(matchers []*labels.Matcher, ls prometheus.Labels) bool {
	for _, matcher := range matchers {
		if !matcher.Matches(ls[matcher.Name]) {
			return false
		}
	}
	return true
}
