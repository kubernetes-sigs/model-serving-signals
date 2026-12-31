# Grafana dashboard

A Grafana dashboard for the [model server contract](https://model-serving-signals.sigs.k8s.io/overview/contract/),
written in Jsonnet with [grafonnet](https://github.com/grafana/grafonnet) as a
[monitoring mixin](https://monitoring.mixins.dev/). Every query uses only contract signal names
(`gen_ai_server_*`), so the same dashboard works for every engine the exporter supports.

To use the dashboard, import [`dashboards_out/model-serving-signals.json`](dashboards_out/model-serving-signals.json)
in Grafana. See the [Grafana dashboard guide](https://model-serving-signals.sigs.k8s.io/integrations/grafana/) for
what it shows, how each signal is queried, and how to consume and configure it as a mixin.

## Adding a signal to the dashboard

Every contract signal needs a panel; `make test` fails until a new signal has one.

1. In [`mixin.libsonnet`](mixin.libsonnet), add a panel to the row that fits the signal: **Aggregated view**,
   **Latency per workload** or **Per pod**. Build its query with the helper for the signal's instrument type, so
   it is queried correctly for every engine:

   | Instrument type | Helper | Query it builds |
   | --- | --- | --- |
   | Gauge | `gaugeSum(metric, labels, legend)` | `sum(...)`, optionally `by` the given labels |
   | Gauge with unit `1` (a ratio) | `gaugeMax(metric, labels, legend)` | `max by (labels) (...)`, since a ratio can't be summed |
   | Counter | `counterRate(metric, labels, legend)` | `sum(rate(...))`, optionally `by` the given labels |
   | Histogram | `latencyPanel(title, description, metric)` | `histogram_quantile()` per workload, so engines with different buckets are not mixed |

   For a gauge that differs between replicas, such as a queue or cache usage, also add it to the **Per pod** row.
   Use the signal's Prometheus name (`gen_ai_server_*`) and the panel unit that matches its unit (`s` for seconds,
   `short` for counts, `percentunit` for ratios).
2. Render the dashboard, run the tests, and commit `dashboards_out/` with your change:

   ```shell
   make grafana-generate
   make test
   ```

3. Add the panel to the "What it shows" table in the
   [Grafana dashboard guide](../site-src/integrations/grafana.md). If the dashboard changes visibly, refresh its
   screenshot in `site-src/images/grafana-dashboard.webp`.

## Development

| Command | What it does |
| --- | --- |
| `make grafana-vendor` | Installs the Jsonnet dependencies into `grafana/vendor/` with `jb`. |
| `make grafana-generate` | Renders the dashboards into `grafana/dashboards_out/`. |
| `make verify-grafana` | Lints, regenerates and fails if `grafana/dashboards_out/` differs from what is committed. |
| `make grafana-fmt` | Formats `mixin.libsonnet`. |
| `make grafana-lint` | Checks formatting and runs `jsonnet-lint`. |

The tools (`jsonnet`, `jsonnetfmt`, `jsonnet-lint` and `jb`) are installed into `bin/` on first use.

The rendered dashboards are committed. `make test` runs `make verify-grafana`, which fails if the dashboard does not
render or the committed JSON is out of date, then [`dashboard_test.go`](dashboard_test.go), which fails if a contract
signal has no panel or a query uses anything other than a contract signal.
