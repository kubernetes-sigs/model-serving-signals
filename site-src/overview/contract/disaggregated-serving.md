# Prefill/Decode Disaggregation

With prefill/decode disaggregation, two instances serve one request. The prefill instance computes the prompt
and hands over its KV cache, and the decode instance generates the output. Both see the request, so both report
the contract signals for it. This page defines what each instance counts and how to read the signals per role.

The contract has no role label. Tell the instances apart by the labels of the scrape target, for example with
one scrape job per role.

## Token counters

Added up over all instances, a request counts its prompt once and its output once:

- The prefill instance counts the input tokens, both cached and computed.
- The decode instance counts the output tokens, including the first one. The prompt it receives from the prefill
  instance is neither an input token nor a cache hit there.
- An instance that serves a request alone counts both.

If an engine counts differently, its notes on the [Engine mappings](engine-mappings.md) page say so.

## Latency and load

Read these signals per role. A sum or a percentile over both roles mixes two different things. The request rate
from `gen_ai.server.request.duration`, for example, is twice the rate that clients send.

| Contract Signal | Prefill instance | Decode instance |
| --- | --- | --- |
| `gen_ai.server.request.duration` | Queue and prefill, with some engines also the KV cache transfer | From arrival at this instance to the last token, including the wait for the KV cache |
| `gen_ai.server.time_to_first_token` | Queue and prefill. Some engines leave it out | From arrival at this instance to its first token, including the wait for the KV cache |
| `gen_ai.server.time_per_output_token` | None, because a prefill instance generates one token | As without disaggregation |
| `gen_ai.server.request.queued` | Requests that wait for prefill | Requests that wait for their KV cache or for a place in a batch |
| `gen_ai.server.request.running` | Requests in prefill | Requests in decode |
| `gen_ai.server.kv_cache.utilization` | Includes finished prompts until the decode instance has fetched them | As without disaggregation |

If the decode instance gets the request only after the prefill, the time to first token that a client sees is the
prefill instance's request duration plus the decode instance's time to first token. Neither instance reports the
total.
