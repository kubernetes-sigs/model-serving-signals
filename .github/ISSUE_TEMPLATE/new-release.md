---
name: New Release
about: Propose a new release
title: Release v0.x.0
labels: ''
assignees: ''

---

- [Introduction](#introduction)
- [Prerequisites](#prerequisites)
- [Release Process](#release-process)
- [Announce the Release](#announce-the-release)
- [Final Steps](#final-steps)

## Introduction

This document defines the process for releasing Model Serving Signals.

## Prerequisites

1. Permissions to push to the `model-serving-signals` repository.

1. Set the required environment variables based on the expected release number:

   ```shell
   export MAJOR=0
   export MINOR=1
   export PATCH=0
   export REMOTE=origin
   ```

1. If creating a release candidate, set the release candidate number.

   ```shell
   export RC=1
   ```

## Release Process

1. If needed, clone the Model Serving Signals [repo][repo].

   ```shell
   git clone -o ${REMOTE} https://github.com/kubernetes-sigs/model-serving-signals.git
   ```

1. If you already have the repo cloned, ensure it’s up-to-date and your local branch is clean.

1. Release Branch Handling:
   - For the first Release Candidate of a version:  
     Create a new release branch from the `main` branch. The branch should be named `release-${MAJOR}.${MINOR}`, for example, `release-0.1`:

     ```shell
     git checkout -b release-${MAJOR}.${MINOR}
     ```

   - For a subsequent Release Candidate, or a Major, Minor or Patch Release:  
     A release branch should already exist. In this case, check out the existing branch:

     ```shell
     git checkout -b release-${MAJOR}.${MINOR} ${REMOTE}/release-${MAJOR}.${MINOR}
     ```

1. Update release-specific content, generate release artifacts, and stage the changes.

   Currently this is done manually: in all files under `config/manifests`, replace the staging metrics-exporter image

   ```
   us-central1-docker.pkg.dev/k8s-staging-images/model-serving-signals/metrics-exporter:main
   ```

   with the release image, i.e. `registry.k8s.io/model-serving-signals/metrics-exporter:v${MAJOR}.${MINOR}.${PATCH}`
   (or `v${MAJOR}.${MINOR}.${PATCH}-rc.${RC}` for a release candidate), and stage the changes:

   ```shell
   git add config/manifests
   ```

   <!-- TODO: automate this step with a script under `hack/release.sh` and a `make release` target. -->

1. Run the unit tests and the e2e tests against all mocker engines. The e2e tests build the
   metrics-exporter image from the working tree.

    ```shell
    make test-unit
    E2E_PROFILE=config/profiles/vllm.yaml E2E_MANIFEST_DIR=config/manifests/mocker/vllm make test-e2e
    E2E_PROFILE=config/profiles/sglang.yaml E2E_MANIFEST_DIR=config/manifests/mocker/sglang make test-e2e
    E2E_PROFILE=config/profiles/trt-llm.yaml E2E_MANIFEST_DIR=config/manifests/mocker/trt-llm make test-e2e
    ```

1. Sign, commit, and push the changes to the Model Serving Signals repo.

   For a release candidate:

    ```shell
    git commit -S -m "Updates artifacts for v${MAJOR}.${MINOR}.${PATCH}-rc.${RC} release"
    ```

   For a major, minor or patch release:

    ```shell
    git commit -S -m "Updates artifacts for v${MAJOR}.${MINOR}.${PATCH} release"
    ```

1. Push your release branch to the Model Serving Signals remote.

    ```shell
    git push ${REMOTE} release-${MAJOR}.${MINOR}
    ```

1. Pushing the release branch triggers Prow to build and publish the container image to the [staging registry][],
   tagged with the branch name. Wait for the build of your commit to finish, since the tag is overwritten on
   every push to the branch.

1. Follow the [e2e steps][] to run the e2e tests against a real GPU model, with `METRICS_EXPORTER_IMAGE` set to
   the staging image of the release branch:

    ```shell
    export METRICS_EXPORTER_IMAGE=us-central1-docker.pkg.dev/k8s-staging-images/model-serving-signals/metrics-exporter:release-${MAJOR}.${MINOR}
    ```

1. Tag the head of your release branch with the number.

   For a release candidate:

    ```shell
    git tag -s -a v${MAJOR}.${MINOR}.${PATCH}-rc.${RC} -m "Model Serving Signals v${MAJOR}.${MINOR}.${PATCH}-rc.${RC} Release Candidate"
    ```

   For a major, minor or patch release:

    ```shell
    git tag -s -a v${MAJOR}.${MINOR}.${PATCH} -m "Model Serving Signals v${MAJOR}.${MINOR}.${PATCH} Release"
    ```

   **Note:** A PGP key must be [registered] to your GitHub account.

1. Push the tag to the Model Serving Signals repo.

   For a release candidate:

    ```shell
    git push ${REMOTE} v${MAJOR}.${MINOR}.${PATCH}-rc.${RC}
    ```

   For a major, minor or patch release:

    ```shell
    git push ${REMOTE} v${MAJOR}.${MINOR}.${PATCH}
    ```

1. Pushing the tag triggers Prow to build and publish the container image to the [staging registry][].
1. Submit a PR against [k8s.io][] to add the staging image tag and SHA to [`k8s-staging-model-serving-signals/images.yaml`][yaml].  
    This will promote the image to the production registry, e.g. `registry.k8s.io/model-serving-signals/metrics-exporter:v${MAJOR}.${MINOR}.${PATCH}`.
    1. Collect the release image digest from the staging registry.

        For a release candidate:
        ```shell
        docker buildx imagetools inspect us-central1-docker.pkg.dev/k8s-staging-images/model-serving-signals/metrics-exporter:v${MAJOR}.${MINOR}.${PATCH}-rc.${RC}
        ```

        For a major, minor or patch release:
        ```shell
        docker buildx imagetools inspect us-central1-docker.pkg.dev/k8s-staging-images/model-serving-signals/metrics-exporter:v${MAJOR}.${MINOR}.${PATCH}
        ```

    **Note:** Add a link to this issue when the PR is merged.
1. Test the steps in the [Getting Started guide][getting started] after the PR merges, using the manifests of the release tag
    (replace `main` with the tag in the manifest URLs, for example `v0.1.0-rc.1`).
1. Create a [new release][]:
    1. Choose the tag that you created for the release.
    1. Use the tag as the release title, i.e. `v0.1.0` refer to previous release for the content of the release body.
    1. Click "Generate release notes" and preview the release body.
    1. If this is a release candidate, select the "This is a pre-release" checkbox.
1. If you find any bugs in this process, create an [issue][].

## Announce the Release

Use the following steps to announce the release.

1. Optionally, send an announcement email to `dev@kubernetes.io` with the subject:

   ```shell
   [ANNOUNCE] Model Serving Signals v${MAJOR}.${MINOR}.${PATCH} is released
   ```

1. Add a link to the release announcement in this issue. <!-- link to an example email once we have one -->

## Final Steps

1. Update docs in the `main` branch. <!-- link to example PR once we have one -->
1. Close this issue.

[repo]: https://github.com/kubernetes-sigs/model-serving-signals
[staging registry]: https://console.cloud.google.com/artifacts/docker/k8s-staging-images/us-central1/model-serving-signals/metrics-exporter
[new release]: https://github.com/kubernetes-sigs/model-serving-signals/releases/new
[registered]: https://docs.github.com/en/authentication/managing-commit-signature-verification/checking-for-existing-gpg-keys
[k8s.io]: https://github.com/kubernetes/k8s.io
[yaml]: https://github.com/kubernetes/k8s.io/blob/main/registry.k8s.io/images/k8s-staging-model-serving-signals/images.yaml
[issue]: https://github.com/kubernetes-sigs/model-serving-signals/issues/new/choose
[getting started]: https://model-serving-signals.sigs.k8s.io/guides/getting-started
[e2e steps]: https://github.com/kubernetes-sigs/model-serving-signals/blob/main/test/e2e/README.md#steps

