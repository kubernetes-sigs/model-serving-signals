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
	"bytes"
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
	s.SetKind(ptrace.SpanKindInternal)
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
	return s
}

func checkPhases(t *testing.T, spans ptrace.SpanSlice, source string, times ...pcommon.Timestamp) {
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
			strAttr(s.Attributes(), sourceKey) != source ||
			strAttr(s.Attributes(), idKey) != strAttr(root.Attributes(), idKey) {
			t.Fatalf("unexpected %s attributes %v", phase, s.Attributes().AsRaw())
		}
	}
}

func TestVLLMPreservesDurations(t *testing.T) {
	services := map[string]Service{server: {Engine: vllm, Role: unified, Model: "default"}}
	for _, tokens := range []int64{1, 3} {
		td := ptrace.NewTraces()
		spans := group(td, server)
		s := vllmRequest(spans)
		a := s.Attributes()
		a.PutStr(modelKey, alias)
		a.PutInt("gen_ai.usage.completion_tokens", tokens)
		if tokens == 1 {
			a.PutDouble("gen_ai.latency.time_in_model_decode", 0)
		}
		before := a.AsRaw()
		process(t, td, services)
		process(t, td, services)
		resource := td.ResourceSpans().At(0).Resource().Attributes()
		if _, ok := resource.Get(roleKey); ok || strAttr(resource, engineKey) != vllm {
			t.Fatalf("unexpected unified resource attributes: %v", resource.AsRaw())
		}
		if spans.Len() != 1 || s.Name() != request || s.Kind() != ptrace.SpanKindServer {
			t.Fatal("normalize only the request when only durations are available")
		}
		if s.TraceID() != (pcommon.TraceID{9}) || s.SpanID() != (pcommon.SpanID{1}) ||
			s.ParentSpanID() != (pcommon.SpanID{10}) || s.StartTimestamp() != 100 || s.EndTimestamp() != 1000 {
			t.Fatal("request identity or timestamps changed")
		}
		after := a.AsRaw()
		for k, value := range before {
			if after[k] != value {
				t.Errorf("lost native attribute %s", k)
			}
		}
		if after[modelKey] != alias || after[idKey] != "req-123" || after["gen_ai.usage.input_tokens"] != int64(128) ||
			after[outputKey] != tokens || after[phaseKey] != nil {
			t.Fatalf("bad request attributes %v", after)
		}
	}
}

func TestVLLMEstimatedPhases(t *testing.T) {
	services := map[string]Service{server: {Engine: vllm, Role: unified, Model: alias, EstimatePhaseTimestamps: true}}
	for _, tc := range []struct {
		name   string
		change func(pcommon.Map)
		want   []pcommon.Timestamp
	}{
		{"parent bound", func(a pcommon.Map) { a.Remove("gen_ai.latency.time_to_first_token") }, []pcommon.Timestamp{250, 350, 550, 850}},
		{"first token bound", func(a pcommon.Map) { a.PutDouble("gen_ai.latency.time_to_first_token", 4e-7) }, []pcommon.Timestamp{150, 250, 450, 750}},
		{"last token bound", func(a pcommon.Map) { a.PutDouble("gen_ai.latency.e2e", 8e-7) }, []pcommon.Timestamp{200, 300, 500, 800}},
		{"zero queue", func(a pcommon.Map) { a.PutDouble("gen_ai.latency.time_in_queue", 0) }, []pcommon.Timestamp{300, 300, 500, 800}},
		{"single token", func(a pcommon.Map) {
			a.PutInt("gen_ai.usage.completion_tokens", 1)
			a.PutDouble("gen_ai.latency.time_in_model_decode", 0)
		}, []pcommon.Timestamp{400, 500, 700}},
		{"single token without decode", func(a pcommon.Map) {
			a.PutInt("gen_ai.usage.completion_tokens", 1)
			a.Remove("gen_ai.latency.time_in_model_decode")
		}, []pcommon.Timestamp{400, 500, 700}},
		{"missing decode", func(a pcommon.Map) { a.Remove("gen_ai.latency.time_in_model_decode") }, nil},
		{"missing prefill", func(a pcommon.Map) { a.Remove("gen_ai.latency.time_in_model_prefill") }, nil},
		{"invalid TTFT", func(a pcommon.Map) { a.PutDouble("gen_ai.latency.time_to_first_token", 2e-7) }, nil},
		{"invalid E2E", func(a pcommon.Map) { a.PutDouble("gen_ai.latency.e2e", math.NaN()) }, nil},
		{"no room", func(a pcommon.Map) { a.PutDouble("gen_ai.latency.time_in_model_decode", 1e-6) }, nil},
		{"overflow", func(a pcommon.Map) { a.PutDouble("gen_ai.latency.time_in_queue", math.MaxFloat64) }, nil},
		{"negative", func(a pcommon.Map) { a.PutDouble("gen_ai.latency.time_in_queue", -1) }, nil},
		{"inconsistent count", func(a pcommon.Map) { a.PutInt("gen_ai.usage.completion_tokens", 1) }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			td := ptrace.NewTraces()
			spans := group(td, server)
			s := vllmRequest(spans)
			tc.change(s.Attributes())
			process(t, td, services)
			process(t, td, services)
			if tc.want == nil {
				if spans.Len() != 1 || s.Name() != request {
					t.Fatal("invalid timing must leave only the normalized request")
				}
				return
			}
			checkPhases(t, spans, estimated, tc.want...)
		})
	}
}

func TestVLLMExistingPhase(t *testing.T) {
	td := ptrace.NewTraces()
	spans := group(td, server)
	vllmRequest(spans)
	add(spans, "inference.prefill", 2, 1, 300, 500)
	process(t, td, map[string]Service{server: {Engine: vllm, Role: unified, Model: alias, EstimatePhaseTimestamps: true}})
	if spans.Len() != 2 || spans.At(0).Name() != request || spans.At(1).StartTimestamp() != 300 {
		t.Fatal("existing phase must be preserved without adding estimated spans")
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
			if spans.Len() != 1 || spans.At(0).Name() != request || strAttr(spans.At(0).Attributes(), modelKey) != alias {
				t.Fatal("failed to normalize unified service")
			}
		} else if spans.Len() != 1 || spans.At(0).Name() != "llm_request" {
			t.Errorf("unexpected conversion for %s", name)
		}
	}
}

func TestDisaggregatedPassThrough(t *testing.T) {
	for _, source := range []string{"config", "resource"} {
		t.Run(source, func(t *testing.T) {
			fromResource := source == "resource"
			td := ptrace.NewTraces()
			add(group(td, "gateway"), "route", 10, 0, 50, 1100)
			services := make(map[string]Service)
			for i, role := range []string{prefill, decode} {
				name := role
				svc := Service{Engine: vllm, Role: role, Model: alias, EstimatePhaseTimestamps: true}
				if fromResource {
					name, svc.Role = server, ""
				}
				services[name] = svc
				s := vllmRequest(group(td, name))
				s.SetSpanID(pcommon.SpanID{byte(i + 1)})
				if fromResource {
					td.ResourceSpans().At(i+1).Resource().Attributes().PutStr(roleKey, role)
				}
			}
			marshal := func() []byte {
				t.Helper()
				data, err := (&ptrace.JSONMarshaler{}).MarshalTraces(td)
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			before := marshal()
			process(t, td, services)
			if !bytes.Equal(before, marshal()) {
				t.Fatal("disaggregated resources and spans must pass through unchanged")
			}
		})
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
		s.SetFlags(0x301)
		s.TraceState().FromRaw("vendor=test")
		s.Attributes().PutStr("module", "sglang::test")
		s.Attributes().PutStr("rid", "abc")
		s.Attributes().PutInt("gen_ai.usage.completion_tokens", tokens)
		s.Attributes().PutInt("gen_ai.usage.cached_tokens", 22)
		services := map[string]Service{sglang: {Engine: sglang, Role: unified, Model: "demo"}}
		process(t, td, services)
		process(t, td, services) // Reprocessing must not duplicate phases.
		switch tokens {
		case 1:
			checkPhases(t, spans, derived, 200, 300, 500)
		case 2:
			checkPhases(t, spans, derived, 200, 300, 500, 700)
		case 3:
			checkPhases(t, spans, derived, 200, 300, 500, 800)
		}
		if strAttr(s.Attributes(), idKey) != "abc" || stages.At(1).Name() != "prefill_waiting" ||
			s.Attributes().AsRaw()["gen_ai.usage.cache_read.input_tokens"] != int64(22) {
			t.Fatal("missing request ID or modified original scheduler span")
		}
	}
}

func TestSGLangIncompleteTree(t *testing.T) {
	for _, reason := range []string{"missing-token", "missing-forward", "duplicate", "other-request", "gap", "other-trace", "other-service", "native-phase", "outside"} {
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
			case "other-service":
				td.ResourceSpans().At(1).Resource().Attributes().PutStr("service.name", server)
			case "native-phase":
				add(stages, "inference.prefill", 7, 1, 300, 500).Attributes().PutStr(phaseKey, prefill)
			case "outside":
				step.SetEndTimestamp(940)
			case "other-trace":
				step.SetTraceID(pcommon.TraceID{10})
			}
			service := Service{Engine: sglang, Role: unified, Model: alias}
			process(t, td, map[string]Service{sglang: service, server: service})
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
		{Services: map[string]Service{server: {Engine: sglang, EstimatePhaseTimestamps: true}}},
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
	if spans.Len() != 1 || spans.At(0).Name() != request {
		t.Fatal("expected a unified instance from the resource role")
	}
}
