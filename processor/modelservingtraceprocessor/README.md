# Model serving trace processor

`modelservingtrace` is an experimental, traces-only OpenTelemetry Collector
processor for the [inference request trace proposal](https://github.com/kubernetes-sigs/model-serving-signals/pull/120).
It consumes native OTLP data from unmodified vLLM and SGLang servers.
See the [Collector Builder example](../../examples/tracing/) to run it.

## Configuration

```yaml
processors:
  modelservingtrace:
    services:
      chat-backend:
        engine: sglang
        role: unified
        model: chat-default
      completion-backend:
        engine: vllm
        role: unified
        model: completion-default
        estimate_phase_timestamps: true
```

Each key under `services` matches one exact resource `service.name`. Other services
pass through. Each entry accepts the following options.

| Option | Meaning |
| --- | --- |
| `engine` | Required. Selects the `vllm` or `sglang` mapping and supplies a missing `gen_ai.inference.engine.name` on unified resources. |
| `role` | Optional. Selects a fixed deployment role (`unified`, `prefill`, or `decode`) for this service. |
| `model` | Optional. Supplies a missing `gen_ai.request.model` only when every caller uses the same alias. |
| `estimate_phase_timestamps` | Optional, vLLM only. Use measured durations to generate phase spans with estimated timestamps. Defaults to `false` for strict adherence to the draft. |

Only `unified` instances produce a normalized request. The processor uses `role`
for selection and never writes it to the resource. If a deployment already sets
`gen_ai.inference.engine.role` per instance, omit the fixed role to use that value.
This attribute is outside the Phase 1 contract.

For dedicated `prefill` or `decode` instances, unknown roles, or conflicting metadata,
the processor passes through both the resource and the native spans unchanged.

## Native inputs and output

The processor renames the request to `inference_request` in place. It preserves
the trace and span IDs, parent, kind, timestamps, links, events and native attributes.
The following mappings fill missing fields on the request.

| Native field | Request attribute |
| --- | --- |
| `gen_ai.request.id`, falling back to SGLang's `rid` | `gen_ai.inference.request.id` |
| `gen_ai.usage.prompt_tokens` | `gen_ai.usage.input_tokens` |
| `gen_ai.usage.completion_tokens` | `gen_ai.usage.output_tokens` |
| SGLang's `gen_ai.usage.cached_tokens` | `gen_ai.usage.cache_read.input_tokens` |

The processor needs the caller's model alias and a positive final output count.
It leaves requests missing either value unchanged. Cached tokens are included in
the input total. Streaming requests use the final totals.

### Common phase spans

Both engine mappings use the same direct `INTERNAL` children. Filter on
`gen_ai.inference.phase` to compare phases without counting native stages twice.
Each child copies the request ID when available. Token counts stay on the request.

| Child of `inference_request` | `gen_ai.inference.phase` | When emitted |
| --- | --- | --- |
| `inference.scheduler_queue` | `queue` | Complete timeline |
| `inference.prefill` | `prefill` | Complete timeline |
| `inference.decode` | `decode` | Complete timeline with at least two output tokens |

The experimental attribute `model_serving_signals.phase.source` distinguishes
`derived` (SGLang stage timestamps) from `estimated` (vLLM duration placement).
Use `derived` when analyzing the ordering of events across services.

### vLLM

The [vLLM 0.34.0 `llm_request` span](https://github.com/vllm-project/vllm/blob/v0.34.0/vllm/v1/engine/output_processor.py#L960-L1004)
reports `gen_ai.latency.time_in_queue`, `gen_ai.latency.time_in_model_prefill` and
`gen_ai.latency.time_in_model_decode` in seconds. These durations remain on the
request. The span has no timestamps for the individual boundaries. In strict
mode the processor preserves the normalized request alone.

The example opts into `estimate_phase_timestamps: true` for a common waterfall.
This is an extension to the draft's timing rules. The processor rounds each
duration to the nearest nanosecond and keeps the three intervals contiguous.
Only the position of the intervals on the timeline is estimated.

1. The earliest possible queue entry is the request start.
2. The last token must fit inside the request and precede or coincide with the
   frontend's final observation (`gen_ai.latency.e2e`, if present). Subtract decode
   time to bound the first token. Frontend time to first token, if present, is a
   further upper bound.
3. Subtract prefill and queue time to obtain the latest possible queue entry.
   Place queue entry midway between the earliest and latest possible times.

If a required duration is missing, invalid, or cannot fit, the processor leaves
only the normalized request. A single-token request accepts an absent or zero
decode duration. Never use estimated timestamps to infer gateway delay, KV
transfer time or causal ordering with other spans.

### SGLang

Use level 3 tracing and put `groupbytrace` before `modelservingtrace` when the
tokenizer and scheduler export separate batches. The processor holds no state
between batches. It follows parent IDs within the same service and trace from the
`Req …` span through a scheduler thread to the
[SGLang 0.5.23 stages](https://github.com/sgl-project/sglang/blob/v0.5.23/python/sglang/srt/observability/req_time_stats.py#L802-L944).

| Phase | Boundaries |
| --- | --- |
| `queue` | Start to end of `prefill_waiting` |
| `prefill` | Start to end of `prefill_forward` |
| `decode` | End of `prefill_forward` to end of the last `decode_loop` |

Prefill produces the first token. A single-token response skips decode. With N ≥ 2
tokens, the last loop has `decode_ct = N - 2`. Starting decode at the first token
includes any delay before the next scheduling decision.

The processor keeps the native tree. It adds `INTERNAL` children only for a complete,
unambiguous timeline within the request.

The supported scope is successful, single-sequence autoregressive generation.
Preemption, speculative decoding, multiple outputs and failures can change timing
semantics. The native spans do not always identify those cases.
