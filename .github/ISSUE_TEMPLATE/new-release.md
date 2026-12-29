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

2. Set the required environment variables based on the expected release number:

   ```shell
   export MAJOR=0
   export MINOR=1
   export PATCH=0
   export REMOTE=origin
   ```

3. If creating a release candidate, set the release candidate number.

   ```shell
   export RC=1
   ```

## Release Process

1. If needed, clone the Model Serving Signals [repo][repo].

   ```shell
   git clone -o ${REMOTE} https://github.com/kubernetes-sigs/model-serving-signals.git
   ```

2. If you already have the repo cloned, ensure it’s up-to-date and your local branch is clean.

3. Release Branch Handling:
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

4. Update release-specific content, run the automated tests, generate release artifacts, and stage the changes.

   Currently this is done manually: in all files under `config/manifests`, replace the staging metrics-exporter image

   ```
   us-central1-docker.pkg.dev/k8s-staging-images/model-serving-signals/metrics-exporter:main
   ```

   with the release image, i.e. `registry.k8s.io/model-serving-signals/metrics-exporter:v${MAJOR}.${MINOR}.${PATCH}`
   (or `v${MAJOR}.${MINOR}.${PATCH}-rc.${RC}` for a release candidate), and stage the changes:

   ```shell
   make test
   make test-e2e
   git add config/manifests
   ```

   <!-- TODO: automate this step with a script under `hack/release.sh` and a `make release` target. -->

5. Sign, commit, and push the changes to the Model Serving Signals repo.

   For a release candidate:

    ```shell
    git commit -S -m "Updates artifacts for v${MAJOR}.${MINOR}.${PATCH}-rc.${RC} release"
    ```

   For a major, minor or patch release:

    ```shell
    git commit -S -m "Updates artifacts for v${MAJOR}.${MINOR}.${PATCH} release"
    ```

6. Push your release branch to the Model Serving Signals remote.

    ```shell
    git push ${REMOTE} release-${MAJOR}.${MINOR}
    ```

7. Tag the head of your release branch with the number.

   For a release candidate:

    ```shell
    git tag -s -a v${MAJOR}.${MINOR}.${PATCH}-rc.${RC} -m "Model Serving Signals v${MAJOR}.${MINOR}.${PATCH}-rc.${RC} Release Candidate"
    ```

   For a major, minor or patch release:

    ```shell
    git tag -s -a v${MAJOR}.${MINOR}.${PATCH} -m "Model Serving Signals v${MAJOR}.${MINOR}.${PATCH} Release"
    ```

   **Note:** A PGP key must be [registered] to your GitHub account.

8. Push the tag to the Model Serving Signals repo.

   For a release candidate:

    ```shell
    git push ${REMOTE} v${MAJOR}.${MINOR}.${PATCH}-rc.${RC}
    ```

   For a major, minor or patch release:

    ```shell
    git push ${REMOTE} v${MAJOR}.${MINOR}.${PATCH}
    ```

9. Pushing the tag triggers Prow to build and publish the container image to the [staging registry][].
10. Submit a PR against [k8s.io][] to add the staging image tag and SHA to [`k8s-staging-model-serving-signals/images.yaml`][yaml].  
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
11. Test the steps in the [Getting Started guide][getting started] after the PR merges, using the manifests of the release tag
    (replace `main` with the tag in the manifest URLs, for example `v0.1.0-rc.1`).
12. Create a [new release][]:
    1. Choose the tag that you created for the release.
    2. Use the tag as the release title, i.e. `v0.1.0` refer to previous release for the content of the release body.
    3. Click "Generate release notes" and preview the release body.
    4. If this is a release candidate, select the "This is a pre-release" checkbox.
13. If you find any bugs in this process, create an [issue][].

## Announce the Release

Use the following steps to announce the release.

1. Optionally, send an announcement email to `dev@kubernetes.io` with the subject:

   ```shell
   [ANNOUNCE] Model Serving Signals v${MAJOR}.${MINOR}.${PATCH} is released
   ```

2. Add a link to the release announcement in this issue. <!-- link to an example email once we have one -->

## Final Steps

1. Update docs in the `main` branch. <!-- link to example PR once we have one -->
2. Close this issue.

[repo]: https://github.com/kubernetes-sigs/model-serving-signals
[staging registry]: https://console.cloud.google.com/artifacts/docker/k8s-staging-images/us-central1/model-serving-signals/metrics-exporter
[new release]: https://github.com/kubernetes-sigs/model-serving-signals/releases/new
[registered]: https://docs.github.com/en/authentication/managing-commit-signature-verification/checking-for-existing-gpg-keys
[k8s.io]: https://github.com/kubernetes/k8s.io
[yaml]: https://github.com/kubernetes/k8s.io/blob/main/registry.k8s.io/images/k8s-staging-model-serving-signals/images.yaml
[issue]: https://github.com/kubernetes-sigs/model-serving-signals/issues/new/choose
[getting started]: https://model-serving-signals.sigs.k8s.io/guides/getting-started

