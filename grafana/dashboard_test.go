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

// Package grafana_test checks that the rendered dashboard shows every contract signal and nothing else, so it
// stays complete and works unchanged for every engine. `make verify-grafana` checks that it renders.
package grafana_test

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/prometheus/otlptranslator"

	"sigs.k8s.io/model-serving-signals/pkg/contract"
)

const dashboardFile = "dashboards_out/model-serving-signals.json"

var (
	// Parts of a PromQL query that never contain a metric name: label matchers, ranges, grouping labels,
	// strings and dashboard variables. label_values() also names a label after its metric.
	nonMetric = regexp.MustCompile(`\{[^}]*\}|\[[^\]]*\]|\b(by|without)\s*\([^)]*\)|"[^"]*"|\$\w+|,\s*\w+\)`)

	// An identifier not followed by "(" is a metric name; one followed by "(" is a function call.
	identifier = regexp.MustCompile(`([a-zA-Z_:][a-zA-Z0-9_:]*)\s*(\()?`)
)

func TestDashboard(t *testing.T) {
	used := map[string]bool{}
	for _, name := range dashboardMetrics(t) {
		used[name] = true
	}
	allowed := map[string]bool{}
	for _, signal := range contract.Signals {
		allowed[signal.PrometheusName] = true
		if signal.Type == otlptranslator.MetricTypeHistogram {
			for _, suffix := range []string{"_bucket", "_sum", "_count"} {
				allowed[signal.PrometheusName+suffix] = true
			}
		}
	}

	tests := []struct {
		name string
		// problems returns one message per violation.
		problems func() []string
	}{
		{
			name: "every contract signal has a panel",
			problems: func() []string {
				var missing []string
				for _, signal := range contract.Signals {
					if !used[signal.PrometheusName] && !used[signal.PrometheusName+"_bucket"] && !used[signal.PrometheusName+"_count"] {
						missing = append(missing, fmt.Sprintf("no panel shows %s (%s); add one in mixin.libsonnet", signal.Name, signal.PrometheusName))
					}
				}
				return missing
			},
		},
		{
			name: "queries use only contract signals",
			problems: func() []string {
				var unknown []string
				for name := range used {
					if !allowed[name] {
						unknown = append(unknown, fmt.Sprintf("dashboard queries %s, which is not a contract signal", name))
					}
				}
				return unknown
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, p := range tc.problems() {
				t.Error(p)
			}
		})
	}
}

// dashboardMetrics returns the metric names used by the dashboard's panel and variable queries.
func dashboardMetrics(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(dashboardFile)
	if err != nil {
		t.Fatalf("reading %s: %v", dashboardFile, err)
	}
	var d struct {
		Panels []struct {
			Targets []struct {
				Expr string `json:"expr"`
			} `json:"targets"`
		} `json:"panels"`
		Templating struct {
			List []struct {
				Query any `json:"query"`
			} `json:"list"`
		} `json:"templating"`
	}
	if err := json.Unmarshal(data, &d); err != nil {
		t.Fatalf("parsing %s: %v", dashboardFile, err)
	}

	var queries []string
	for _, p := range d.Panels {
		for _, target := range p.Targets {
			queries = append(queries, target.Expr)
		}
	}
	for _, v := range d.Templating.List {
		if q, ok := v.Query.(string); ok && strings.HasPrefix(q, "label_values(") {
			queries = append(queries, q)
		}
	}

	var names []string
	for _, q := range queries {
		found := 0
		for _, m := range identifier.FindAllStringSubmatch(nonMetric.ReplaceAllString(q, " "), -1) {
			if m[2] == "" {
				names = append(names, m[1])
				found++
			}
		}
		if found == 0 {
			t.Errorf("query %q selects no metric", q)
		}
	}
	return names
}
