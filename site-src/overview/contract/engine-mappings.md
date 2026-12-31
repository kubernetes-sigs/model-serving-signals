# Engine Mappings

Each bundled engine profile maps the engine's native metrics onto the [Model Server Contract](index.md). Kubernetes integrations such as routing,
autoscaling and dashboards work only with the contract metrics and do not depend on these mappings.

=== "vLLM"

    Profile: [`vllm.yaml`](https://github.com/kubernetes-sigs/model-serving-signals/blob/main/config/profiles/vllm.yaml)

    | Contract Signal | PromQL |
    | --- | --- |
    | `gen_ai.server.request.duration` | `vllm:e2e_request_latency_seconds` |
    | `gen_ai.server.time_to_first_token` | `vllm:time_to_first_token_seconds` |
    | `gen_ai.server.time_per_output_token` | `vllm:request_time_per_output_token_seconds` |
    | `gen_ai.server.request.queued` | `vllm:num_requests_waiting` |
    | `gen_ai.server.request.running` | `vllm:num_requests_running` |
    | `gen_ai.server.kv_cache.utilization` | `vllm:kv_cache_usage_perc` |
    | `gen_ai.server.usage.input_tokens` | `vllm:prompt_tokens_total` |
    | `gen_ai.server.usage.cache_read.input_tokens` | `vllm:prompt_tokens_cached_total` |
    | `gen_ai.server.usage.computed.input_tokens` | `vllm:prompt_tokens_by_source_total{source="local_compute"}` |
    | `gen_ai.server.usage.output_tokens` | `vllm:generation_tokens_total` |

=== "SGLang"

    Profile: [`sglang.yaml`](https://github.com/kubernetes-sigs/model-serving-signals/blob/main/config/profiles/sglang.yaml)

    | Contract Signal | PromQL |
    | --- | --- |
    | `gen_ai.server.request.duration` | `sglang:e2e_request_latency_seconds` |
    | `gen_ai.server.time_to_first_token` | `sglang:time_to_first_token_seconds` |
    | `gen_ai.server.time_per_output_token` | `sglang:request_time_per_output_token_seconds` |
    | `gen_ai.server.request.queued` | `sglang:num_queue_reqs{priority=""}` |
    | `gen_ai.server.request.running` | `sglang:num_running_reqs{priority=""}` |
    | `gen_ai.server.kv_cache.utilization` | — |
    | `gen_ai.server.usage.input_tokens` | — |
    | `gen_ai.server.usage.cache_read.input_tokens` | — |
    | `gen_ai.server.usage.computed.input_tokens` | `sglang:prefill_effective_tokens_total{mode="input"}` |
    | `gen_ai.server.usage.output_tokens` | — |

    SGLang's request gauges select `priority=""`, the total that SGLang reports alongside a per-priority breakdown when [`--enable-priority-scheduling`](https://docs.sglang.io/docs/advanced_features/server_arguments#memory-and-scheduling) is set.
    A `priority` key in SGLang's `--extra-metric-labels` replaces that empty value on the total, so the bundled profile exports neither gauge.
    Remove or rename that key.
    A custom profile that selects its value, for example `sglang:num_queue_reqs{priority="gold"}`, works only if the value never matches a real priority, because SGLang writes each breakdown under the same label and a matching one overwrites the total.

=== "TRT-LLM"

    Profile: [`trt-llm.yaml`](https://github.com/kubernetes-sigs/model-serving-signals/blob/main/config/profiles/trt-llm.yaml)

    | Contract Signal | PromQL |
    | --- | --- |
    | `gen_ai.server.request.duration` | `trtllm_e2e_request_latency_seconds` |
    | `gen_ai.server.time_to_first_token` | `trtllm_time_to_first_token_seconds` |
    | `gen_ai.server.time_per_output_token` | `trtllm_time_per_output_token_seconds` |
    | `gen_ai.server.request.queued` | `trtllm_num_requests_waiting` |
    | `gen_ai.server.request.running` | `trtllm_num_requests_running` |
    | `gen_ai.server.kv_cache.utilization` | `trtllm_kv_cache_utilization` |
    | `gen_ai.server.usage.input_tokens` | `trtllm_prompt_tokens_total` |
    | `gen_ai.server.usage.cache_read.input_tokens` | `trtllm_prompt_cached_tokens_total` |
    | `gen_ai.server.usage.computed.input_tokens` | — |
    | `gen_ai.server.usage.output_tokens` | `trtllm_generation_tokens_total` |

    TRT-LLM emits `trtllm_num_requests_waiting`, `trtllm_num_requests_running`, and `trtllm_kv_cache_utilization` only when `enable_iter_perf_stats: true` is set in the `trtllm-serve --config` file (default false). Without it the exporter has no native metrics to translate and these signals are missing.

=== "TokenSpeed"

    Profile: [`tokenspeed.yaml`](https://github.com/kubernetes-sigs/model-serving-signals/blob/main/config/profiles/tokenspeed.yaml)

    | Contract Signal | PromQL |
    | --- | --- |
    | `gen_ai.server.request.duration` | `tokenspeed:e2e_request_latency_seconds` |
    | `gen_ai.server.time_to_first_token` | `tokenspeed:time_to_first_token_seconds` |
    | `gen_ai.server.time_per_output_token` | `tokenspeed:decode_time_per_output_token_seconds` |
    | `gen_ai.server.request.queued` | `tokenspeed:num_requests_waiting` |
    | `gen_ai.server.request.running` | — |
    | `gen_ai.server.kv_cache.utilization` | — |
    | `gen_ai.server.usage.input_tokens` | — |
    | `gen_ai.server.usage.cache_read.input_tokens` | — |
    | `gen_ai.server.usage.computed.input_tokens` | — |
    | `gen_ai.server.usage.output_tokens` | — |
