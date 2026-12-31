/*
Copyright The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package modelservingtraceprocessor

import (
	"math"

	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

// vLLM measures the three durations on the engine clock. The frontend sees
// tokens later. Its time to first token and e2e latency can bound placement,
// but neither identifies an engine timestamp.
func estimateVLLMTimes(root ptrace.Span, tokens int64) boundaries {
	a := root.Attributes()
	q, okQ := latencyNS(a, "time_in_queue")
	p, okP := latencyNS(a, "time_in_model_prefill")
	d, okD := latencyNS(a, "time_in_model_decode")
	if _, present := a.Get("gen_ai.latency.time_in_model_decode"); tokens == 1 && !present {
		// The only token was produced by prefill. No decode interval is needed.
		okD = true
	}
	if !okQ || !okP || !okD || (tokens == 1 && d != 0) {
		return boundaries{}
	}

	// Subtract from the available interval to avoid overflow. Never shorten
	// a measured phase or extend the parent span to make the phases fit.
	lastLimit := root.EndTimestamp() - root.StartTimestamp()
	if _, present := a.Get("gen_ai.latency.e2e"); present {
		e2e, ok := latencyNS(a, "e2e")
		if !ok {
			return boundaries{}
		}
		lastLimit = min(lastLimit, e2e)
	}
	if d > lastLimit {
		return boundaries{}
	}
	firstLimit := lastLimit - d
	if _, present := a.Get("gen_ai.latency.time_to_first_token"); present {
		ttft, ok := latencyNS(a, "time_to_first_token")
		if !ok {
			return boundaries{}
		}
		firstLimit = min(firstLimit, ttft)
	}
	if p > firstLimit || q > firstLimit-p {
		return boundaries{}
	}

	// Place queue entry halfway between request start and the latest
	// feasible entry. Only this offset is estimated. All durations are fixed.
	queued := root.StartTimestamp() + (firstLimit-p-q)/2
	scheduled := queued + q
	first := scheduled + p
	return boundaries{queued: queued, scheduled: scheduled, first: first, last: first + d}
}

func latencyNS(a pcommon.Map, name string) (pcommon.Timestamp, bool) {
	v, ok := a.Get("gen_ai.latency." + name)
	if !ok || v.Type() != pcommon.ValueTypeDouble || v.Double() < 0 {
		return 0, false
	}
	ns := math.Round(v.Double() * 1e9)
	if math.IsNaN(ns) || ns >= math.MaxInt64 {
		return 0, false
	}
	return pcommon.Timestamp(ns), true
}
