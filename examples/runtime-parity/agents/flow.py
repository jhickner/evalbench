import hashlib, json, os, random, re, sys, time

inp = json.loads(sys.stdin.read())
v = inp["vars"]
runtime = os.environ.get("AGENT_RUNTIME", "cli")
model = os.environ.get("MODEL", "claude-sonnet-5-5")
job = re.sub(r"-[^-]+$", "", os.path.basename(os.environ.get("EVALBENCH_JOB_DIR", "")))
rng = random.Random(hashlib.sha256(f"{job}|{runtime}".encode()).hexdigest())

types = ["driver", "firmware", "application", "platform", "hardware"]
right = rng.random() < 0.8
top = [v.get("cause_type") or rng.choice(types)] if right else []
top += [t for t in rng.sample(types, len(types)) if t not in top][: 3 - len(top)]
if not right and rng.random() < 0.5 and v.get("cause_type"):
    top[1] = v["cause_type"]
answer = {"cause_types": top, "cause": v["cause"], "cause_score": round(rng.uniform(0.7, 1.0) if rng.random() < 0.75 else rng.uniform(0.2, 0.7), 2),
          "team": v["team"] if rng.random() < 0.85 else "isv-support"}

trace, turns, calls, tid = [], 0, 0, 0
msg_n = 0


def emit(blocks, usage):
    global msg_n, turns
    msg_n += 1
    turns += 1
    mid = f"msg_{runtime}_{msg_n:03d}"
    if runtime == "api":
        trace.append({"type": "assistant", "message": {"id": mid, "type": "message", "role": "assistant", "model": model, "content": blocks,
                                                       "stop_reason": "tool_use" if any(b["type"] == "tool_use" for b in blocks) else "end_turn", "usage": usage}})
    else:
        for b in blocks:
            trace.append({"type": "assistant", "message": {"id": mid, "model": model, "content": [b], "usage": usage}})


def agent(name, steps, final):
    global tid, calls
    trace.append({"type": "system", "subtype": "init", "model": model, "agent": name, "agent_runtime": runtime,
                  "tools": ["mcp__gateway__jira_search", "mcp__gateway__kb_search", "mcp__gateway__kb_get", "StructuredOutput"]})
    n0, cost = turns, 0.0
    for tool, args, result in steps + [("StructuredOutput", final, "Structured output provided successfully")]:
        tid += 1
        calls += 1
        usage = {"input_tokens": rng.randint(40, 400), "cache_creation_input_tokens": rng.randint(0, 3000), "cache_read_input_tokens": rng.randint(2000, 12000),
                 "output_tokens": rng.randint(60, 500)}
        cost += (usage["input_tokens"] * 3 + usage["cache_creation_input_tokens"] * 3.75 + usage["cache_read_input_tokens"] * 0.3 + usage["output_tokens"] * 15) / 1e6
        blocks = [{"type": "text", "text": f"Checking {tool.split('__')[-1]}."}] if rng.random() < 0.5 else []
        emit(blocks + [{"type": "tool_use", "id": f"toolu_{tid:03d}", "name": tool, "input": args}], usage)
        trace.append({"type": "user", "message": {"role": "user", "content": [{"type": "tool_result", "tool_use_id": f"toolu_{tid:03d}",
                                                                                "content": [{"type": "text", "text": result}] if runtime == "api" else result}]}})
    trace.append({"type": "result", "subtype": "success", "is_error": False, "num_turns": turns - n0, "duration_ms": rng.randint(20000, 90000),
                  "total_cost_usd": round(cost, 5), "result": json.dumps(final), "structured_output": final})
    return cost


ticket = v["ticket"]
cost = agent("triage", [("mcp__gateway__jira_search", {"jql": f"key = {ticket}"}, f"{ticket}: {v['title']}"),
                        ("mcp__gateway__kb_search", {"query": v["title"], "kb": os.environ.get("KB", "")}, "3 matching articles")],
             {"team": answer["team"], "cause_types": top})
cost += agent("hypothesis", [("mcp__gateway__kb_search", {"query": v["cause"]}, "2 matching articles"),
                             ("mcp__gateway__kb_get", {"id": f"KB-{rng.randint(100, 999)}"}, f"Known issue: {v['cause']}")],
              answer)

time.sleep(rng.uniform(0.15, 0.4))
logd = os.environ["EVALBENCH_LOGDIR"]
with open(os.path.join(logd, "trace.jsonl"), "w", encoding="utf-8", newline="") as f:
    for t in trace:
        f.write(json.dumps(t) + "\n")
out = json.dumps(answer)
open("answer.json", "w", encoding="utf-8").write(out)
peak = rng.uniform(380, 560) if runtime == "cli" else rng.uniform(38, 70)
json.dump({"output": out, "trace": "trace.jsonl", "agent_runtime": runtime, "peak_rss_mb": round(peak, 1),
           "usage": {"in_tok": rng.randint(20000, 60000), "out_tok": rng.randint(1500, 4000), "cost_usd": round(cost, 5), "turns": turns,
                     "tool_calls": calls, "mcp_calls": calls - 2}},
          open(os.environ["EVALBENCH_RESULT"], "w"))
