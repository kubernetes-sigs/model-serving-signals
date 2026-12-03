[![Go Reference](https://pkg.go.dev/badge/sigs.k8s.io/model-serving-signals.svg)](https://pkg.go.dev/sigs.k8s.io/model-serving-signals)
[![License](https://img.shields.io/github/license/kubernetes-sigs/model-serving-signals)](/LICENSE)
[![Join Slack](https://img.shields.io/badge/Join_Slack-blue?logo=slack)](https://kubernetes.slack.com/archives/C0C73KQCGN5)

# model-serving-signals

model-serving-signals subproject standardizes the signals of the different model serving layers, with the goal of treating inference workloads as first class citizens in Kubernetes ecosystem. 

This project is sponsored by:

- Kubernetes [SIG Autoscaling](https://github.com/kubernetes/community/tree/master/sig-autoscaling)
- Kubernetes [SIG Instrumentation](https://github.com/kubernetes/community/tree/master/sig-instrumentation)
- OpenTelemetry [GenAI SIG](https://github.com/open-telemetry/community/blob/main/projects/gen-ai.md)

## Terminology and Definitions

The following are key industry terms that are important to understand for this project:

- **Model**: A generative AI model that has learned patterns from data and is
  used for inference. Models vary in size and architecture, from smaller
  domain-specific models to massive multi-billion parameter neural networks that
  are optimized for diverse language tasks.
- **Inference**: The process of running a generative AI model, such as a large
  language model, diffusion model etc, to generate text, embeddings, or other
  outputs from input data.
- **Engine**: The inference runtime container (vLLM, SGLang, TRT-LLM, etc), unmodified.
- **Model server**: A service (in our case, containerized) responsible for receiving inference requests and returning predictions from a model. In the context of this repo, model server can be treated as the engine plus anything needed to serve the contract.

## Design

The project's initial focus is to standardize a model-server metrics contract, including standard names, types, units and semantics, to abstract away the engine identity allowing any Kubernetes integration to seamlessly integrate with any conformant model server. 
This is an ongoing effort done in coordination and collaboration with our sponsoring SIGs and the engines communities.

![Design Diagram](./docs/model-server-contract-design.png)

> Unmodified engines conform today through a lightweight exporter container in the same Pod; as engines adopt the contract natively, the exporter goes away. Consumers and the conformance suite only depend on the Pod's endpoints.

See our [model server contract](site-src/reference/contract.md) for the most up to date 
metrics contract.

Our full roadmap is defined in the [Roadmap](#roadmap) section.

## Getting Started

See our website at https://model-serving-signals.sigs.k8s.io/ for detailed documentation on the model-server metrics contract, integrations, and how to extend the contract with a new signal or a new metric.

## Roadmap

As we build `model-serving-signals` towards a GA release, we will continue to expand our capabilities, namely:

1. Standardize the model-server metrics contract:
    - Keep Extending model-server level metrics contract in coordination with the engines communities, making sure we land on similar semantics and standardized names.
    - Implement model-server conformance suite that drives load and verifies that a model server is conformant with the metrics contract.
1. Next, we will standardize the router metrics contract, which would unblock out of the box integrations in the Kubernetes ecosystem between a conformant router and conformant model servers:
    - Forming a new router metrics contract in coordination with our sponsoring SIGs and the different GenAI routers in the ecosystem.
    - Add router conformance suite that drives load and verifies the router is conformant.
1. Build off-the-shelf Kubernetes integrations on top of the contracts, for example autoscaling (HPA/VPA) driven by model-server metrics or router-to-model-server integrations.

## Contributing

We currently utilize the [#model-serving-signals](https://kubernetes.slack.com/messages/model-serving-signals) slack channel for communications.

Contributions are readily welcomed!

Learn how to engage with the Kubernetes community on the [community page](http://kubernetes.io/community/).

## Code of conduct

Participation in the Kubernetes community is governed by the [Kubernetes Code of Conduct](code-of-conduct.md).
