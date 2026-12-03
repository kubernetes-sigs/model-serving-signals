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

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
)

func newMapping(signal *contract.Signal, source string) (mapping, error) {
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
	return mapping{signal: signal, native: source, convert: convert, selector: selector}, nil
}

// selectMetrics filters whole metric families, preserving classic histogram samples and types.
func (m mapping) selectMetrics(families map[string]*dto.MetricFamily) ([]prometheus.Metric, error) {
	var metrics []prometheus.Metric
	seen := make(map[string]struct{})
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
				if err := m.checkLabels(seen, ls); err != nil {
					return nil, err
				}
				selected.Metric = append(selected.Metric, sample)
			}
		}
		if len(selected.Metric) == 0 {
			continue
		}
		converted, err := m.convert(m.signal, selected)
		if err != nil {
			return nil, err
		}
		metrics = append(metrics, converted...)
	}
	return metrics, nil
}

// checkLabels rejects series that collide when renamed to the contract metric.
func (m mapping) checkLabels(seen map[string]struct{}, ls map[string]string) error {
	key := labels.FromMap(ls).String()
	if _, exists := seen[key]; exists {
		return fmt.Errorf("signal '%s': duplicate label set %s after removing the native metric name", m.signal.Name, key)
	}
	seen[key] = struct{}{}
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
