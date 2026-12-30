# End-to-end tests

Tests that verify the exporter against inference engines. By default they are CPU-only and run against simulated engines, so they need no GPU and run in presubmit CI. The same tests can run against a real engine on an existing cluster.

## What is tested

Each run tests one engine: the test sends inference requests, then checks that every
contract metric the exporter emits exactly matches the native metric it maps
from, series by series:

```
mocker /metrics (native) --scrape--> profile mapping --> exporter /metrics (contract)
```

## Setup

A run is defined by two paths:

- `E2E_PROFILE`: the engine profile the exporter's output is checked against.
- `E2E_MANIFEST_DIR`: a directory of manifests to deploy, the engine with the
  exporter as a sidecar.

In CI, the mocker engines are deployed from their example manifests under
[`config/manifests/mocker/`](../../config/manifests/mocker/), so the automated tests always verify the
examples.  
The only change the test makes is replacing the exporter
image with the one under test, `E2E_METRICS_EXPORTER_IMAGE`.

The directory must hold a Service with ports named `inference` and `contract`.
The engine's native metrics are read from the port named `engine-metrics`, or
from `inference` when the Service has no such port.

## Running mocker in Kind

```shell
make test-e2e
```

runs by default the vLLM mocker. 
To run another engine, pass its profile and manifests.  

for running the e2e tests against sglang mocker:
```shell
E2E_PROFILE=config/profiles/sglang.yaml E2E_MANIFEST_DIR=config/manifests/mocker/sglang make test-e2e
```
for running the e2e tests against trt-llm mocker:
```shell
E2E_PROFILE=config/profiles/trt-llm.yaml E2E_MANIFEST_DIR=config/manifests/mocker/trt-llm make test-e2e
``` 

By default the test runs in a new kind cluster, which is
deleted at the end.  
Unless
`E2E_METRICS_EXPORTER_IMAGE` is set, the exporter image is built from the
working tree and loaded into the cluster.

To rerun only the Go test against a kept cluster:

```shell
E2E_KEEP_CLUSTER=true make test-e2e
E2E_KUBE_CONTEXT=kind-model-serving-signals-e2e \
  E2E_PROFILE=$PWD/config/profiles/vllm.yaml \
  E2E_MANIFEST_DIR=$PWD/config/manifests/mocker/vllm \
  E2E_NAMESPACE=default \
  E2E_ENGINE_METRICS_PATH=/metrics \
  E2E_OUTPUT_MODALITY=text \
  E2E_METRICS_EXPORTER_IMAGE=model-serving-signals/metrics-exporter:dev \
  go test -v ./test/e2e/...
```

## Running against an existing cluster

With `E2E_USE_KIND=false` the same test runs against the current kubeconfig context, 
for example to validate a real engine on a GPU cluster.  
The cluster must be able to pull the exporter image, which is required.  

- The namespace must exist before the run.
- the tests delete the objects they created in it, not the namespace itself.

The steps below show how to test real GPU model using vllm.

### Steps

1. Set the required namespace and `metrics-exporter` image:

    ```shell
    export NAMESPACE=model-serving-signals-e2e
    export METRICS_EXPORTER_IMAGE=registry.k8s.io/model-serving-signals/metrics-exporter:v0.1.0
    ```

1. Create the namespace:
    ```shell
    kubectl create namespace ${NAMESPACE}
    ```

1. Run the e2e tests:
    ```shell
    E2E_NAMESPACE=${NAMESPACE} \
    E2E_USE_KIND=false \
    E2E_PROFILE=config/profiles/vllm.yaml \
    E2E_MANIFEST_DIR=config/manifests/vllm \
    E2E_METRICS_EXPORTER_IMAGE=${METRICS_EXPORTER_IMAGE} \
    make test-e2e
    ```

    For vLLM-Omni, set `E2E_PROFILE=config/profiles/vllm-omni.yaml`, `E2E_MANIFEST_DIR=config/manifests/vllm-omni`
    and `E2E_OUTPUT_MODALITY=image`: its example runs an image model.
1. Optionally delete the namespace:

    ```shell
    kubectl delete namespace ${NAMESPACE}
    ```

## Configuration

The table below shows all e2e tests configuration options:

| Variable | Default | Purpose |
| --- | --- | --- |
| `E2E_USE_KIND` | `true` | `true`: run in a new kind cluster. `false`: run against the current kubeconfig context |
| `E2E_PROFILE` | `config/profiles/vllm.yaml` | engine profile to check the exporter against; a path relative to the repository root, or absolute path|
| `E2E_MANIFEST_DIR` | `config/manifests/mocker/vllm` | directory of manifests to deploy; a path relative to the repository root, or absolute |
| `E2E_METRICS_EXPORTER_IMAGE` | unset | exporter image under test, deployed instead of the image in the manifests. When set, it is used as is, without building, and the cluster pulls it. When unset, `metrics-exporter` image is built from the working tree and loaded into the cluster. Required with `E2E_USE_KIND=false` |
| `E2E_ENGINE_METRICS_PATH` | `/metrics` | path the engine serves its native metrics on; for example `/prometheus/metrics` for a real TRT-LLM server |
| `E2E_OUTPUT_MODALITY` | `text` | what the deployed model generates: `text` or `image` |
| `E2E_NAMESPACE` | `default` | namespace to deploy the client pod and the manifests into; it must already exist and is not deleted |
| `E2E_KEEP_CLUSTER` | unset | keep the kind cluster after the run |
| `E2E_KUBE_CONTEXT` | set by the automated scripts | kube context the Go test uses; the test skips when unset |
