---
hide:
  - toc
---

# Model Server Contract

The table below lists every signal that is part of the model-server contract.
Each row in the table defines a common name, instrument type, unit, semantics, and stability level, using the [Kubernetes metric stability levels](https://kubernetes.io/docs/reference/using-api/deprecation-policy/#deprecating-a-metric):

- **Alpha**: the signal has no stability guarantees; it may change or be removed at any time.
- **Beta**: changes and removal go through the Kubernetes metrics deprecation policy.
- **Stable**: the signal will not change; removal goes through the Kubernetes metrics deprecation policy.

Each signal's description starts with its stability level, e.g. `[ALPHA] Number of requests executing forward passes.`, following the Kubernetes metrics convention.

| Contract Signal | Stability | Type | Unit | Semantics |
| --- | --- | --- | --- | --- |
| `gen_ai.server.request.duration` | Alpha | Histogram | `s` (seconds) | Request duration until the last byte or last output token. |
| `gen_ai.server.time_to_first_token` | Alpha | Histogram | `s` (seconds) | Time to generate the first token for a successful response, including queue and prefill time. |
| `gen_ai.server.time_per_output_token` | Alpha | Histogram | `s` (seconds) | Average time per output token after the first token, recorded per successful request. |
| `gen_ai.server.request.queued` | Alpha | Gauge | `{request}` | Number of requests admitted by the server but not yet scheduled into a batch. |
| `gen_ai.server.request.running` | Alpha | Gauge | `{request}` | Number of requests executing forward passes. |
| `gen_ai.server.kv_cache.utilization` | Alpha | Gauge | `1` (ratio) | Fraction of the device KV cache in use by requests, from 0 to 1. Engines may count in fixed-size blocks or tokens; a partly filled block counts as used. Cached entries that can be evicted count as free. When an engine reports several series (for example per KV pool or data-parallel rank), combine them with max, not sum. |
| `gen_ai.server.usage.input_tokens` | Alpha | Counter | `{token}` | Number of input (prompt) tokens, including cached tokens. A request's prompt is counted once, as soon as the engine can report it, which for some engines is when the request ends. |
| `gen_ai.server.usage.cache_read.input_tokens` | Alpha | Counter | `{token}` | Number of input tokens read from a cache instead of computed. A subset of `gen_ai.server.usage.input_tokens`. |
| `gen_ai.server.usage.computed.input_tokens` | Alpha | Counter | `{token}` | Number of input tokens the engine computed in prefill. A subset of `gen_ai.server.usage.input_tokens`. |
| `gen_ai.server.usage.output_tokens` | Alpha | Counter | `{token}` | Number of output tokens, including the first one, counted as soon as the engine can report them, which for some engines is when the request ends. |

For seeing the mapping between an engine native metrics names and the model-server contract, visit the [Engine mappings](engine-mappings.md) page.
