# Model server contract

The contract defines a common name, instrument type, unit, meaning, and stability level for each model-serving metric.
The table below lists every signal currently defined in [`pkg/contract/signals.go`](https://github.com/kubernetes-sigs/model-serving-signals/blob/main/pkg/contract/signals.go),
with the native metric names used by the bundled engine profiles.

Each signal has a stability level, using the [Kubernetes metric stability levels](https://kubernetes.io/docs/reference/using-api/deprecation-policy/#deprecating-a-metric):

- **Alpha**: the signal has no stability guarantees; it may change or be removed at any time.
- **Beta**: changes and removal go through the Kubernetes metrics deprecation policy.
- **Stable**: the signal will not change; removal goes through the Kubernetes metrics deprecation policy.

Each signal's description starts with its stability level, e.g. `[ALPHA] Number of requests executing forward passes.`, following the Kubernetes metrics convention.

| Contract metric | Stability | Type | Unit | Semantics | [vLLM](https://github.com/kubernetes-sigs/model-serving-signals/blob/main/catalog/profiles/vllm.yaml) | [SGLang](https://github.com/kubernetes-sigs/model-serving-signals/blob/main/catalog/profiles/sglang.yaml) | [TensorRT-LLM](https://github.com/kubernetes-sigs/model-serving-signals/blob/main/catalog/profiles/trt-llm.yaml) | [TokenSpeed](https://github.com/kubernetes-sigs/model-serving-signals/blob/main/catalog/profiles/tokenspeed.yaml) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `gen_ai.server.request.duration` | Alpha | Histogram | `s` (seconds) | Request duration until the last byte or last output token. | `vllm:e2e_request_latency_seconds` | `sglang:e2e_request_latency_seconds` | `trtllm_e2e_request_latency_seconds` | `tokenspeed:e2e_request_latency_seconds` |
| `gen_ai.server.time_to_first_token` | Alpha | Histogram | `s` (seconds) | Time to generate the first token for a successful response, including queue and prefill time. | `vllm:time_to_first_token_seconds` | `sglang:time_to_first_token_seconds` | `trtllm_time_to_first_token_seconds` | `tokenspeed:time_to_first_token_seconds` |
| `gen_ai.server.time_per_output_token` | Alpha | Histogram | `s` (seconds) | Average time per output token after the first token, recorded per successful request. | `vllm:request_time_per_output_token_seconds` | `sglang:request_time_per_output_token_seconds` | `trtllm_time_per_output_token_seconds` | `tokenspeed:decode_time_per_output_token_seconds` |
| `gen_ai.server.request.queued` | Alpha | Gauge | `{request}` | Number of requests admitted by the server but not yet scheduled into a batch. | `vllm:num_requests_waiting` | `sglang:num_queue_reqs` | `trtllm_num_requests_waiting` | `tokenspeed:num_requests_waiting` |
| `gen_ai.server.request.running` | Alpha | Gauge | `{request}` | Number of requests executing forward passes. | `vllm:num_requests_running` | `sglang:num_running_reqs` | `trtllm_num_requests_running` | — |
| `gen_ai.server.request.phase.duration` | Alpha | Histogram | `s` (seconds) | Time a request spends in one phase on the server. Every series carries the `gen_ai.server.request.phase` attribute: `queue`, `prefill` or `decode`. Each request records one observation per phase, so compute quantiles per phase; a quantile across all phases does not describe any request. | — | — | — | — |
| `gen_ai.server.kv_cache.utilization` | Alpha | Gauge | `1` (ratio) | Fraction of the device KV cache in use by requests, from 0 to 1. Engines may count in fixed-size blocks or tokens; a partly filled block counts as used. Cached entries that can be evicted count as free. When an engine reports several series (for example per KV pool or data-parallel rank), combine them with max, not sum. | `vllm:kv_cache_usage_perc` | — | `trtllm_kv_cache_utilization` | — |

## Attributes

Some signals have attributes. The contract fixes their allowed values, and the engine profile sets a value for each
line that maps the signal. Native labels are still passed through. If a native label has the same name as an
attribute, the exporter drops that mapping and logs an error instead of picking one.

| Attribute | Prometheus label | Signals | Values |
| --- | --- | --- | --- |
| `gen_ai.server.request.phase` | `gen_ai_server_request_phase` | `gen_ai.server.request.phase.duration` | `queue`, `prefill`, `decode` |

Phases must not overlap, so summing them never counts the same time twice. That's why there's no `inference`
value: it would be prefill and decode together.

TensorRT-LLM emits `trtllm_kv_cache_utilization` only when `enable_iter_perf_stats: true` is set in the `trtllm-serve --config` file (default false). Without it the exporter has no native metric to translate and the signal is missing.
