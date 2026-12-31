# Examples

Working examples of a model server running alongside the model-serving-signals metrics exporter.

## vLLM + exporter sidecar

[`vllm/`](vllm/) deploys a vLLM server and the metrics exporter as two containers in a single pod:

- **engine** - serves the model and exposes native Prometheus metrics on `:8000/metrics`.
- **metrics-exporter** - runs as a sidecar, scrapes `localhost:8000/metrics`, maps vLLM's native metrics onto the signal contract using the bundled vLLM profile (`/config/profiles/vllm.yaml`, baked into the image), and re-emits them on `:9464` under engine-agnostic names.

### Running

```shell
kubectl apply -f vllm/
```

Qwen2.5-0.5B-Instruct downloads from Hugging Face without an access request, so no Hugging Face token is needed. vLLM still needs a GPU node, so adjust the image, resources, and node selection for your cluster before applying.

### What the exporter emits

Scraping the exporter on `:9464` returns the contract signals (`gen_ai_server_*`) mapped from vLLM's native metrics, keeping the native labels such as `engine` and `model_name`. See the [signal contract](https://model-serving-signals.sigs.k8s.io/overview/contract/) for the full signal list.

### Exporter image

The example points at the staging image `us-central1-docker.pkg.dev/k8s-staging-images/model-serving-signals/metrics-exporter:main`, which tracks the main branch. On release this is swapped for the formal `registry.k8s.io` tag.

## SGLang + exporter sidecar

[`sglang/`](sglang/) is the same setup with an SGLang server, using the bundled SGLang profile (`/config/profiles/sglang.yaml`):

```shell
kubectl apply -f sglang/
```

It differs from the vLLM example in two ways:

- SGLang serves `/metrics` only when started with `--enable-metrics`.
- `SGLANG_ENABLE_HEALTH_ENDPOINT_GENERATION=false` makes [`/health`](https://docs.sglang.io/docs/basic_usage/native_api#health-check)
  return without generating a token. Otherwise it takes at least 1s, which exceeds the default readiness probe timeout.

## TRT-LLM + exporter sidecar

[`trt-llm/`](trt-llm/) is the same setup with a TRT-LLM server (`trtllm-serve`), using the bundled TRT-LLM profile (`/config/profiles/trt-llm.yaml`):

```shell
kubectl apply -f trt-llm/
```

It differs from the vLLM example in these ways:

- `trtllm-serve` answers `/metrics` with JSON iteration stats, not Prometheus text, so the exporter cannot parse it.
  The exporter runs with `--engine-metrics-path=/prometheus/metrics` instead.
- `trtllm-serve` reads its `--config` file from a ConfigMap, which sets:
    - `return_perf_metrics: true`, or `trtllm-serve` does not serve `/prometheus/metrics`.
    - `enable_iter_perf_stats: true`, or `trtllm-serve` does not emit the gauges behind `gen_ai.server.request.running`,
      `gen_ai.server.request.queued`, and `gen_ai.server.kv_cache.utilization`, and the exporter skips them.

Known limitation in TRT-LLM 1.3.0: `gen_ai.server.request.queued` can stay at 0 while requests wait for a batch slot,
because TRT-LLM does not count its internal waiting queue.
[NVIDIA/TensorRT-LLM#22031](https://github.com/NVIDIA/TensorRT-LLM/pull/22031) changes this for 1.4.0.

## vLLM-Omni + exporter sidecar

[`vllm-omni/`](vllm-omni/) is the same setup with an image model. vLLM-Omni fills its metrics only with `--log-stats`, and the exporter runs with `--profile=/config/profiles/vllm-omni.yaml`.

```shell
kubectl apply -f vllm-omni/
```

## Mocker (CPU only)

[`mocker/`](mocker/) runs each engine without a GPU. We use [Dynamo mocker](https://docs.nvidia.com/dynamo/knowledge-base/concepts/simulation/kubernetes-mocker)
that fakes inference engine and emits the engine's native metrics, and the metrics exporter sidecar maps them onto the signal contract:

| Engine       | Manifests                            |
|--------------|--------------------------------------|
| vLLM         | [`mocker/vllm/`](mocker/vllm/)       |
| SGLang       | [`mocker/sglang/`](mocker/sglang/)   |
| TRT-LLM      | [`mocker/trt-llm/`](mocker/trt-llm/) |

```shell
kubectl apply -f mocker/vllm/
```
