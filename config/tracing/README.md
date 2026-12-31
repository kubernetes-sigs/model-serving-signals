# Inference request traces

Send native traces from vLLM or SGLang to an OpenTelemetry Collector and view
the normalized phases in Jaeger. The Collector runs the
[model serving trace processor](../../processor/modelservingtraceprocessor/).

The sample configuration assumes `role: unified` for both engines and produces
the same phase names. The `gen_ai.inference.phase` attribute identifies each phase.
A one-token response omits `inference.decode`.

```text
inference_request
├── inference.scheduler_queue   gen_ai.inference.phase = queue
├── inference.prefill           gen_ai.inference.phase = prefill
└── inference.decode            gen_ai.inference.phase = decode
```

**Timing accuracy.** vLLM reports durations, so this example explicitly enables
`estimate_phase_timestamps`. Its children carry `model_serving_signals.phase.source=estimated`.
SGLang children carry `derived` and use the engine's stage timestamps.

For disaggregated serving, configure separate services with `role: prefill`
and `role: decode`. If both instances share a service name, omit `role`.
The processor passes through the resources and native spans unchanged.
Leaving `role: unified` on unlabeled instances can cause a single request
to be counted twice.

## Start Jaeger

Run [Jaeger](https://www.jaegertracing.io/docs/2.23/getting-started/) locally
with Docker. The UI listens on port `16686`. Mapping Jaeger's OTLP port to
`14317` on the host leaves `4317` available for the Collector.

```sh
docker run --rm -d --name mss-jaeger \
  -p 127.0.0.1:16686:16686 -p 127.0.0.1:14317:4317 \
  cr.jaegertracing.io/jaegertracing/jaeger:2.23.0
```

This demo uses plaintext OTLP and in-memory storage. Use synthetic requests
and keep the endpoints local. Stopping Jaeger removes the traces.

## Build and run the Collector

Install [OpenTelemetry Collector Builder (OCB)](https://opentelemetry.io/docs/collector/extend/ocb/)
as `ocb` on your `PATH` and use the Go version in the
[processor module](../../processor/modelservingtraceprocessor/go.mod) or newer.
We tested [builder.yaml](builder.yaml) with OCB v0.167.0.

Run these commands from `config/tracing` so OCB can resolve the local processor.

```sh
ocb --config=builder.yaml
./bin/mss-collector validate --config=collector.yaml
./bin/mss-collector --config=collector.yaml
```

[collector.yaml](collector.yaml) receives OTLP/gRPC at `127.0.0.1:4317`
(`MSS_LISTEN`) and forwards the processed traces to `127.0.0.1:14317`
(`JAEGER_OTLP_ENDPOINT`). Point the model server at the Collector. Sending
traces directly to Jaeger bypasses normalization.

### Run the Collector in Docker (optional)

To run the Collector in a container, keep Jaeger running and stop any host
Collector using port `4317`. Run these commands from `config/tracing`.
The Linux build replaces `bin/mss-collector`.

```sh
GOOS=linux GOARCH="$(docker version --format '{{.Server.Arch}}')" ocb --config=builder.yaml
docker network create mss-tracing
docker network connect mss-tracing mss-jaeger
docker run --rm --network mss-tracing -p 127.0.0.1:4317:4317 \
  -e MSS_LISTEN=0.0.0.0:4317 -e JAEGER_OTLP_ENDPOINT=mss-jaeger:4317 \
  -v "$PWD/bin/mss-collector:/collector:ro" -v "$PWD/collector.yaml:/collector.yaml:ro" \
  alpine:3.22 /collector --config=/collector.yaml
```

## Start a server

In another terminal, start one server with the OpenTelemetry SDK and OTLP exporter installed.
These commands assume all callers use the alias `trace-demo`, as configured in
`collector.yaml`. Set `MODEL` to a local model directory or a model ID.

```sh
export MODEL=Qwen/Qwen2.5-0.5B-Instruct
```

### vLLM 0.34.0

```sh
OTEL_SERVICE_NAME=vllm OTEL_BSP_SCHEDULE_DELAY=200 \
  vllm serve "$MODEL" --served-model-name trace-demo --port 8000 \
    --otlp-traces-endpoint http://127.0.0.1:4317
```

The processor preserves the measured queue, prefill and decode durations. It
[estimates their position within the request](../../processor/modelservingtraceprocessor/#vllm).
For strict draft semantics, set `estimate_phase_timestamps: false` to keep the
durations on the request without generating children. A vLLM-only pipeline
can omit `groupbytrace`.

### SGLang 0.5.23

```sh
SGLANG_TRACE_LEVEL=3 SGLANG_OTLP_EXPORTER_SCHEDULE_DELAY_MILLIS=200 \
  python3 -m sglang.launch_server --model-path "$MODEL" --served-model-name trace-demo \
    --port 8000 --enable-trace --otlp-service-name sglang \
    --otlp-traces-endpoint 127.0.0.1:4317 --enable-metrics
```

Expect an `inference_request` span with queue and prefill children. Multi-token
responses also have a decode child. The original scheduler spans remain intact.

Route all spans of one trace to the same Collector. `groupbytrace` waits
`MSS_TRACE_WAIT` (default `45s`) after the first batch. Allow for the request,
cold starts and both SDK export delays. A short wait can split the trace. A
longer wait increases memory use and export latency. Size `num_traces` accordingly.

## Send a request

From another terminal, send a completion to the active server.

```sh
curl http://127.0.0.1:8000/v1/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"trace-demo","prompt":"Count to ten","max_tokens":8}'
```

## Inspect the trace in Jaeger

1. Wait for the Collector to group the spans (45 seconds by default).
2. Open [Jaeger Search](http://127.0.0.1:16686/). Select `vllm` or `sglang` under
   **Service**, choose `inference_request` under **Span Name**, and click **Find Traces**.
3. Open a trace. Select `inference.prefill` and expand **Attributes** to check
   `gen_ai.inference.phase` and `model_serving_signals.phase.source`.

The screenshots show how the example Collector processes synthetic OTLP traces
for requests with eight output tokens.

**vLLM** reports phase durations. The example Collector preserves those durations
and marks their positions on the timeline as `estimated`.

![Jaeger showing the vLLM request and three phases with estimated prefill timing](images/jaeger-vllm.png)

**SGLang** provides stage timestamps, so the phase source is `derived`.
Expand the native `Scheduler` span to compare its stages with the three phases.

![Jaeger showing the SGLang scheduler and three phases with derived prefill timing](images/jaeger-sglang.png)

## Clean up

Stop the model server and Collector with Ctrl+C, then run `docker stop mss-jaeger`.
If you ran the Collector in Docker, remove its network with `docker network rm mss-tracing`.
