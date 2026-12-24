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

// Monitoring mixin for the model server metrics contract.
//
// Every query uses only contract signal names (gen_ai_server_*), so the dashboard works unchanged for any engine
// the exporter supports. Native engine labels are passed through by the exporter and differ between engines, so
// queries aggregate them away and filter only on labels Prometheus adds at scrape time.

local g = import 'github.com/grafana/grafonnet/gen/grafonnet-latest/main.libsonnet';

local dashboard = g.dashboard;
local variable = dashboard.variable;
local row = g.panel.row;
local timeSeries = g.panel.timeSeries;
local prometheus = g.query.prometheus;

{
  _config+:: {
    // Extra matchers added to every query, e.g. 'job="model-serving-signals"'.
    modelServingSelector: '',

    // Set showMultiCluster to add a cluster dropdown when several clusters share one Prometheus (e.g. Thanos,
    // Mimir). clusterLabel is the label that identifies the cluster on every series.
    showMultiCluster: false,
    clusterLabel: 'cluster',

    dashboardUid: 'model-serving-signals',
    dashboardTitle: 'Model Serving Signals',
    dashboardTags: ['model-serving-signals'],
    dashboardRefresh: '30s',
    dashboardTimezone: 'utc',
    dashboardPeriod: 'now-1h',

    // Percentiles shown on each latency panel, one line per workload and percentile.
    latencyQuantiles: [0.5, 0.99],
  },

  grafanaDashboards+:: {
    local cfg = $._config,

    // Every engine provides the request duration histogram, so it is used to populate the label dropdowns.
    local variableMetric = 'gen_ai_server_request_duration_seconds_count',

    local datasourceVariable =
      variable.datasource.new('datasource', 'prometheus')
      + variable.datasource.generalOptions.withLabel('Data source'),

    local labelVariable(label, selector) =
      variable.query.new(label)
      + variable.query.withDatasourceFromVariable(datasourceVariable)
      + variable.query.queryTypes.withLabelValues(label, if selector == '' then variableMetric else '%s{%s}' % [variableMetric, selector])
      + variable.query.generalOptions.withLabel(label)
      + variable.query.selectionOptions.withMulti()
      + variable.query.selectionOptions.withIncludeAll(customAllValue='.*')
      + variable.query.refresh.onTime()
      + variable.query.withSort(type='alphabetical'),

    // Dropdown labels, outermost first. Each dropdown only lists values matching the ones before it. They are all
    // added by Prometheus at scrape time, so they exist for every engine.
    local filterLabels = (if cfg.showMultiCluster then [cfg.clusterLabel] else []) + ['namespace', 'job', 'pod'],

    // selectorFor returns the matchers for the first n filter labels, plus the configured selector.
    local selectorFor(n) = std.join(', ', std.filter(
      function(m) m != '',
      [cfg.modelServingSelector] + ['%s=~"$%s"' % [l, l] for l in filterLabels[:n]],
    )),

    local selector = selectorFor(std.length(filterLabels)),

    // A workload is every filter label except pod. Histograms are aggregated per workload, never across workloads:
    // engines choose their own bucket boundaries, and summing buckets with different boundaries gives a meaningless
    // quantile. Every pod of a workload runs the same engine, so its buckets line up.
    local workloadLabels = std.filter(function(l) l != 'pod', filterLabels),
    local workloadLegend = std.join('/', ['{{%s}}' % l for l in workloadLabels]),
    local podLegend = std.join('/', ['{{%s}}' % l for l in workloadLabels + ['pod']]),
    local by(labels) = std.join(', ', labels),
    local sumBy(labels) = if labels == [] then 'sum' else 'sum by (%s) ' % by(labels),

    local target(expr, legend) =
      prometheus.new('$datasource', expr)
      + prometheus.withLegendFormat(legend),

    local panel(title, description, unit, targets) =
      timeSeries.new(title)
      + timeSeries.panelOptions.withDescription(description)
      + timeSeries.queryOptions.withDatasource('prometheus', '$datasource')
      + timeSeries.queryOptions.withTargets(targets)
      + timeSeries.standardOptions.withUnit(unit)
      + timeSeries.standardOptions.withMin(0)
      + timeSeries.options.tooltip.withMode('multi')
      + timeSeries.options.tooltip.withSort('desc')
      + timeSeries.fieldConfig.defaults.custom.withFillOpacity(10)
      + timeSeries.fieldConfig.defaults.custom.withShowPoints('never'),

    // Histogram: request rate is the per-second rate of the _count counter.
    local requestRate(labels, legend) =
      target(
        '%s(rate(gen_ai_server_request_duration_seconds_count{%s}[$__rate_interval]))' % [sumBy(labels), selector],
        legend,
      ),

    // Gauge: summed as is; rate() would be meaningless.
    local gaugeSum(metric, labels, legend) =
      target(
        '%s(%s{%s})' % [sumBy(labels), metric, selector],
        legend,
      ),

    // Ratio gauge: max, not sum; the contract says several series of a ratio combine with max.
    local gaugeMax(metric, labels, legend) =
      target(
        'max by (%s) (%s{%s})' % [by(labels), metric, selector],
        legend,
      ),

    // Counter: per-second rate. Several series of one engine add up to its total.
    local counterRate(metric, labels, legend) =
      target(
        '%s(rate(%s{%s}[$__rate_interval]))' % [sumBy(labels), metric, selector],
        legend,
      ),

    // Histogram: quantile from the bucket counters' rate, per workload.
    local latencyPanel(title, description, metric) =
      panel(
        title,
        description + ' One line per workload and percentile, since engines use different histogram buckets.',
        's',
        [
          target(
            'histogram_quantile(%g, sum by (%s) (rate(%s_bucket{%s}[$__rate_interval])))'
            % [q, by(workloadLabels + ['le']), metric, selector],
            '%s p%g' % [workloadLegend, q * 100],
          )
          for q in cfg.latencyQuantiles
        ],
      ),

    'model-serving-signals.json':
      dashboard.new(cfg.dashboardTitle)
      + dashboard.withUid(cfg.dashboardUid)
      + dashboard.withDescription('Model server signals from the model-serving-signals contract. Works for every engine the exporter supports.')
      + dashboard.withTags(cfg.dashboardTags)
      + dashboard.withRefresh(cfg.dashboardRefresh)
      + dashboard.withTimezone(cfg.dashboardTimezone)
      + dashboard.time.withFrom(cfg.dashboardPeriod)
      + dashboard.graphTooltip.withSharedCrosshair()
      + dashboard.withVariables(
        [datasourceVariable]
        + [labelVariable(filterLabels[i], selectorFor(i)) for i in std.range(0, std.length(filterLabels) - 1)]
      )
      + dashboard.withPanels(
        g.util.grid.makeGrid([
          row.new('Aggregated view'),
          panel(
            'Request rate',
            'Completed requests per second, from the count of the gen_ai.server.request.duration histogram.',
            'reqps',
            [requestRate([], 'requests')],
          ),
          panel(
            'Running requests',
            'Requests executing forward passes (gen_ai.server.request.running). Not every engine provides this signal.',
            'short',
            [gaugeSum('gen_ai_server_request_running', [], 'running')],
          ),
          panel(
            'Queued requests',
            'Requests admitted by the server but not yet scheduled into a batch (gen_ai.server.request.queued).',
            'short',
            [gaugeSum('gen_ai_server_request_queued', [], 'queued')],
          ),
          panel(
            'Input tokens per second',
            'Input tokens (gen_ai.server.usage.input_tokens), and the part of them read from a cache or computed in prefill. Not every engine provides all three signals.',
            'short',
            [
              counterRate('gen_ai_server_usage_input_tokens_total', [], 'input'),
              counterRate('gen_ai_server_usage_cache_read_input_tokens_total', [], 'cached'),
              counterRate('gen_ai_server_usage_computed_input_tokens_total', [], 'computed'),
            ],
          ),
          panel(
            'Output tokens per second',
            'Output tokens (gen_ai.server.usage.output_tokens). Some engines count them only when a request ends. Not every engine provides this signal.',
            'short',
            [counterRate('gen_ai_server_usage_output_tokens_total', [], 'output')],
          ),
          row.new('Latency per workload'),
          latencyPanel(
            'Request duration',
            'Request duration until the last output token (gen_ai.server.request.duration).',
            'gen_ai_server_request_duration_seconds',
          ),
          latencyPanel(
            'Time to first token',
            'Time to generate the first token, including queue and prefill time (gen_ai.server.time_to_first_token).',
            'gen_ai_server_time_to_first_token_seconds',
          ),
          latencyPanel(
            'Time per output token',
            'Average time per output token after the first token (gen_ai.server.time_per_output_token).',
            'gen_ai_server_time_per_output_token_seconds',
          ),
          row.new('Per pod'),
          panel(
            'Request rate per pod',
            'Completed requests per second for each pod. Uneven lines mean uneven load balancing.',
            'reqps',
            [requestRate(workloadLabels + ['pod'], podLegend)],
          ),
          panel(
            'Running requests per pod',
            'Requests executing forward passes on each pod (gen_ai.server.request.running).',
            'short',
            [gaugeSum('gen_ai_server_request_running', workloadLabels + ['pod'], podLegend)],
          ),
          panel(
            'Queued requests per pod',
            'Requests waiting to be scheduled on each pod (gen_ai.server.request.queued). A growing queue on one pod means it is saturated.',
            'short',
            [gaugeSum('gen_ai_server_request_queued', workloadLabels + ['pod'], podLegend)],
          ),
          panel(
            'KV cache utilization per pod',
            "Fraction of the device KV cache in use on each pod (gen_ai.server.kv_cache.utilization), the max over the pod's series. Not every engine provides this signal.",
            'percentunit',
            [gaugeMax('gen_ai_server_kv_cache_utilization_ratio', workloadLabels + ['pod'], podLegend)],
          ) + timeSeries.standardOptions.withMax(1),
        ], panelWidth=8, panelHeight=8)
      ),
  },
}
