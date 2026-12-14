# Quickstart

Deploy a model server with the `model-serving-signals` metrics exporter sidecar and inspect the standardized contract metrics.

## **Prerequisites**

- A Kubernetes cluster (for example `kind`, `minikube`, or a cloud cluster).
- [`kubectl`](https://kubernetes.io/docs/tasks/tools/#kubectl) configured to access your cluster.
- A GPU is not needed for the mocker. For real model servers, a GPU node with either the [NVIDIA GPU Operator](https://docs.nvidia.com/datacenter/cloud-native/gpu-operator/latest/index.html) or the [NVIDIA device plugin for Kubernetes](https://github.com/NVIDIA/k8s-device-plugin) installed.

## **Steps**

Choose one of the following options.

=== "vLLM (Mocker)"

    1. Deploy the vLLM mocker with the `metrics-exporter` sidecar:

        ```bash
        kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/examples/mocker/pod.yaml
        ```

    2. Wait for the pod to be ready:

        ```bash
        kubectl wait --for=condition=Ready pod/vllm-mocker --timeout=600s
        ```

    3. Port-forward the contract metrics endpoint:

        ```bash
        kubectl port-forward pod/vllm-mocker 9464:9464
        ```

    4. In another terminal, query the contract metrics:

        ```bash
        curl -s http://localhost:9464/metrics | grep '^gen_ai_server_'
        ```

        You should see the standardized contract metrics (`gen_ai_server_*`). See the [Model Server Contract](../reference/contract.md) for the full list of signals.

=== "vLLM (GPU)"

    1. Verify the GPU on the node:

        ```bash
        kubectl describe nodes | grep "nvidia.com/gpu:"
        ```

    2. Deploy the sample vLLM server (`Qwen/Qwen2.5-0.5B-Instruct`) with the `metrics-exporter` sidecar and Service:

        ```bash
        kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/examples/vllm/deployment.yaml
        kubectl apply -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/examples/vllm/service.yaml
        ```

    3. Wait for the pod to be ready:

        ```bash
        kubectl wait --for=condition=Ready pod -l app=qwen2-5-0-5b --timeout=600s
        ```

    4. Port-forward the contract metrics service:

        ```bash
        kubectl port-forward svc/qwen2-5-0-5b-signals 9464:9464
        ```

    5. In another terminal, query the contract metrics:

        ```bash
        curl -s http://localhost:9464/metrics | grep '^gen_ai_server_'
        ```

        You should see the standardized contract metrics (`gen_ai_server_*`). See the [Model Server Contract](../reference/contract.md) for the full list of signals.

## **Next Steps**

- Visualize the metrics with the [Grafana Dashboard](../integrations/grafana.md).

## **Cleanup**

=== "vLLM (Mocker)"

    ```bash
    kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/examples/mocker/pod.yaml --ignore-not-found
    ```

=== "vLLM (GPU)"

    ```bash
    kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/examples/vllm/service.yaml --ignore-not-found
    kubectl delete -f https://raw.githubusercontent.com/kubernetes-sigs/model-serving-signals/main/examples/vllm/deployment.yaml --ignore-not-found
    ```