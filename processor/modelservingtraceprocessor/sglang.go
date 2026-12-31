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
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

// In SGLang v0.5.23 scheduler slices are children of a thread span, itself
// a child of the request. Keep the original thread/slice tree intact. Never
// merge requests or ranks just because their spans share a trace ID.
func (tree spanTree) sglangTimes(root ptrace.Span, tokens int64) boundaries {
	var result boundaries
	for _, thread := range tree.children(root) {
		var t boundaries
		var prefillStart pcommon.Timestamp
		for _, stage := range tree.children(thread) {
			switch stage.Name() {
			case "prefill_waiting":
				if t.queued != 0 {
					return boundaries{}
				}
				t.queued, t.scheduled = stage.StartTimestamp(), stage.EndTimestamp()
			case "prefill_forward":
				if t.first != 0 || stage.StartTimestamp() == 0 || stage.EndTimestamp() == 0 {
					return boundaries{}
				}
				prefillStart, t.first = stage.StartTimestamp(), stage.EndTimestamp()
			case "decode_forward":
				if t.last != 0 || tokens == 1 {
					return boundaries{}
				}
				t.last = lastToken(stage, tree.children(stage), tokens)
				if t.last == 0 {
					return boundaries{}
				}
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
