#!/bin/bash

# Copyright The Kubernetes Authors.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Runs the Go e2e test, which deploys and checks each manifest directory in
# E2E_MANIFEST_DIRS.
#
# USE_KIND=true: creates a new kind cluster for the run and deletes it on exit
# unless E2E_KEEP_CLUSTER=true. The exporter image under test is
# E2E_METRICS_EXPORTER_IMAGE; when it is unset, the image is built from the
# working tree and loaded into the cluster.
#
# USE_KIND=false: runs against the current kubeconfig context. The cluster must
# be able to pull E2E_METRICS_EXPORTER_IMAGE, which is required.

set -o errexit
set -o nounset
set -o pipefail

REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "${REPO_ROOT}"

KIND_CLUSTER_NAME="model-serving-signals-e2e"
# Name of the exporter image built from the working tree.
LOCAL_METRICS_EXPORTER_IMAGE="model-serving-signals/metrics-exporter:dev"

log() { echo "[e2e] $*"; }

require_tools() {
  for tool in "$@"; do
    command -v "${tool}" >/dev/null 2>&1 || { log "required tool not found: ${tool}"; exit 1; }
  done
}

cleanup() {
  local code=$?
  if [[ "${E2E_KEEP_CLUSTER:-}" != "true" ]]; then
    log "deleting kind cluster ${KIND_CLUSTER_NAME}"
    kind delete cluster --name "${KIND_CLUSTER_NAME}" >/dev/null 2>&1 || true
  fi
  exit "${code}"
}

require_tools kubectl go

if [[ "${USE_KIND:-}" == "true" ]]; then
  require_tools kind docker
  trap cleanup EXIT

  log "creating kind cluster ${KIND_CLUSTER_NAME}"
  kind delete cluster --name "${KIND_CLUSTER_NAME}" >/dev/null 2>&1 || true
  kind create cluster --name "${KIND_CLUSTER_NAME}" --wait 120s
  E2E_KUBE_CONTEXT="kind-${KIND_CLUSTER_NAME}"

  if [[ -n "${E2E_METRICS_EXPORTER_IMAGE:-}" ]]; then
    log "using exporter image ${E2E_METRICS_EXPORTER_IMAGE}"
  else
    E2E_METRICS_EXPORTER_IMAGE="${LOCAL_METRICS_EXPORTER_IMAGE}"
    log "building and loading exporter image ${E2E_METRICS_EXPORTER_IMAGE}"
    # Set IMAGE on the command line: CI (e.g. Prow) exports its own IMAGE.
    make image-load KIND_CLUSTER_NAME="${KIND_CLUSTER_NAME}" IMAGE="${E2E_METRICS_EXPORTER_IMAGE}"

    # The image import can stall the API server.
    kubectl --context "${E2E_KUBE_CONTEXT}" wait --for=condition=Ready nodes --all --timeout=120s
  fi
else
  # Don't use kind: it is the caller's responsibility that the cluster can pull
  # the exporter image; we just run the tests.
  E2E_KUBE_CONTEXT="$(kubectl config current-context)" || { log "no active kubeconfig context found"; exit 1; }
  [[ -n "${E2E_METRICS_EXPORTER_IMAGE:-}" ]] || { log "E2E_METRICS_EXPORTER_IMAGE must be set when USE_KIND=false"; exit 1; }
  log "using cluster ${E2E_KUBE_CONTEXT} and exporter image ${E2E_METRICS_EXPORTER_IMAGE}"
fi

log "running Go e2e tests"
E2E_KUBE_CONTEXT="${E2E_KUBE_CONTEXT}" E2E_METRICS_EXPORTER_IMAGE="${E2E_METRICS_EXPORTER_IMAGE}" \
  go test -count=1 -v -timeout 45m ./test/e2e/...
