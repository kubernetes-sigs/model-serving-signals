[![Go Reference](https://pkg.go.dev/badge/sigs.k8s.io/model-serving-signals.svg)](https://pkg.go.dev/sigs.k8s.io/model-serving-signals)
[![License](https://img.shields.io/github/license/kubernetes-sigs/model-serving-signals)](/LICENSE)
[![Join Slack](https://img.shields.io/badge/Join_Slack-blue?logo=slack)](https://kubernetes.slack.com/archives/C0C73KQCGN5)

# model-serving-signals

Engine-agnostic signal contract for model servers on Kubernetes: common metric semantics, engine profiles (e.g., vLLM, SGLang, TensorRT-LLM), a mapping exporter, a conformance suite, and autoscaling integration.

## Sponsoring SIGs

This project is sponsored by:

- Kubernetes [SIG Autoscaling](https://github.com/kubernetes/community/tree/master/sig-autoscaling)
- Kubernetes [SIG Instrumentation](https://github.com/kubernetes/community/tree/master/sig-instrumentation)
- OpenTelemetry [GenAI SIG](https://github.com/open-telemetry/community/blob/main/projects/gen-ai.md)

## Model-serving signal contract

See the [model server contract](site-src/reference/contract.md) for the complete metric table,
including standard names, types, units, semantics, and engine-specific metric mappings.

## Design

The motivation, scope, and design of this project are described in the [model-serving-signals proposal doc](https://docs.google.com/document/d/1o2JCgOT5qBQ0x3NsAga5AAFr9BfGjMEPWmcP0NomHgE/edit).


## Getting Started

See our website at https://model-serving-signals.sigs.k8s.io/ for detailed documentation on the model-server metrics contract, integrations, and how to extend the contract with a new signal or a new metric.

## Contributing

We currently utilize the [#model-serving-signals]((https://kubernetes.slack.com/messages/model-serving-signals)) slack channel for communications.

Contributions are readily welcomed!

Learn how to engage with the Kubernetes community on the [community page](http://kubernetes.io/community/).

### Code of conduct

Participation in the Kubernetes community is governed by the [Kubernetes Code of Conduct](code-of-conduct.md).
