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

package modelservingtrace

import (
	"math"

	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

type boundaries struct {
	queued, scheduled, first, last pcommon.Timestamp
}

func (b boundaries) valid(s ptrace.Span, tokens int64) bool {
	return s.StartTimestamp() <= b.queued && b.queued <= b.scheduled &&
		b.scheduled <= b.first && b.first <= b.last && b.last <= s.EndTimestamp() &&
		(tokens > 1 || b.first == b.last)
}

// vLLM v0.34.0 exports the three intervals in seconds using a monotonic
// clock. Only an engine-side anchor can locate them on the OTLP timeline.
// The optional field below is specific to this example, not a vLLM default.
const queueAnchor = "model_serving_signals.queue_start_unix_nano"

func vllmTimes(s ptrace.Span, tokens int64) boundaries {
	a := s.Attributes()
	anchor, ok := a.Get(queueAnchor)
	if !ok || anchor.Type() != pcommon.ValueTypeInt || anchor.Int() <= 0 {
		return boundaries{}
	}
	t := boundaries{queued: pcommon.Timestamp(anchor.Int())}
	t.scheduled = afterDuration(a, t.queued, "gen_ai.latency.time_in_queue")
	t.first = afterDuration(a, t.scheduled, "gen_ai.latency.time_in_model_prefill")
	const decodeTime = "gen_ai.latency.time_in_model_decode"
	if _, present := a.Get(decodeTime); tokens == 1 && !present {
		t.last = t.first
	} else {
		t.last = afterDuration(a, t.first, decodeTime)
	}
	return t
}

// Zero is outside the request, so a missing or invalid duration fails validation.
func afterDuration(a pcommon.Map, start pcommon.Timestamp, key string) pcommon.Timestamp {
	v, ok := a.Get(key)
	if !ok || v.Type() != pcommon.ValueTypeDouble || v.Double() < 0 {
		return 0
	}
	ns := math.Round(v.Double() * 1e9)
	if math.IsNaN(ns) || ns >= math.MaxInt64 {
		return 0
	}
	return start + pcommon.Timestamp(ns)
}

// In SGLang v0.5.23 scheduler slices are children of a thread span, itself
// a child of the request. Keep the original thread/slice tree intact. Never
// merge requests or ranks just because their spans share a trace ID.
func sglangTimes(root ptrace.Span, children map[spanKey][]ptrace.Span, tokens int64) boundaries {
	var result boundaries
	for _, thread := range children[spanKey{root.TraceID(), root.SpanID()}] {
		var t boundaries
		var prefillStart pcommon.Timestamp
		for _, stage := range children[spanKey{root.TraceID(), thread.SpanID()}] {
			switch stage.Name() {
			case "prefill_waiting":
				if t.queued != 0 {
					return boundaries{}
				}
				t.queued, t.scheduled = stage.StartTimestamp(), stage.EndTimestamp()
			case "prefill_forward":
				if t.first != 0 || stage.StartTimestamp() == 0 {
					return boundaries{}
				}
				prefillStart, t.first = stage.StartTimestamp(), stage.EndTimestamp()
			case "decode_forward":
				if t.last != 0 || tokens == 1 {
					return boundaries{}
				}
				t.last = lastToken(stage, children[spanKey{root.TraceID(), stage.SpanID()}], tokens)
			}
		}
		if t.queued == 0 || t.first == 0 {
			continue
		}
		if prefillStart != t.scheduled {
			return boundaries{}
		}
		if tokens == 1 {
			t.last = t.first
		}
		if result.queued != 0 {
			return boundaries{} // Ambiguous scheduler.
		}
		result = t
	}
	return result
}

// decode_forward may start after a scheduling gap and end after cleanup.
// The first token comes from prefill and decode_ct starts at zero.
func lastToken(stage ptrace.Span, steps []ptrace.Span, tokens int64) pcommon.Timestamp {
	var end pcommon.Timestamp
	for _, step := range steps {
		ct, ok := step.Attributes().Get("decode_ct")
		if step.Name() != "decode_loop" || !ok || ct.Type() != pcommon.ValueTypeInt || ct.Int() != tokens-2 {
			continue
		}
		// The first loop can start a fraction of a microsecond before
		// decode_forward in real traces. Only its end is a token boundary.
		if end != 0 || step.EndTimestamp() < step.StartTimestamp() ||
			step.EndTimestamp() < stage.StartTimestamp() || step.EndTimestamp() > stage.EndTimestamp() {
			return 0
		}
		end = step.EndTimestamp()
	}
	return end
}
