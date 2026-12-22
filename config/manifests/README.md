# Examples

Working examples of a model server running alongside the model-serving-signals
metrics exporter.

## vLLM + exporter sidecar

[`vllm/`](vllm/) deploys a vLLM server (Qwen2.5-0.5B-Instruct) and the metrics exporter as two containers in a single pod:

- **qwen2-5-0-5b** serves the model and exposes native Prometheus metrics on `:8000/metrics`.
- **metrics-exporter** runs as a sidecar, scrapes `localhost:8000/metrics`, maps vLLM's native metrics onto the signal contract using the bundled vLLM profile (`/config/profiles/vllm.yaml`, baked into the image), and re-emits them on `:9464` under engine-agnostic names.

A `Service` exposes `:9464` so a Prometheus scraper can collect the contract signals.

### Running

```sh
kubectl apply -f vllm/
```

Qwen2.5-0.5B-Instruct downloads from Hugging Face without an access request, so no Hugging Face token is needed. vLLM still needs a GPU node, so adjust the image, resources, and node selection for your cluster before applying.

### What the exporter emits

Scraping the exporter on `:9464` returns the contract signals (`gen_ai_server_*`) mapped from vLLM's native metrics, keeping the native labels such as `engine` and `model_name`. See the [signal contract](https://model-serving-signals.sigs.k8s.io/overview/contract/) for the full signal list.

### Exporter image

The example points at the staging image `us-central1-docker.pkg.dev/k8s-staging-images/model-serving-signals/metrics-exporter:main`, which tracks the main branch. On release this is swapped for the formal `registry.k8s.io` tag.

## TensorRT-LLM

The vLLM example above also works for TensorRT-LLM (`trtllm-serve`) with these changes:

- `trtllm-serve` answers `/metrics` with JSON iteration stats, not Prometheus text, so the exporter cannot parse it.
- Prometheus metrics are served at `/prometheus/metrics`, and only when `return_perf_metrics: true` is set in the
  `trtllm-serve --config` file.
- Set `enable_iter_perf_stats: true` in the same file as well, or `trtllm-serve` does not emit
  `trtllm_kv_cache_utilization` and the exporter skips `gen_ai.server.kv_cache.utilization`.
- Run the exporter with `--profile=/config/profiles/trt-llm.yaml` and `--engine-metrics-path=/prometheus/metrics`.

## Mocker (CPU only)

[`mocker/`](mocker/) runs each engine without a GPU. A [Dynamo mocker](https://docs.nvidia.com/dynamo/knowledge-base/concepts/simulation/kubernetes-mocker)
fakes inference and emits the engine's native metrics, and the metrics exporter sidecar maps them onto the signal contract:

| Engine       | Manifests                            |
|--------------|--------------------------------------|
| vLLM         | [`mocker/vllm/`](mocker/vllm/)       |
| SGLang       | [`mocker/sglang/`](mocker/sglang/)   |
| TensorRT-LLM | [`mocker/trt-llm/`](mocker/trt-llm/) |

```sh
kubectl apply -f mocker/vllm/
```

Each `Service` exposes `:8000` for inference and `:9464` for the contract signals.

## Grafana dashboard

A Grafana dashboard for the contract signals, working the same for every engine, is in [`../../grafana/`](../../grafana/).
See the [Grafana dashboard guide](https://model-serving-signals.sigs.k8s.io/integrations/grafana/) to import or
customize it.
