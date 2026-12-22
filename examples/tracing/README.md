# Inference request traces

This experimental OpenTelemetry Collector processor implements the unified-instance
path of the [trace proposal](https://github.com/kubernetes-sigs/model-serving-signals/pull/120)
for [#106](https://github.com/kubernetes-sigs/model-serving-signals/issues/106).
It targets successful, single-sequence autoregressive requests. It has its own Go
module so that the metrics exporter does not depend on Collector components.

The processor renames the engine request span to `inference_request`, preserving
its IDs, parent, kind, timestamps and native attributes. With complete timing data,
it adds direct `INTERNAL` children.

| Span | `gen_ai.inference.phase` | Interval |
| --- | --- | --- |
| `inference.scheduler_queue` | `queue` | Queue entry to first scheduling |
| `inference.prefill` | `prefill` | First scheduling to first output token |
| `inference.decode` | `decode` | First to last output token, only for two or more tokens |

The example marks these children with `model_serving_signals.phase.source=derived`.
This key is local to the example. Filter by `gen_ai.inference.phase` when aggregating
phase spans. Native SGLang spans remain in the trace.

## Build and run

From this directory, use the Go version in [go.mod](go.mod) or newer.

```sh
go test -race ./...
go run go.opentelemetry.io/collector/cmd/builder@v0.167.0 --config builder.yaml
./bin/mss-collector validate --config collector.yaml
./bin/mss-collector --config collector.yaml
```

[collector.yaml](collector.yaml) listens for OTLP/gRPC on `127.0.0.1:4317` and writes
OTLP JSON lines to `/tmp/mss-traces.jsonl`. Override these with `MSS_LISTEN` and
`MSS_OUTPUT`. Use synthetic traffic and a private endpoint. The file contains all
native spans and attributes and is truncated when the Collector starts.

For a Kubernetes sidecar, package `bin/mss-collector` for the node architecture,
mount your Collector configuration in the same Pod as the engine and keep the
loopback receiver. The build includes an OTLP/gRPC exporter. To forward traces
to a backend, replace the `exporters` section with the following and set
`service.pipelines.traces.exporters` to `[otlp_grpc/upstream]`. Configure TLS
and authentication for your endpoint.

```yaml
exporters:
  otlp_grpc/upstream:
    endpoint: ${env:OTLP_UPSTREAM}
```

## Configure the engines

Run one server at a time on port 8000 with the OpenTelemetry SDK and OTLP exporter
installed. The examples use one fixed request alias, `trace-demo`. Set `MODEL` to
a local model directory or an accessible model ID.

```sh
export MODEL=Qwen/Qwen2.5-0.5B-Instruct
```

### vLLM 0.34.0

```sh
OTEL_SERVICE_NAME=vllm OTEL_BSP_SCHEDULE_DELAY=200 \
  vllm serve "$MODEL" --served-model-name trace-demo --port 8000 \
    --otlp-traces-endpoint http://127.0.0.1:4317
```

The [native request span](https://github.com/vllm-project/vllm/blob/v0.34.0/vllm/v1/engine/output_processor.py#L960-L1004)
has queue, prefill and decode durations in seconds. These do not locate the request's
queue entry on a wall clock. Stock vLLM yields a normalized request with the original
durations and no phase spans. Frontend time to first token includes other work.

To test phase generation, apply the optional [example patch](vllm-0.34.0.patch)
to a disposable vLLM 0.34.0 source checkout, then run the server from that checkout.

```sh
git -C "$VLLM_SRC" apply --check "$PWD/vllm-0.34.0.patch"
git -C "$VLLM_SRC" apply "$PWD/vllm-0.34.0.patch"
```

The patch exposes `model_serving_signals.queue_start_unix_nano` from the recorded
queue timestamp. Its monotonic-to-Unix conversion assumes a stable wall clock and
the same Linux clock namespace for the engine and frontend. It skips the timestamp
on known preemption. The processor adds the three native durations to this timestamp
in order. The patch is experimental and is not required to run the Collector.

### SGLang 0.5.23

```sh
SGLANG_TRACE_LEVEL=3 SGLANG_OTLP_EXPORTER_SCHEDULE_DELAY_MILLIS=200 \
  python3 -m sglang.launch_server --model-path "$MODEL" --served-model-name trace-demo \
    --port 8000 --enable-trace --otlp-service-name sglang \
    --otlp-traces-endpoint 127.0.0.1:4317 --enable-metrics
```

The processor follows parent IDs through the scheduler thread within one trace.
It uses [SGLang's stage timestamps](https://github.com/sgl-project/sglang/blob/v0.5.23/python/sglang/srt/observability/req_time_stats.py#L802-L944)
from `prefill_waiting`, `prefill_forward` and the final level-3 `decode_loop`.
Decode includes any scheduling gap after the first token. For N output tokens the
last decode iteration has `decode_ct = N - 2`.

Keep `groupbytrace` before this processor. Different processes can export parts
of one request in separate batches. Route the same trace to one Collector and size
the wait interval for the request and both SDK export delays. `MSS_TRACE_WAIT`
defaults to 45 seconds from the first batch to accommodate short requests and
cold starts. This also delays export and keeps traces in memory. Set the interval
and `num_traces` for your traffic. A vLLM-only pipeline can omit `groupbytrace`.
Spans arriving after the interval may produce an incomplete trace. The processor
will skip phase generation if the timing is incomplete or ambiguous.

## Verify

In a second terminal, run the matching command against an idle server. The script
uses only the Python standard library and needs access to the Collector's output file.

```sh
python3 verify.py vllm --durations-only --check-metrics  # stock
python3 verify.py vllm --check-metrics                   # example patch
python3 verify.py sglang --check-metrics
```

Each run sends streaming and non-streaming completions for one, two and eight tokens
with distinct W3C trace parents. It checks usage against the API, span identity,
phase attributes and boundaries. Use `--url` and `--file` to override the defaults.
Set `--timeout` above the aggregation interval (default timeout 90 seconds).
Omit `--check-metrics` if other clients are using the server. It compares native
histogram counts and sums for vLLM's three phases and SGLang's queue. A vLLM
single-token request contributes a zero-duration decode observation and no decode span.

## Mapping and limits

- `services` matches the exact resource `service.name`. Set `engine` to `vllm` or
  `sglang`. A fixed `role` can supply missing deployment metadata. If roles vary
  across replicas, omit it and set `gen_ai.inference.engine.role` at the source.
  A missing, conflicting, `prefill` or `decode` role leaves the native span tree
  intact. This example does not join disaggregated requests or infer KV transfer time.
- Set `model` only when every caller uses that alias. A native `gen_ai.request.model`
  takes precedence. Without either value or a positive final output count, the
  request passes through. The processor never guesses an alias from a response model.
- The processor maps `gen_ai.request.id` (or SGLang's `rid`) to
  `gen_ai.inference.request.id` and prompt/completion token counts to input/output
  counts. SGLang's cached tokens are part of the input total. Native operation
  and response attributes are preserved. Unknown fields are omitted.
- Preemption, speculative decoding, errors and multiple outputs are outside the
  example's scope. The native traces do not always identify these cases. Use a
  deployment with supported settings for verification.
