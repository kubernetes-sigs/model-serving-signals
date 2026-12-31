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

=== "vLLM-Omni"

    Profile: [`vllm-omni.yaml`](https://github.com/kubernetes-sigs/model-serving-signals/blob/main/config/profiles/vllm-omni.yaml)

    | Contract Signal | PromQL |
    | --- | --- |
    | `gen_ai.server.request.duration` | `vllm_omni:e2e_request_latency_s` |
    | `gen_ai.server.time_to_first_token` | — |
    | `gen_ai.server.time_per_output_token` | — |
    | `gen_ai.server.request.queued` | — |
    | `gen_ai.server.request.running` | `vllm_omni:num_requests_running` |
    | `gen_ai.server.kv_cache.utilization` | — |

    vLLM-Omni runs a request through a pipeline of stages. Its `vllm_omni:` metrics cover the whole pipeline, and its `vllm:` metrics describe one stage each, so the profile maps only the first group. They have data only when the server runs with `--log-stats`.

    `gen_ai.server.request.queued` is not mapped yet. A diffusion stage reports its waiting count together with its outputs, so `vllm_omni:num_requests_waiting` misses a request that arrives while the stage generates ([vllm-omni#13007](https://github.com/vllm-project/vllm-omni/issues/13007)). That request counts as running until the next output.

    vLLM-Omni's duration histogram has no bucket above 300 seconds, so quantiles of `gen_ai.server.request.duration` stop at 300 seconds for longer jobs.
