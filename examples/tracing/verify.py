# Copyright The Kubernetes Authors.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

"""Exercise the OpenAI completions API and check the Collector's OTLP JSON output."""

import argparse
import json
import math
import secrets
import time
import urllib.request
from pathlib import Path


def attrs(item):
    return {a["key"]: next(iter(a["value"].values())) for a in item.get("attributes", [])}


def generate(url, model, tokens, stream):
    trace, parent = secrets.token_hex(16), secrets.token_hex(8)
    body = {
        "model": model,
        "prompt": "Count from one to ten: one, two,",
        "max_tokens": tokens,
        "temperature": 0,
        "ignore_eos": True,
        "stream": stream,
    }
    if stream:
        body["stream_options"] = {"include_usage": True}
    req = urllib.request.Request(
        url.rstrip("/") + "/v1/completions",
        data=json.dumps(body).encode(),
        headers={"Content-Type": "application/json", "traceparent": f"00-{trace}-{parent}-01"},
    )
    with urllib.request.urlopen(req, timeout=90) as resp:
        if stream:
            chunks = [json.loads(line[6:]) for line in resp if line.startswith(b"data: {")]
            usage = next(chunk["usage"] for chunk in reversed(chunks) if chunk.get("usage"))
        else:
            usage = json.load(resp)["usage"]
    assert usage["completion_tokens"] == tokens, usage
    print(f"sent {trace} stream={stream} tokens={tokens}", flush=True)
    return trace, parent, usage


def read_spans(path, traces):
    found = {key: [] for key in traces}
    with path.open() as f:
        for line in f:
            if not line.endswith("\n"):
                continue  # File exporter is still writing this batch.
            for rs in json.loads(line)["resourceSpans"]:
                for scope in rs["scopeSpans"]:
                    for span in scope["spans"]:
                        if span["traceId"] in found:
                            found[span["traceId"]].append((attrs(rs["resource"]), span))
    return found


def histograms(args):
    # Run against an idle, dedicated server. Other traffic changes these totals.
    names = {"queue": "sglang:queue_time_seconds"}
    if args.engine == "vllm":
        names = {p: f"vllm:request_{p}_time_seconds" for p in ("queue", "prefill", "decode")}
    with urllib.request.urlopen(args.url.rstrip("/") + "/metrics", timeout=10) as resp:
        lines = [line.decode().rsplit(None, 1) for line in resp if not line.startswith(b"#")]
    return {
        (phase, stat): sum(
            float(row[1])
            for row in lines
            if len(row) == 2 and row[0].split("{")[0] == name + "_" + stat
        )
        for phase, name in names.items()
        for stat in ("sum", "count")
    }


def check_metrics(args, before, samples):
    after = histograms(args)
    for key, initial in before.items():
        phase, stat = key
        expected = len(samples) if stat == "count" else sum(s.get(phase, 0) for s in samples)
        actual = after[key] - initial
        # SGLang converts floating-point seconds to epoch nanoseconds.
        tolerance = len(samples) * (1e-6 if args.engine == "sglang" else 1e-9)
        assert math.isclose(actual, expected, abs_tol=tolerance), (key, actual, expected)
        print(f"PASS {phase} histogram {stat} delta={actual:g}")


def check(args, spans, parent, usage):
    roots = [(r, s) for r, s in spans if s["name"] == "inference_request"]
    assert len(roots) == 1, [s["name"] for _, s in spans]
    resource, root = roots[0]
    assert resource["gen_ai.inference.engine.name"] == args.engine
    assert resource["gen_ai.inference.engine.role"] == "unified"
    assert root["kind"] in (1, 2)
    assert root["parentSpanId"] == parent, root["parentSpanId"]
    a = attrs(root)
    assert "gen_ai.inference.phase" not in a
    assert a["gen_ai.request.model"] == args.model
    assert a["gen_ai.inference.request.id"]
    assert int(a["gen_ai.usage.input_tokens"]) == usage["prompt_tokens"]
    assert int(a["gen_ai.usage.output_tokens"]) == usage["completion_tokens"]
    phases = [s for _, s in spans if "gen_ai.inference.phase" in attrs(s)]
    names = ["queue", "prefill"]
    if usage["completion_tokens"] > 1:
        names.append("decode")
    if args.durations_only:
        if usage["completion_tokens"] == 1:
            assert a["gen_ai.latency.time_in_model_decode"] == 0
        assert not phases
        assert "model_serving_signals.queue_start_unix_nano" not in a
        print(f"PASS {root['traceId']} output={usage['completion_tokens']} durations only")
        return {
            "queue": a["gen_ai.latency.time_in_queue"],
            "prefill": a["gen_ai.latency.time_in_model_prefill"],
            "decode": a["gen_ai.latency.time_in_model_decode"],
        }
    assert len(phases) == len(names), [s["name"] for _, s in spans]
    prev = None
    durations = {}
    for phase in names:
        (s,) = [s for s in phases if attrs(s)["gen_ai.inference.phase"] == phase]
        assert s["name"] == "inference." + ("scheduler_queue" if phase == "queue" else phase)
        assert s["parentSpanId"] == root["spanId"] and s["kind"] == 1
        assert attrs(s)["gen_ai.inference.request.id"] == a["gen_ai.inference.request.id"]
        assert attrs(s)["model_serving_signals.phase.source"] == "derived"
        assert "gen_ai.usage.output_tokens" not in attrs(s)
        start, end = int(s["startTimeUnixNano"]), int(s["endTimeUnixNano"])
        assert int(root["startTimeUnixNano"]) <= start <= end <= int(root["endTimeUnixNano"])
        assert prev is None or prev == start
        prev = end
        durations[phase] = (end - start) / 1e9
        if args.engine == "vllm":
            if phase == "queue":
                assert start == int(a["model_serving_signals.queue_start_unix_nano"])
            suffix = "queue" if phase == "queue" else "model_" + phase
            assert abs(end - start - a["gen_ai.latency.time_in_" + suffix] * 1e9) <= 1
        else:
            if phase == "queue":
                assert any(
                    s["name"] == "prefill_waiting" and int(s["startTimeUnixNano"]) == start
                    for _, s in spans
                )
            boundary = {
                "queue": "prefill_waiting",
                "prefill": "prefill_forward",
                "decode": "decode_loop",
            }[phase]
            assert any(s["name"] == boundary and int(s["endTimeUnixNano"]) == end for _, s in spans)
    ms = {phase: round(value * 1000, 3) for phase, value in durations.items()}
    print(f"PASS {root['traceId']} output={usage['completion_tokens']} ms={ms}")
    return durations


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("engine", choices=["vllm", "sglang"])
    parser.add_argument("--url", default="http://127.0.0.1:8000")
    parser.add_argument("--model", default="trace-demo")
    parser.add_argument("--file", type=Path, default=Path("/tmp/mss-traces.jsonl"))
    parser.add_argument("--timeout", type=float, default=90, help="Seconds to wait for export")
    parser.add_argument("--durations-only", action="store_true", help="Expect unmodified vLLM")
    parser.add_argument(
        "--check-metrics", action="store_true", help="Compare native histograms on an idle server"
    )
    args = parser.parse_args()
    if not __debug__:
        parser.error("Run without -O to enable assertions")
    if args.durations_only and args.engine != "vllm":
        parser.error("--durations-only is specific to vLLM")
    if args.check_metrics:
        before = histograms(args)
    cases = [
        generate(args.url, args.model, n, stream) for n in (1, 2, 8) for stream in (False, True)
    ]
    deadline = time.monotonic() + args.timeout
    while True:
        spans = read_spans(args.file, [trace for trace, _, _ in cases])
        if all(any(s["name"] == "inference_request" for _, s in group) for group in spans.values()):
            break
        if time.monotonic() > deadline:
            missing = [t for t, group in spans.items() if not group]
            if missing:
                raise TimeoutError(
                    f"No trace data for {missing}. Check OTLP export and W3C propagation."
                )
            break
        time.sleep(0.5)
    samples = [check(args, spans[t], parent, usage) for t, parent, usage in cases]
    if args.check_metrics:
        check_metrics(args, before, samples)


if __name__ == "__main__":
    main()
