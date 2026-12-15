# Engine profile catalog

Each file in [`profiles/`](profiles/) is an engine profile for a model server.
A profile maps the engine's native Prometheus metrics onto the unified [model-serving signal contract](../site-src/reference/contract.md).
The metrics-exporter loads a single profile and re-emits each mapped native metric under its contract signal name, so
consumers see the same metric names and semantics regardless of the engine behind them.

## Available profiles

| Engine       | Profile                                          |
|--------------|--------------------------------------------------|
| vLLM         | [`profiles/vllm.yaml`](profiles/vllm.yaml)       |
| SGLang       | [`profiles/sglang.yaml`](profiles/sglang.yaml)   |
| TensorRT-LLM | [`profiles/trt-llm.yaml`](profiles/trt-llm.yaml) |
| TokenSpeed | [`profiles/tokenspeed.yaml`](profiles/tokenspeed.yaml) |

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
- Every key must be a signal defined in the contract; unknown fields are rejected.
  Signals with [contract attributes](../site-src/reference/contract.md#attributes) are mapped once per value, with
  the value after the name, e.g. `'gen_ai.server.request.phase.duration{"gen_ai.server.request.phase"="prefill"}'`.
- The native instrument type must match the contract signal. The exporter logs and skips mismatches.
- A contract signal that is left out of `signals` is one the engine does not provide; metrics-exporter skips it.

## Using a profile

Pass the profile to the metrics-exporter with `--profile` cmd-line arg.
The image ships this directory at `/catalog`:

```sh
--profile=/catalog/profiles/vllm.yaml
```

## Adding a profile

See [Adding a new engine](../site-src/extending/adding-an-engine.md).
