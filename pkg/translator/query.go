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
	"errors"
	"fmt"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/model"
	"github.com/prometheus/otlptranslator"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
)

// newMapping parses a profile mapping: one instant-vector selector, or a sum of them for a gauge signal.
func newMapping(signal *contract.Signal, source string) (mapping, error) {
	convert, err := converterFor(signal)
	if err != nil {
		return mapping{}, err
	}
	expr, err := parser.NewParser(parser.Options{}).ParseExpr(source)
	if err != nil {
		return mapping{}, fmt.Errorf("signal '%s': %w", signal.Name, err)
	}
	terms, err := sumTerms(expr)
	if err != nil {
		return mapping{}, fmt.Errorf("signal '%s': %w", signal.Name, err)
	}
	for _, selector := range terms {
		// Smoothed and anchored selectors read samples around the evaluation time, which a single scrape does not hold.
		if selector.OriginalOffset != 0 || selector.OriginalOffsetExpr != nil || selector.Timestamp != nil || selector.StartOrEnd != 0 ||
			selector.Smoothed || selector.Anchored {
			return mapping{}, fmt.Errorf("signal '%s': time modifiers are unsupported because mappings only see the current scrape", signal.Name)
		}
	}
	// Adding histograms would need identical bucket boundaries on every term, which no profile needs yet.
	// Counters can reset separately, and rate() would read a drop in their sum as a reset of the whole total and
	// count the terms that did not reset again.
	if len(terms) > 1 && signal.Type != otlptranslator.MetricTypeGauge {
		return mapping{}, fmt.Errorf("signal '%s': a sum of selectors is supported for only gauge signals", signal.Name)
	}
	return mapping{signal: signal, native: source, convert: convert, selectors: terms}, nil
}

// sumTerms returns the selectors of `a + b + ...`, or the one selector of a plain mapping.
// PromQL parses a chain of additions left-associatively, so only the left operand can be another sum.
// Parentheses, other operators and scalars are refused to keep the accepted language to what a profile needs.
func sumTerms(expr parser.Expr) ([]*parser.VectorSelector, error) {
	switch e := expr.(type) {
	case *parser.VectorSelector:
		return []*parser.VectorSelector{e}, nil
	case *parser.BinaryExpr:
		if e.Op != parser.ADD {
			break
		}
		// on() and ignoring() would pair series on a subset of their labels, so a term with an extra label could be
		// folded into another series instead of being refused.
		// The parser leaves MatchingLabels nil only when neither is written, so even an empty ignoring() is refused.
		// group_left and group_right can only follow on() or ignoring(), so they are refused here too.
		if vm := e.VectorMatching; vm != nil && vm.MatchingLabels != nil {
			return nil, errors.New("vector matching modifiers are unsupported because terms match on their full label set")
		}
		right, ok := e.RHS.(*parser.VectorSelector)
		if !ok {
			break
		}
		left, err := sumTerms(e.LHS)
		if err != nil {
			return nil, err
		}
		return append(left, right), nil
	}
	return nil, errors.New("mapping must be an instant-vector selector, or a sum of them, over the current scrape")
}

// selectMetrics filters whole metric families, preserving classic histogram samples and types.
func (m mapping) selectMetrics(families map[string]*dto.MetricFamily) ([]prometheus.Metric, error) {
	if len(m.selectors) > 1 {
		return m.selectSum(families)
	}
	selector := m.selectors[0]
	var metrics []prometheus.Metric
	seen := make(map[string]struct{})
	for _, family := range families {
		if selector.Name != "" && family.GetName() != selector.Name {
			continue
		}
		selected := &dto.MetricFamily{Name: family.Name, Help: family.Help, Type: family.Type}
		for _, sample := range family.GetMetric() {
			ls := labelsOf(sample)
			ls[string(model.MetricNameLabel)] = family.GetName()
			if matches(selector.LabelMatchers, ls) {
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

// selectSum adds the gauge series of every term that carry the same labels, all read from the same scrape.
// Every term must select exactly the same label sets, with empty labels treated as absent as in Prometheus.
// The whole mapping is refused otherwise, because dropping the unpaired series as PromQL does would export a
// plausible total that leaves part of the quantity out.
// A native series selected by two terms is refused too, since it would be counted twice.
func (m mapping) selectSum(families map[string]*dto.MetricFamily) ([]prometheus.Metric, error) {
	var sums map[string]float64
	var keys map[string]prometheus.Labels
	counted := make(map[string]struct{})
	for i, selector := range m.selectors {
		term := make(map[string]float64)
		termKeys := make(map[string]prometheus.Labels)
		seen := make(map[string]struct{})
		for _, family := range families {
			// Skipping other families early saves building label maps for every sample of a large scrape.
			if selector.Name != "" && family.GetName() != selector.Name {
				continue
			}
			for _, sample := range family.GetMetric() {
				ls := labelsOf(sample)
				ls[string(model.MetricNameLabel)] = family.GetName()
				if !matches(selector.LabelMatchers, ls) {
					continue
				}
				if err := expectType(m.signal, family, dto.MetricType_GAUGE); err != nil {
					return nil, err
				}
				// A missing payload or value would read as 0 and quietly shrink the total.
				if g := sample.GetGauge(); g == nil || g.Value == nil {
					return nil, fmt.Errorf("signal '%s': native metric '%s' has a sample without gauge data", m.signal.Name, family.GetName())
				}
				native := labels.FromMap(ls).String()
				delete(ls, string(model.MetricNameLabel))
				// A label set repeated inside this term is reported as such before overlap with other terms.
				if err := m.checkLabels(seen, ls); err != nil {
					return nil, err
				}
				if _, exists := counted[native]; exists {
					return nil, fmt.Errorf("signal '%s': native series %s is selected by more than one term", m.signal.Name, native)
				}
				counted[native] = struct{}{}
				key := labels.FromMap(ls).String()
				term[key] = sample.GetGauge().GetValue()
				termKeys[key] = ls
			}
		}
		if i == 0 {
			sums, keys = term, termKeys
			continue
		}
		if !sameKeys(sums, term) {
			return nil, fmt.Errorf("signal '%s': terms '%s' and '%s' do not select the same label sets",
				m.signal.Name, m.selectors[0], selector)
		}
		for key, value := range term {
			sums[key] += value
		}
	}
	desc := func(ls prometheus.Labels) *prometheus.Desc {
		return prometheus.NewDesc(m.signal.PrometheusName, m.signal.Description, nil, ls)
	}
	metrics := make([]prometheus.Metric, 0, len(sums))
	for key, value := range sums {
		metric, err := prometheus.NewConstMetric(desc(keys[key]), prometheus.GaugeValue, value)
		if err != nil {
			return nil, fmt.Errorf("building '%s': %w", m.signal.Name, err)
		}
		metrics = append(metrics, metric)
	}
	return metrics, nil
}

// sameKeys reports whether two terms selected the same label sets.
func sameKeys(a, b map[string]float64) bool {
	if len(a) != len(b) {
		return false
	}
	for key := range b {
		if _, ok := a[key]; !ok {
			return false
		}
	}
	return true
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
