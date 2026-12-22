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
	"crypto/rand"
	"strings"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

const (
	engineKey = "gen_ai.inference.engine.name"
	roleKey   = "gen_ai.inference.engine.role"
	idKey     = "gen_ai.inference.request.id"
	modelKey  = "gen_ai.request.model"
	outputKey = "gen_ai.usage.output_tokens"
	phaseKey  = "gen_ai.inference.phase"
	request   = "inference_request"
)

type traceProcessor struct {
	component.StartFunc
	component.ShutdownFunc
	config *Config
	next   consumer.Traces
}

func (*traceProcessor) Capabilities() consumer.Capabilities {
	return consumer.Capabilities{MutatesData: true}
}

type spanKey struct {
	trace pcommon.TraceID
	span  pcommon.SpanID
}

type requestSpan struct {
	span    ptrace.Span
	group   ptrace.ScopeSpans
	service Service
}

// ConsumeTraces keeps no cross-batch state. Use groupbytrace upstream when
// SGLang's scheduler and tokenizer export their spans in different batches.
func (p *traceProcessor) ConsumeTraces(ctx context.Context, td ptrace.Traces) error {
	var requests []requestSpan
	children := make(map[spanKey][]ptrace.Span)
	for _, rs := range td.ResourceSpans().All() {
		attrs := rs.Resource().Attributes()
		svc, ok := p.config.Services[strAttr(attrs, "service.name")]
		if !ok || !svc.selectResource(attrs) {
			continue
		}
		for _, group := range rs.ScopeSpans().All() {
			for _, span := range group.Spans().All() {
				if span.TraceID().IsEmpty() || span.SpanID().IsEmpty() {
					continue
				}
				if svc.isRequest(span) {
					requests = append(requests, requestSpan{span, group, svc})
				}
				if svc.Engine == sglang && !span.ParentSpanID().IsEmpty() {
					key := spanKey{span.TraceID(), span.ParentSpanID()}
					children[key] = append(children[key], span)
				}
			}
		}
	}
	for _, r := range requests {
		r.normalize(children)
	}
	return p.next.ConsumeTraces(ctx, td)
}

// Trust explicit deployment metadata only. A KV connector's direction and
// service name substrings cannot reliably identify an instance's role.
func (s Service) selectResource(attrs pcommon.Map) bool {
	engine, hasEngine := attrs.Get(engineKey)
	role, hasRole := attrs.Get(roleKey)
	if hasEngine && engine.Str() != s.Engine {
		return false
	}
	if hasRole && (role.Str() == "" || s.Role != "" && role.Str() != s.Role) {
		return false
	}
	if !hasRole && s.Role != "" {
		attrs.PutStr(roleKey, s.Role)
	}
	if !hasEngine {
		attrs.PutStr(engineKey, s.Engine)
	}
	// A P/D leg is not an entire logical request. Keep its original tree.
	return strAttr(attrs, roleKey) == "unified"
}

func (s Service) isRequest(span ptrace.Span) bool {
	if span.Status().Code() == ptrace.StatusCodeError || span.StartTimestamp() == 0 || span.EndTimestamp() < span.StartTimestamp() {
		return false
	}
	a := span.Attributes()
	if n, ok := a.Get("gen_ai.request.n"); ok && n.Int() != 1 {
		return false
	}
	if n, ok := a.Get("gen_ai.request.num_preemptions"); ok && n.Int() != 0 {
		return false
	}
	if s.Engine == vllm {
		return span.Name() == "llm_request"
	}
	return strings.HasPrefix(strings.TrimSpace(span.Name()), "Req ") &&
		strings.HasPrefix(strAttr(a, "module"), "sglang::") && strAttr(a, "rid") != ""
}

func strAttr(a pcommon.Map, key string) string {
	if v, ok := a.Get(key); ok {
		return v.Str()
	}
	return ""
}

func copyCount(a pcommon.Map, src, dst string) {
	if _, exists := a.Get(dst); exists {
		return
	}
	if v, ok := a.Get(src); ok && v.Type() == pcommon.ValueTypeInt && v.Int() >= 0 {
		a.PutInt(dst, v.Int())
	}
}

func (r requestSpan) normalize(children map[spanKey][]ptrace.Span) {
	a := r.span.Attributes()
	out, ok := a.Get(outputKey)
	if !ok {
		out, ok = a.Get("gen_ai.usage.completion_tokens")
	}
	if !ok || out.Type() != pcommon.ValueTypeInt || out.Int() < 1 {
		return
	}
	if strAttr(a, modelKey) == "" {
		if r.service.Model == "" {
			return // Never substitute the served model for the caller's alias.
		}
		a.PutStr(modelKey, r.service.Model)
	}
	r.span.SetName(request)
	if strAttr(a, idKey) == "" {
		id := strAttr(a, "gen_ai.request.id")
		if id == "" && r.service.Engine == sglang {
			id = strAttr(a, "rid")
		}
		if id != "" {
			a.PutStr(idKey, id)
		}
	}
	copyCount(a, "gen_ai.usage.prompt_tokens", "gen_ai.usage.input_tokens")
	copyCount(a, "gen_ai.usage.completion_tokens", outputKey)

	var times boundaries
	if r.service.Engine == sglang {
		copyCount(a, "gen_ai.usage.cached_tokens", "gen_ai.usage.cache_read.input_tokens")
		times = sglangTimes(r.span, children, out.Int())
	} else {
		times = vllmTimes(r.span, out.Int())
	}
	if !times.valid(r.span, out.Int()) {
		return
	}
	r.addPhase("inference.scheduler_queue", "queue", times.queued, times.scheduled)
	r.addPhase("inference.prefill", "prefill", times.scheduled, times.first)
	if out.Int() > 1 {
		r.addPhase("inference.decode", "decode", times.first, times.last)
	}
}

func (r requestSpan) addPhase(name, phase string, start, end pcommon.Timestamp) {
	s := r.group.Spans().AppendEmpty()
	var id pcommon.SpanID
	rand.Read(id[:])
	s.SetSpanID(id)
	s.SetTraceID(r.span.TraceID())
	s.SetParentSpanID(r.span.SpanID())
	s.SetFlags(r.span.Flags() & 0xff) // Only W3C trace flags, not the parent's remote bit.
	r.span.TraceState().CopyTo(s.TraceState())
	s.SetName(name)
	s.SetKind(ptrace.SpanKindInternal)
	s.SetStartTimestamp(start)
	s.SetEndTimestamp(end)
	s.Attributes().PutStr(phaseKey, phase)
	s.Attributes().PutStr("model_serving_signals.phase.source", "derived")
	if id := strAttr(r.span.Attributes(), idKey); id != "" {
		s.Attributes().PutStr(idKey, id)
	}
}
