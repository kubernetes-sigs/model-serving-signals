# Introduction

model-serving-signals is an official Kubernetes subproject that standardizes the signals of the different model serving layers, with the goal of representing inference workloads as first class citizens in Kubernetes ecosystem.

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
- **Model server**: A service (in our case, containerized) responsible for
  receiving inference requests and returning predictions from a model. In the
  context of this project, model server can be treated as the engine plus
  anything needed to serve the contract.

## Design

The project's initial focus is to standardize a model-server metrics contract,
including standard names, types, units and semantics, to abstract away the engine
identity allowing any Kubernetes integration to seamlessly integrate with any
conformant model server.
This is an ongoing effort done in coordination and collaboration with our
sponsoring SIGs and the engines communities.

<img src="images/model-server-contract-design.png" alt="Model Server Contract Design" class="center" width="800" />

Unmodified engines conform today through a lightweight exporter container in the
same Pod; as engines adopt the contract natively, the exporter goes away.
Consumers and the conformance suite only depend on the Pod's endpoints.

See the [Model Server Contract](overview/contract/index.md)
for the complete metric table, including standard names, types, units, semantics,
and engine-specific metric mappings.

## Integrations

- [Grafana dashboard](integrations/grafana.md) built on the contract signals, working the same for every engine.

## Extending

- [Adding a new signal (metric)](extending/adding-a-signal.md)
- [Adding a new engine](extending/adding-an-engine.md)

## Roadmap

As we build `model-serving-signals` towards a GA release, we will continue to expand our capabilities, namely:

1. Standardize the model-server metrics contract:
    - Keep extending the model-server level metrics contract in coordination with the engines communities, making sure we land on similar semantics and standardized names.
    - Implement a model-server conformance suite that drives load and verifies that a model server is conformant with the metrics contract.
1. Build off-the-shelf Kubernetes integrations on top of the contract, for example autoscaling (HPA/VPA) driven by model-server metrics.

## Who is working on model-serving-signals?

This project is sponsored by:

- Kubernetes [SIG Autoscaling](https://github.com/kubernetes/community/tree/master/sig-autoscaling)
- Kubernetes [SIG Instrumentation](https://github.com/kubernetes/community/tree/master/sig-instrumentation)
- OpenTelemetry [GenAI SIG](https://github.com/open-telemetry/community/blob/main/projects/gen-ai.md)

You can reach the maintainers of this project at:

- [Slack channel](https://kubernetes.slack.com/messages/model-serving-signals)
- [Mailing List](https://groups.google.com/a/kubernetes.io/g/sig-autoscaling)

Learn how to engage with the Kubernetes community on the
[community page](http://kubernetes.io/community/).
Contributions are readily welcomed, don't hesitate to [get involved!](contributing/index.md)

### Code of conduct

Participation in the Kubernetes community is governed by the
[Kubernetes Code of Conduct](https://github.com/kubernetes-sigs/model-serving-signals/blob/main/code-of-conduct.md).
