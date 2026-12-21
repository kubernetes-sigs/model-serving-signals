# Inference Request Trace Contract

**Experimental draft** · [Discussion in #106](https://github.com/kubernetes-sigs/model-serving-signals/issues/106)

## Scope

This contract defines the spans, timing boundaries, and attributes for one inference request.
It covers successful autoregressive text generation with a single output sequence and at least one output token.
Prefill and decode can run on the same instance or on separate instances (P/D disaggregation).
Streaming and non-streaming responses use the same engine-side token boundaries.

Preemption and speculative decoding are out of scope.

## Spans

Record one `inference_request` span per sampled logical request. Each phase appears at most once as a direct child
of that span, with the same trace ID. In a P/D deployment, apply these requirements once across both instances.

| Span | Kind | Requirement | Starts when | Ends when |
| --- | --- | --- | --- | --- |
| `inference_request` | `SERVER` or `INTERNAL` | Required | The model server accepts the request | The server finishes producing the final output |
| `inference.scheduler_queue` | `INTERNAL` | Required | The request enters the engine scheduler's queue | The scheduler first selects the request for prefill |
| `inference.prefill` | `INTERNAL` | Required | The scheduler first selects the request for prefill | The engine produces the first output token |
| `inference.decode` | `INTERNAL` | Required for two or more output tokens | The engine produces the first output token | The engine produces the last output token |

Use `SERVER` when the request span represents the incoming remote call. If an HTTP or RPC server span already
represents that call, use `INTERNAL` and make the request span its child.
Continue the caller's trace when the request carries valid [W3C Trace Context](https://www.w3.org/TR/trace-context/).

Queue time covers only the initial wait in the engine scheduler. It excludes gateway and router queues.
Prefill and decode include scheduling delays within each phase. For example, the time between the first output token
and the next decode step counts toward decode.

## Attributes

Existing attributes follow the [OpenTelemetry service conventions](https://opentelemetry.io/docs/specs/semconv/resource/service/)
and the [GenAI attribute registry](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/model/gen-ai/registry.yaml).
This draft proposes the `gen_ai.inference.*` attributes. Record conditionally required attributes whenever the stated
condition holds. Omit unknown values. Never substitute zero or an empty string for missing data.

### Resource

| Attribute | Type | Requirement | Semantics |
| --- | --- | --- | --- |
| `service.name` | string | Required | Logical name of the model service, shared by its replicas. |
| `service.instance.id` | string | Recommended | Identifier of the service instance handling the request. |
| `gen_ai.inference.engine.name` | string | Recommended | Inference engine name, such as `vllm` or `sglang`. |
| `gen_ai.inference.engine.role` | string | Recommended for a fixed role | The role of the engine instance in the deployment, as defined below. |

| `gen_ai.inference.engine.role` | Semantics |
| --- | --- |
| `prefill` | The instance is dedicated to prefill. |
| `decode` | The instance is dedicated to decode. |
| `unified` | The instance handles both prefill and decode for the same request. |

In a P/D deployment, use the role to distinguish spans from the two instances in the same trace.
Omit the attribute if the role is unknown or varies by request. The role alone cannot establish phase boundaries.

### Request span (`inference_request`)

| Attribute | Type | Requirement | Semantics |
| --- | --- | --- | --- |
| `gen_ai.request.model` | string | Required | Model name supplied by the caller, preserving any alias. |
| `gen_ai.inference.request.id` | string | Required if available | Request ID an operator can look up in model server logs. |
| `gen_ai.operation.name` | string | Required if known | Inference operation, such as `chat` or `text_completion`. |
| `gen_ai.usage.input_tokens` | int | Required if known | Total input tokens, including prefix cache hits. |
| `gen_ai.usage.output_tokens` | int | Required if known | Total output tokens, including the first token produced during prefill. |
| `gen_ai.response.model` | string | Recommended | Name of the model that generated the response. |
| `gen_ai.response.id` | string | Optional | Identifier assigned to the generated response. |
| `gen_ai.usage.cache_read.input_tokens` | int | Optional | Input tokens read from cache, already included in the input total. |

Record token usage once on the request span. For streaming responses, record the final totals.
Summing cumulative values across chunks would count tokens more than once.

### Phase spans

| Attribute | Type | Requirement | Semantics |
| --- | --- | --- | --- |
| `gen_ai.inference.phase` | string | Required | Phase of the request, using the values from the [phase duration metric proposal](https://github.com/kubernetes-sigs/model-serving-signals/pull/111). |
| `gen_ai.inference.request.id` | string | Optional | Copy of `gen_ai.inference.request.id` from the request span for backends that filter individual spans. |

| Span | `gen_ai.inference.phase` |
| --- | --- |
| `inference.scheduler_queue` | `queue` |
| `inference.prefill` | `prefill` |
| `inference.decode` | `decode` |

Omit `gen_ai.inference.phase` on the request span. Compute each phase's duration from its start and end timestamps.

## Example

The request enters the queue at 5 ms. The scheduler selects it for prefill at 15 ms, and the engine produces the first token at 45 ms.
Times are relative to the start of the request. The example shows a subset of attributes.

```text
Resource
  service.name = "chat-service"
  gen_ai.inference.engine.role = "unified"

inference_request [0–110 ms]
│ gen_ai.request.model = "chat-default"
│ gen_ai.inference.request.id = "req-001"
│ gen_ai.usage.input_tokens = 128
│ gen_ai.usage.output_tokens = 3
├── inference.scheduler_queue [5–15 ms]   gen_ai.inference.phase = "queue"
├── inference.prefill         [15–45 ms]  gen_ai.inference.phase = "prefill"
└── inference.decode          [45–100 ms] gen_ai.inference.phase = "decode"
```

The phases account for 95 ms of the 110 ms request. The remaining 15 ms consist of 5 ms before enqueueing and
10 ms after the last token. If the first token were the only output token, prefill would end at 45 ms and the
trace would omit the decode span.

## Considerations and limitations

- **Single-token responses.** Omit `inference.decode` when prefill produces the only output token.
  An engine may still record a zero in its decode duration histogram. Even with full sampling, the histogram
  can therefore have more observations than there are decode spans.
- **First token.** Use the time the engine produces the token. The frontend observes token delivery and the client
  observes the first response chunk separately. Frontend time to first token cannot establish queue entry time.
- **Derived spans.** Derive a phase span only when the parent request and both boundaries are known. If only a
  duration is available, preserve it without creating a span. Distinguish `native` and `derived` spans.
  The attribute name for this distinction remains open.
- **Preemption.** This contract does not require preemption detection or counts. If a request is preempted,
  prefill or decode time may include further queueing and recomputation.
- **P/D disaggregation.** Keep time spent waiting for KV cache transfer separate from prefill computation.
