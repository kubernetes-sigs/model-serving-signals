# Frequently Asked Questions (FAQ)

## What is the goal of this project?

The goal of this project is to standardize the signals of the different model-serving layers in Kubernetes, so that Kubernetes control loops and ecosystem integrations can consume them as a first-class input, without integrating with every implementation separately.

The first layer the project standardizes is the model server. Model servers such as vLLM, SGLang and TRT-LLM expose the same signals, like queued requests, running requests and latency, under engine-specific names and semantics.  
As a result, every router, autoscaler, and dashboard has to maintain its own per-engine translation.

The [Model Server Contract](contract/index.md) replaces those private translations with one shared contract: a set of metric names with precisely defined semantics, so that a threshold means the same thing on every conformant model server.

The model server is the starting point.  
As the project evolves, the same approach can be extended to additional model-serving layers.

## What does it mean to be conformant?
Conformance is defined on a pod, not on an engine or a consumer. A model server pod is conformant when its endpoint serves the signals of the [Model Server Contract](contract/index.md) with the contract semantics. 
The conformance suite drives load and verifies the reported values, not only the presence of a metric name.

## Do I need to modify the vanilla model server to conform?
No. Unmodified model servers conform through a lightweight metrics-exporter container that runs in the same Pod. It reads the engine's own metrics and serves them under the contract names.

## Is the metrics-exporter permanent?
No. The metrics-exporter exists because engines do not emit the contract signals natively yet. 
As an engine adopts the contract, its Pods drop the metrics-exporter and nothing else in the stack changes.

## What happens if an engine renames or changes a native metric?
The [Engine Mappings](contract/engine-mappings.md) is updated, and consumers keep reading the same contract names.

## How does this relate to the OpenTelemetry GenAI semantic conventions?
OpenTelemetry [GenAI SIG](https://github.com/open-telemetry/community/blob/main/projects/gen-ai.md) is one of the project sponsors.  
Where the OpenTelemetry GenAI semantic conventions already define a metric, the contract adopts it verbatim. 
Where they do not, the contract follows the same naming conventions, and the new signals are worked on together with the OpenTelemetry GenAI SIG.

## How can I get involved with this project?
The [Contributing](../contributing/index.md) page keeps track of how to get involved with the project.
