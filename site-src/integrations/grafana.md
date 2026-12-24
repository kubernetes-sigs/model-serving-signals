# Grafana dashboard

The project ships a Grafana dashboard built only on the [contract signals](../overview/contract/index.md). Because every
query uses the contract names (`gen_ai_server_*`), the same dashboard works for vLLM, SGLang, TensorRT-LLM,
TokenSpeed and any other engine the exporter supports, with no changes.

The dashboard is written in Jsonnet as a [monitoring mixin](https://monitoring.mixins.dev/) and lives in
[`grafana/`](https://github.com/kubernetes-sigs/model-serving-signals/tree/main/grafana).

![Model Serving Signals dashboard showing aggregated, per-workload latency and per-pod panels, including KV cache utilization, for vLLM, SGLang and TensorRT-LLM](../images/grafana-dashboard.webp){ width="1600" height="1480" loading=lazy }

The screenshot shows vLLM, SGLang and TensorRT-LLM running side by side on the Dynamo mocker, with the optional
cluster dropdown enabled.

## Prerequisites

- The metrics-exporter running next to each model server. See the
  [examples](https://github.com/kubernetes-sigs/model-serving-signals/tree/main/config/manifests).
- Prometheus scraping the exporter's `/metrics` endpoint (port `9464` by default), with `namespace` and `pod`
  labels attached to each target. Kubernetes pod or service discovery with the usual relabeling, or a Prometheus
  Operator `PodMonitor` or `ServiceMonitor`, adds them.
- Grafana with that Prometheus as a data source.

## Import the dashboard

Download
[`model-serving-signals.json`](https://github.com/kubernetes-sigs/model-serving-signals/blob/main/grafana/dashboards_out/model-serving-signals.json)
and import it in Grafana (**Dashboards → New → Import**), then pick your Prometheus data source.

## What it shows

| Row | Panels |
| --- | --- |
| Aggregated view | Request rate, running requests, queued requests, and input and output tokens per second, summed across everything selected |
| Latency per workload | Request duration, time to first token and time per output token, at p50 and p99, for each workload |
| Per pod | Request rate, running requests, queued requests and KV cache utilization for each pod |

The **Per pod** row is where uneven load across replicas shows up, for example one pod's queue growing while the
others stay empty.

## Filters

The dropdowns are the data source, then `namespace`, `job` and `pod`, plus `cluster` when enabled. Each one only
lists values that match the ones before it.

The filters use labels that Prometheus adds when it scrapes the exporter, so they exist for every engine. Native
engine labels, such as `model_name`, are passed through unchanged and differ between engines, so the dashboard does
not filter on them yet.

## How each signal is queried

| Signal | Type | Query |
| --- | --- | --- |
| `gen_ai.server.request.running`, `gen_ai.server.request.queued` | Gauge | Summed as is |
| `gen_ai.server.kv_cache.utilization` | Gauge (ratio) | Max per pod, since a ratio can't be summed |
| `gen_ai.server.usage.*` | Counter | `rate()` gives tokens per second |
| `gen_ai.server.request.duration` | Histogram | `rate()` of `_count` gives the request rate |
| `gen_ai.server.request.duration`, `gen_ai.server.time_to_first_token`, `gen_ai.server.time_per_output_token` | Histogram | `histogram_quantile()` over `rate()` of `_bucket`, per workload |

!!! note "Latency is shown per workload"
    Each latency panel has one line per workload (`namespace` and `job`, plus `cluster` when enabled) and
    percentile, rather than a single line. Engines choose their own histogram bucket boundaries, and adding together
    buckets with different boundaries gives a meaningless quantile. This assumes each namespace and scrape job runs
    a single engine.

## Customize it

To change the dashboard, consume it as a mixin with [jsonnet-bundler](https://github.com/jsonnet-bundler/jsonnet-bundler).
Add it to your `jsonnetfile.json`. Setting `name` keeps the vendored directory from being called `grafana`:

```json
{
  "source": {
    "git": {
      "remote": "https://github.com/kubernetes-sigs/model-serving-signals.git",
      "subdir": "grafana"
    }
  },
  "version": "main",
  "name": "model-serving-signals-mixin"
}
```

Then import it and override `_config`. The dashboards are in the `grafanaDashboards` field, keyed by file name:

```jsonnet
(import 'model-serving-signals-mixin/mixin.libsonnet') + {
  _config+:: {
    modelServingSelector: 'job="model-serving-signals"',
    showMultiCluster: true,
  },
}
```

| Field | Default | Description |
| --- | --- | --- |
| `modelServingSelector` | `''` | Extra matchers added to every query, e.g. `job="model-serving-signals"`. |
| `showMultiCluster` | `false` | Adds a cluster dropdown and matcher, for when several clusters share one Prometheus. |
| `clusterLabel` | `'cluster'` | The label that identifies the cluster. Used only when `showMultiCluster` is true. |
| `latencyQuantiles` | `[0.5, 0.99]` | Percentiles shown on each latency panel. |
| `dashboardUid` | `'model-serving-signals'` | Grafana dashboard UID. |
| `dashboardTitle` | `'Model Serving Signals'` | Dashboard title. |
| `dashboardTags` | `['model-serving-signals']` | Dashboard tags. |
| `dashboardRefresh` | `'30s'` | Auto-refresh interval. |
| `dashboardTimezone` | `'utc'` | Dashboard time zone. |
| `dashboardPeriod` | `'now-1h'` | Start of the default time range. |

To change the dashboard in this repository instead, see the
[README](https://github.com/kubernetes-sigs/model-serving-signals/tree/main/grafana#development).
