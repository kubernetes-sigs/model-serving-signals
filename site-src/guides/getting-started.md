# Getting Started

Deploy a model server with the `model-serving-signals` metrics exporter sidecar and inspect the standardized contract metrics.

## **Prerequisites**

- A Kubernetes cluster (for example `kind`, `minikube`, or a cloud cluster).
- [`kubectl`](https://kubernetes.io/docs/tasks/tools/#kubectl) configured to access your cluster.

## **Steps**

### Deploy

Choose an option below:

=== "Mocker"

    The mocker simulates a model server on CPU only, no GPU is needed. Choose the engine to simulate:

    === "vLLM Mocker"

        1. Deploy the vLLM mocker with the `metrics-exporter` sidecar:

            ```bash
            kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/mocker/vllm/deployment.yaml
            kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/mocker/vllm/service.yaml
            ```

        2. Wait for the pod to be ready:

            ```bash
            kubectl wait --for=condition=Ready pod -l app=vllm-mocker --timeout=600s
            ```

        3. Port-forward the service endpoints (`:8000` for inference, `:9464` for contract metrics):

            ```bash
            kubectl port-forward svc/vllm-mocker 8000:8000 9464:9464
            ```

    === "SGLang Mocker"

        1. Deploy the SGLang mocker with the `metrics-exporter` sidecar:

            ```bash
            kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/mocker/sglang/deployment.yaml
            kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/mocker/sglang/service.yaml
            ```

        2. Wait for the pod to be ready:

            ```bash
            kubectl wait --for=condition=Ready pod -l app=sglang-mocker --timeout=600s
            ```

        3. Port-forward the service endpoints (`:8000` for inference, `:9464` for contract metrics):

            ```bash
            kubectl port-forward svc/sglang-mocker 8000:8000 9464:9464
            ```

    === "TRT-LLM Mocker"

        1. Deploy the TRT-LLM mocker with the `metrics-exporter` sidecar:

            ```bash
            kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/mocker/trt-llm/deployment.yaml
            kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/mocker/trt-llm/service.yaml
            ```

        2. Wait for the pod to be ready:

            ```bash
            kubectl wait --for=condition=Ready pod -l app=trt-llm-mocker --timeout=600s
            ```

        3. Port-forward the service endpoints (`:8000` for inference, `:9464` for contract metrics):

            ```bash
            kubectl port-forward svc/trt-llm-mocker 8000:8000 9464:9464
            ```

=== "vLLM (GPU)"

    1. For this setup, you will need 1 GPU to run the sample model server. Adjust the number of replicas/GPUs as needed based on your selected model.

        Verify the GPU on the node:

        ```bash
        kubectl describe nodes | grep "nvidia.com/gpu"
        ```

    2. Deploy the sample vLLM server (`Qwen/Qwen2.5-0.5B-Instruct`) with the `metrics-exporter` sidecar and Service:

        ```bash
        kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/vllm/deployment.yaml
        kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/vllm/service.yaml
        ```

    3. Wait for the pod to be ready:

        ```bash
        kubectl wait --for=condition=Ready pod -l app=qwen2-5-0-5b --timeout=600s
        ```

    4. Port-forward the service endpoints (`:8000` for inference, `:9464` for contract metrics):

        ```bash
        kubectl port-forward svc/qwen2-5-0-5b-signals 8000:8000 9464:9464
        ```

=== "SGLang (GPU)"

    1. For this setup, you will need 1 GPU to run the sample model server. Adjust the number of replicas/GPUs as needed based on your selected model.

        Verify the GPU on the node:

        ```bash
        kubectl describe nodes | grep "nvidia.com/gpu"
        ```

    2. Deploy the sample SGLang server (`Qwen/Qwen2.5-0.5B-Instruct`) with the `metrics-exporter` sidecar and Service:

        ```bash
        kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/sglang/deployment.yaml
        kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/sglang/service.yaml
        ```

    3. Wait for the pod to be ready:

        ```bash
        kubectl wait --for=condition=Ready pod -l app=sglang-qwen2-5-0-5b --timeout=600s
        ```

    4. Port-forward the service endpoints (`:8000` for inference, `:9464` for contract metrics):

        ```bash
        kubectl port-forward svc/sglang-qwen2-5-0-5b-signals 8000:8000 9464:9464
        ```

=== "TRT-LLM (GPU)"

    1. For this setup, you will need 1 GPU to run the sample model server. Adjust the number of replicas/GPUs as needed based on your selected model.

        Verify the GPU on the node:

        ```bash
        kubectl describe nodes | grep "nvidia.com/gpu"
        ```

    2. Deploy the sample TRT-LLM server (`Qwen/Qwen2.5-0.5B-Instruct`) with the `metrics-exporter` sidecar and Service:

        ```bash
        kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/trt-llm/configmap.yaml
        kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/trt-llm/deployment.yaml
        kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/trt-llm/service.yaml
        ```

    3. Wait for the pod to be ready:

        ```bash
        kubectl wait --for=condition=Ready pod -l app=trt-llm-qwen2-5-0-5b --timeout=1200s
        ```

    4. Port-forward the service endpoints (`:8000` for inference, `:9464` for contract metrics):

        ```bash
        kubectl port-forward svc/trt-llm-qwen2-5-0-5b-signals 8000:8000 9464:9464
        ```

### Send a Request and Query the Metrics

1. In another terminal, send a chat completions request:

    ```bash
    curl -s http://localhost:8000/v1/chat/completions \
      -H "Content-Type: application/json" \
      -d '{"model":"Qwen/Qwen2.5-0.5B-Instruct","messages":[{"role":"user","content":"Hello!"}],"max_tokens":20}'
    ```

2. Query the metrics:

    ```bash
    curl -s http://localhost:9464/metrics | grep '^gen_ai_server_'
    ```

    You should see the standardized contract metrics (`gen_ai_server_*`).  
    See the [Model Server Contract](../overview/contract/index.md) for the full list of signals.

## **Next Steps**

- Visualize the metrics with the [Grafana Dashboard](../integrations/grafana.md).

## **Cleanup**

=== "Mocker"

    === "vLLM Mocker"

        ```bash
        kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/mocker/vllm/service.yaml --ignore-not-found
        kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/mocker/vllm/deployment.yaml --ignore-not-found
        ```

    === "SGLang Mocker"

        ```bash
        kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/mocker/sglang/service.yaml --ignore-not-found
        kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/mocker/sglang/deployment.yaml --ignore-not-found
        ```

    === "TRT-LLM Mocker"

        ```bash
        kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/mocker/trt-llm/service.yaml --ignore-not-found
        kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/mocker/trt-llm/deployment.yaml --ignore-not-found
        ```

=== "vLLM (GPU)"

    ```bash
    kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/vllm/service.yaml --ignore-not-found
    kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/vllm/deployment.yaml --ignore-not-found
    ```

=== "SGLang (GPU)"

    ```bash
    kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/sglang/service.yaml --ignore-not-found
    kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/sglang/deployment.yaml --ignore-not-found
    ```

=== "TRT-LLM (GPU)"

    ```bash
    kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/trt-llm/service.yaml --ignore-not-found
    kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/trt-llm/deployment.yaml --ignore-not-found
    kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/config/manifests/trt-llm/configmap.yaml --ignore-not-found
    ```