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
	"context"
	"math"
	"testing"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/processor"
)

const (
	server  = "server"
	alias   = "alias"
	decode  = "decode"
	prefill = "prefill"
	unified = "unified"
)

func process(t *testing.T, td ptrace.Traces, services map[string]Service) {
	t.Helper()
	called := false
	next, err := consumer.NewTraces(func(_ context.Context, data ptrace.Traces) error {
		called = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f := NewFactory()
	cfg := f.CreateDefaultConfig().(*Config)
	cfg.Services = services
	p, err := f.CreateTraces(t.Context(), processor.Settings{ID: component.NewID(f.Type())}, cfg, next)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Capabilities().MutatesData {
		t.Fatal("the Collector must know this processor mutates its input")
	}
	if err := p.ConsumeTraces(t.Context(), td); err != nil || !called {
		t.Fatalf("downstream called=%t, err=%v", called, err)
	}
}

func group(td ptrace.Traces, name string) ptrace.SpanSlice {
	rs := td.ResourceSpans().AppendEmpty()
	rs.Resource().Attributes().PutStr("service.name", name)
	return rs.ScopeSpans().AppendEmpty().Spans()
}

func add(spans ptrace.SpanSlice, name string, id, parent byte, start, end pcommon.Timestamp) ptrace.Span {
	s := spans.AppendEmpty()
	s.SetTraceID(pcommon.TraceID{9})
	s.SetSpanID(pcommon.SpanID{id})
	s.SetParentSpanID(pcommon.SpanID{parent})
	s.SetName(name)
	s.SetStartTimestamp(start)
	s.SetEndTimestamp(end)
	return s
}

func vllmRequest(spans ptrace.SpanSlice) ptrace.Span {
	s := add(spans, "llm_request", 1, 10, 100, 1000)
	s.SetKind(ptrace.SpanKindServer)
	s.SetFlags(0x301)
	s.TraceState().FromRaw("vendor=test")
	a := s.Attributes()
	a.PutStr("gen_ai.request.id", "req-123")
	a.PutInt("gen_ai.usage.prompt_tokens", 128)
	a.PutInt("gen_ai.usage.completion_tokens", 3)
	a.PutDouble("gen_ai.latency.time_in_queue", 1e-7)
	a.PutDouble("gen_ai.latency.time_in_model_prefill", 2e-7)
	a.PutDouble("gen_ai.latency.time_in_model_decode", 3e-7)
	a.PutDouble("gen_ai.latency.time_to_first_token", 9e-7)
	a.PutInt(queueAnchor, 200)
	return s
}

func checkPhases(t *testing.T, spans ptrace.SpanSlice, times ...pcommon.Timestamp) {
	t.Helper()
	if spans.Len() != len(times) {
		t.Fatalf("got %d spans, want %d", spans.Len(), len(times))
	}
	root := spans.At(0)
	if root.Name() != request || root.ParentSpanID() != (pcommon.SpanID{10}) {
		t.Fatalf("request lost its name or parent: %s", root.Name())
	}
	seen := map[pcommon.SpanID]bool{root.SpanID(): true}
	names := []string{"inference.scheduler_queue", "inference.prefill", "inference.decode"}
	for i, phase := range []string{"queue", prefill, decode}[:len(times)-1] {
		s := spans.At(i + 1)
		if s.Name() != names[i] || s.Kind() != ptrace.SpanKindInternal || s.TraceID() != root.TraceID() ||
			s.ParentSpanID() != root.SpanID() || s.SpanID().IsEmpty() || seen[s.SpanID()] ||
			s.Flags() != root.Flags()&0xff || s.TraceState().AsRaw() != root.TraceState().AsRaw() {
			t.Fatalf("invalid %s identity or propagation", phase)
		}
		seen[s.SpanID()] = true
		if s.StartTimestamp() != times[i] || s.EndTimestamp() != times[i+1] {
			t.Fatalf("unexpected %s interval %v..%v", phase, s.StartTimestamp(), s.EndTimestamp())
		}
		if _, ok := s.Attributes().Get(outputKey); ok || strAttr(s.Attributes(), phaseKey) != phase ||
			strAttr(s.Attributes(), idKey) != strAttr(root.Attributes(), idKey) {
			t.Fatalf("unexpected %s attributes %v", phase, s.Attributes().AsRaw())
		}
	}
}

func TestVLLM(t *testing.T) {
	services := map[string]Service{server: {Engine: vllm, Role: unified, Model: "default"}}
	td := ptrace.NewTraces()
	spans := group(td, server)
	s := vllmRequest(spans)
	s.Attributes().PutStr(modelKey, alias)
	process(t, td, services)
	process(t, td, services) // A second pass must not create duplicate spans.
	checkPhases(t, spans, 200, 300, 500, 800)
	a := s.Attributes().AsRaw()
	if a[modelKey] != alias || a[idKey] != "req-123" || a["gen_ai.usage.input_tokens"] != int64(128) ||
		a[outputKey] != int64(3) || a["gen_ai.latency.time_in_queue"] != 1e-7 {
		t.Fatalf("bad request attributes %v", a)
	}
}

func TestVLLMSingleToken(t *testing.T) {
	td := ptrace.NewTraces()
	spans := group(td, server)
	s := vllmRequest(spans)
	s.Attributes().PutInt("gen_ai.usage.completion_tokens", 1)
	s.Attributes().PutDouble("gen_ai.latency.time_in_model_decode", 0)
	process(t, td, map[string]Service{server: {Engine: vllm, Role: unified, Model: alias}})
	checkPhases(t, spans, 200, 300, 500)
}

func TestVLLMIncompleteOrInvalidTiming(t *testing.T) {
	for name, alter := range map[string]func(pcommon.Map){
		"stock":     func(a pcommon.Map) { a.Remove(queueAnchor) },
		"early":     func(a pcommon.Map) { a.PutInt(queueAnchor, 50) },
		"late":      func(a pcommon.Map) { a.PutInt(queueAnchor, 600) },
		"negative":  func(a pcommon.Map) { a.PutDouble("gen_ai.latency.time_in_queue", -1) },
		"missing":   func(a pcommon.Map) { a.Remove("gen_ai.latency.time_in_model_prefill") },
		"nonfinite": func(a pcommon.Map) { a.PutDouble("gen_ai.latency.time_in_queue", math.NaN()) },
	} {
		t.Run(name, func(t *testing.T) {
			td := ptrace.NewTraces()
			spans := group(td, server)
			s := vllmRequest(spans)
			alter(s.Attributes())
			process(t, td, map[string]Service{server: {Engine: vllm, Role: unified, Model: alias}})
			if s.Name() != request || spans.Len() != 1 || strAttr(s.Attributes(), modelKey) != alias {
				t.Fatal("must preserve the request without inventing phase spans")
			}
		})
	}
}

func TestSharedCollector(t *testing.T) {
	td := ptrace.NewTraces()
	services := make(map[string]Service)
	for _, name := range []string{"gateway", prefill, decode, "unknown", "multi", "failed", "preempted", "no-model", "no-usage", unified} {
		spans := group(td, name)
		s := vllmRequest(spans)
		svc := Service{Engine: vllm, Role: unified, Model: alias}
		switch name {
		case "gateway":
			continue
		case prefill, decode:
			td.ResourceSpans().At(td.ResourceSpans().Len()-1).Resource().Attributes().PutStr(roleKey, name)
		case "unknown":
			svc.Role = ""
		case "multi":
			s.Attributes().PutInt("gen_ai.request.n", 2)
		case "no-usage":
			s.Attributes().Remove("gen_ai.usage.completion_tokens")
		case "no-model":
			svc.Model = ""
		case "preempted":
			s.Attributes().PutInt("gen_ai.request.num_preemptions", 1)
		case "failed":
			s.Status().SetCode(ptrace.StatusCodeError)
		}
		services[name] = svc
	}
	process(t, td, services)
	for _, rs := range td.ResourceSpans().All() {
		spans := rs.ScopeSpans().At(0).Spans()
		name := strAttr(rs.Resource().Attributes(), "service.name")
		if name == unified {
			checkPhases(t, spans, 200, 300, 500, 800)
		} else if spans.Len() != 1 || spans.At(0).Name() != "llm_request" {
			t.Errorf("unexpected conversion for %s", name)
		}
	}
}

func TestSGLang(t *testing.T) {
	for _, tokens := range []int64{1, 2, 3} {
		td := ptrace.NewTraces()
		// Scheduler and tokenizer resources can arrive in either order.
		stages := group(td, sglang)
		add(stages, "Scheduler", 2, 1, 150, 950)
		add(stages, "prefill_waiting", 3, 2, 200, 300)
		add(stages, "prefill_forward", 4, 2, 300, 500)
		if tokens > 1 {
			add(stages, "decode_waiting", 5, 2, 500, 600)
			add(stages, "decode_forward", 6, 2, 600, 900)
			if tokens == 3 {
				add(stages, "decode_loop", 7, 6, 700, 800).Attributes().PutInt("decode_ct", 1)
			}
			// SGLang can timestamp the first loop just before decode_forward.
			add(stages, "decode_loop", 8, 6, 599, 700).Attributes().PutInt("decode_ct", 0)
		}
		spans := group(td, sglang)
		s := add(spans, " Req abc", 1, 10, 100, 1000)
		s.Attributes().PutStr("module", "sglang::test")
		s.Attributes().PutStr("rid", "abc")
		s.Attributes().PutInt("gen_ai.usage.completion_tokens", tokens)
		s.Attributes().PutInt("gen_ai.usage.cached_tokens", 22)
		process(t, td, map[string]Service{sglang: {Engine: sglang, Role: unified, Model: "demo"}})
		switch tokens {
		case 1:
			checkPhases(t, spans, 200, 300, 500)
		case 2:
			checkPhases(t, spans, 200, 300, 500, 700)
		case 3:
			checkPhases(t, spans, 200, 300, 500, 800)
		}
		if strAttr(s.Attributes(), idKey) != "abc" || stages.At(1).Name() != "prefill_waiting" ||
			s.Attributes().AsRaw()["gen_ai.usage.cache_read.input_tokens"] != int64(22) {
			t.Fatal("missing request ID or modified original scheduler span")
		}
	}
}

func TestSGLangIncompleteTree(t *testing.T) {
	for _, reason := range []string{"missing-token", "missing-forward", "duplicate", "other-request", "gap", "other-trace"} {
		t.Run(reason, func(t *testing.T) {
			td := ptrace.NewTraces()
			spans := group(td, sglang)
			root := add(spans, "Req abc", 1, 10, 100, 1000)
			root.Attributes().PutStr("module", "sglang::test")
			root.Attributes().PutStr("rid", "abc")
			root.Attributes().PutInt(outputKey, 2)
			stages := group(td, sglang)
			thread := add(stages, "Scheduler", 2, 1, 150, 950)
			add(stages, "prefill_waiting", 3, 2, 200, 300)
			forward := add(stages, "prefill_forward", 4, 2, 300, 500)
			add(stages, "decode_forward", 5, 2, 600, 900)
			step := add(stages, "decode_loop", 6, 5, 600, 800)
			step.Attributes().PutInt("decode_ct", 0)
			switch reason {
			case "missing-token":
				step.Attributes().Remove("decode_ct")
			case "missing-forward":
				forward.SetName("unrelated")
			case "duplicate":
				add(stages, "decode_loop", 7, 5, 600, 800).Attributes().PutInt("decode_ct", 0)
			case "other-request":
				thread.SetParentSpanID(pcommon.SpanID{99})
			case "gap":
				forward.SetStartTimestamp(310)
			case "other-trace":
				step.SetTraceID(pcommon.TraceID{10})
			}
			process(t, td, map[string]Service{sglang: {Engine: sglang, Role: unified, Model: alias}})
			if root.Name() != request || spans.Len() != 1 {
				t.Fatal("unexpected phase from ambiguous or incomplete spans")
			}
		})
	}
}

func TestServiceConfig(t *testing.T) {
	for _, cfg := range []Config{
		{},
		{Services: map[string]Service{server: {Engine: "unsupported"}}},
		{Services: map[string]Service{server: {Engine: vllm, Role: "mixed"}}},
	} {
		if cfg.Validate() == nil {
			t.Fatalf("accepted bad config: %v", cfg)
		}
	}
	td := ptrace.NewTraces()
	spans := group(td, server)
	vllmRequest(spans)
	td.ResourceSpans().At(0).Resource().Attributes().PutStr(roleKey, unified)
	process(t, td, map[string]Service{server: {Engine: vllm, Model: alias}})
	checkPhases(t, spans, 200, 300, 500, 800)
}
