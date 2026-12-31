# Engine profile catalog

Each YAML file in this directory is an engine profile for a model server.
A profile maps the engine's native Prometheus metrics onto the unified [model-serving signal contract](../../site-src/overview/contract/index.md).
The metrics-exporter loads a single profile and re-emits each mapped native metric under its contract signal name, so
consumers see the same metric names and semantics regardless of the engine behind them.

## Available profiles

| Engine       | Profile                              |
|--------------|--------------------------------------|
| vLLM         | [`vllm.yaml`](vllm.yaml)             |
| SGLang       | [`sglang.yaml`](sglang.yaml)         |
| TRT-LLM      | [`trt-llm.yaml`](trt-llm.yaml)       |
| TokenSpeed   | [`tokenspeed.yaml`](tokenspeed.yaml) |

## Profile format

```yaml
name: vllm
signals:
  # <contract signal name>: <native metric name or selector>
  gen_ai.server.request.duration: vllm:e2e_request_latency_seconds
  gen_ai.server.request.running: vllm:num_requests_running
```

- `name` identifies the engine.
- `signals` maps contract signal names to PromQL instant-vector selectors, e.g. `engine:requests{state="running"}`.
  Selectors filter samples from the current scrape. Bare metric names select all samples in that family.
  Histogram selectors preserve the native buckets, count, and sum.
  Time modifiers (`@` and any `offset` other than 0) and the `smoothed` and `anchored` modifiers are rejected at
  startup, because a single scrape has no samples around the evaluation time.
  A profile that used `smoothed` or `anchored` on a plain selector must drop the modifier, which gives the same value.
- A gauge signal can also map to a sum of selectors, e.g. `engine:queued{priority=""} + engine:grammar_queued`.
  Series from the same scrape are added when they carry the same labels, with empty labels treated as absent.
  Every term must be a gauge and select the same label sets; otherwise the exporter logs the mapping and skips the
  signal for that scrape, since PromQL would drop the unpaired series and export a partial total.
  A native series selected by more than one term is refused for the same reason.
  Counter and histogram signals take a single selector, so a sum for them is rejected at startup.
  `on()`, `ignoring()` (even with no labels), group modifiers, parentheses and other operators are rejected at startup.
- Every key must be a signal defined in the contract; unknown fields are rejected.
- The native instrument type must match the contract signal. The exporter logs and skips mismatches.
- A contract signal that is left out of `signals` is one the engine does not provide; metrics-exporter skips it.

## Using a profile

Pass the profile to the metrics-exporter with `--profile` cmd-line arg.
The image ships this directory at `/config/profiles`:

```shell
--profile=/config/profiles/vllm.yaml
```

## Adding a profile

See [Adding a new engine](../../site-src/extending/adding-an-engine.md).
