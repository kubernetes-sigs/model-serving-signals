# Quickstart

Deploy a vLLM model server with the `model-serving-signals` metrics exporter sidecar and inspect the standardized contract metrics.

## **Prerequisites**

- A Kubernetes cluster with at least one NVIDIA GPU node and the NVIDIA device plugin installed.
- [`kubectl`](https://kubernetes.io/docs/tasks/tools/) configured to access your cluster.

### Verify Prerequisites

```bash
kubectl describe nodes | grep "nvidia.com/gpu:"
```

## **Steps**

=== "vLLM"

    1. Deploy the sample vLLM server (`Qwen/Qwen2.5-0.5B-Instruct`) with the `metrics-exporter` sidecar and Service:

        ```bash
        kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/examples/vllm/deployment.yaml
        kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/examples/vllm/service.yaml
        ```

    2. Wait for the pod to be ready:

        ```bash
        kubectl wait --for=condition=Ready pod -l app=qwen2-5-0-5b --timeout=600s
        ```

    3. Port-forward the contract metrics service:

        ```bash
        kubectl port-forward svc/qwen2-5-0-5b-signals 9464:9464
        ```

    4. In another terminal, query the contract metrics:

        ```bash
        curl -s http://localhost:9464/metrics | grep '^gen_ai_server_'
        ```

        You should see the standardized contract metrics:

        | Metric | Type |
        | --- | --- |
        | `gen_ai_server_request_duration_seconds` | Histogram |
        | `gen_ai_server_time_to_first_token_seconds` | Histogram |
        | `gen_ai_server_time_per_output_token_seconds` | Histogram |
        | `gen_ai_server_request_queued` | Gauge |
        | `gen_ai_server_request_running` | Gauge |
        | `gen_ai_server_kv_cache_utilization_ratio` | Gauge |

## **Next Steps**

- Read the [Model Server Contract](../reference/contract.md).
- Visualize the metrics with the [Grafana Dashboard](../integrations/grafana.md).

## **Cleanup**

=== "vLLM"

    ```bash
    kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/examples/vllm/service.yaml --ignore-not-found
    kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/examples/vllm/deployment.yaml --ignore-not-found
    ```