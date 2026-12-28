# End-to-end tests

Tests that verify the exporter against inference engines. By default they are CPU-only and run against simulated engines, so they need no GPU and run in presubmit CI. The same tests can run against a real engine on an existing cluster.

## What is tested

For each engine, the test sends inference requests, then checks that every
contract metric the exporter emits exactly matches the native metric it maps
from, series by series:

```
mocker /metrics (native) --scrape--> profile mapping --> exporter /metrics (contract)
```

## Setup

Each engine is deployed from its example manifests under
[`config/manifests/mocker/`](../../config/manifests/mocker/), so the automated tests always verify the
examples. The only change the test makes is replacing the exporter
image with the one under test, `E2E_METRICS_EXPORTER_IMAGE`. 

Each directory must hold a Service with ports named `inference` and `contract`.
The engine's native metrics are read from the port named `engine-metrics`, or
from `inference` when the Service has no such port.

## Running

```sh
make test-e2e
```

`hack/test-e2e.sh` selects the cluster; the Go test deploys, checks and deletes
the manifests of each directory, reaching the directory's Service with `curl`
from a client pod ([`test/testdata/client.yaml`](../testdata/client.yaml)).

By default the tests run against the mocker in a new kind cluster, which is
deleted at the end. This requires `docker`, `kind`, `kubectl`, `go`, and network
access (mocker image, Hugging Face tokenizer). Unless
`E2E_METRICS_EXPORTER_IMAGE` is set, the exporter image is built from the
working tree and loaded into the cluster.

To rerun only the Go test against a kept cluster:

```sh
E2E_KEEP_CLUSTER=true make test-e2e
E2E_KUBE_CONTEXT=kind-model-serving-signals-e2e E2E_METRICS_EXPORTER_IMAGE=model-serving-signals/metrics-exporter:dev go test -v ./test/e2e/...
```

### Running against an existing cluster

With `E2E_USE_KIND=false` the same tests run against the current kubeconfig
context, for example to validate a real engine on a GPU cluster. The cluster
must be able to pull the exporter image, which is required:

```sh
E2E_USE_KIND=false \
  E2E_MANIFEST_DIRS=config/manifests/vllm \
  E2E_METRICS_EXPORTER_IMAGE=<exporter-image> \
  make test-e2e
```

The tests deploy into the `default` namespace. To keep them apart from other
workloads on a shared cluster, create a namespace and pass it in
`E2E_NAMESPACE`. The namespace must exist before the run; the tests delete the
objects they created in it, not the namespace itself:

```sh
kubectl create namespace mss-e2e
E2E_NAMESPACE=mss-e2e \
  E2E_USE_KIND=false \
  E2E_MANIFEST_DIRS=config/manifests/vllm \
  E2E_METRICS_EXPORTER_IMAGE=registry.k8s.io/model-serving-signals/metrics-exporter:v0.1.0 \
  make test-e2e
kubectl delete namespace mss-e2e
```

| Variable | Default | Purpose |
| --- | --- | --- |
| `E2E_USE_KIND` | `true` | `true`: run in a new kind cluster. `false`: run against the current kubeconfig context |
| `E2E_MANIFEST_DIRS` | the `vllm`, `sglang` and `trt-llm` directories under `config/manifests/mocker/` | comma-separated manifest directories to test, relative to the repository root; each directory's base name selects its profile |
| `E2E_METRICS_EXPORTER_IMAGE` | unset | exporter image under test, deployed instead of the image in the manifests. When set, it is used as is, without building, and the cluster pulls it. When unset, `metrics-exporter` image is built from the working tree and loaded into the cluster. Required with `E2E_USE_KIND=false` |
| `E2E_ENGINE_METRICS_PATH` | `/metrics` | path the engine serves its native metrics on, for every directory in the run; for example `/prometheus/metrics` for a real TRT-LLM server |
| `E2E_NAMESPACE` | `default` | namespace to deploy the client pod and the manifests into; it must already exist and is not deleted |
| `E2E_KEEP_CLUSTER` | unset | keep the kind cluster after the run |
| `E2E_KUBE_CONTEXT` | set by the automated scripts | kube context the Go test uses; the test skips when unset |
