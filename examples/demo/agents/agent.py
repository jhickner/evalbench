import difflib, hashlib, json, os, random, re, subprocess, sys, time

size = sys.argv[1]
inp = json.loads(sys.stdin.read())
suite = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "suites", "bugfix")
os.chdir(inp.get("workdir") or os.getcwd())
v = inp["vars"]
if "question" in v:
    lines = v.get("expected", "").splitlines()
    if size == "small" and len(lines) > 1:
        lines = lines[::2]
    answer = "\n".join(lines)
    print(json.dumps({"output": f"Answer:\n{answer}" if len(lines) > 1 else f"The answer is {answer}.",
                      "usage": {"in_tok": 120, "out_tok": 8 * len(lines), "cost_usd": 0.0004 if size == "large" else 0.0001, "turns": 1}}))
    sys.exit(0)
m, case = v["module"], inp["case_id"]
tests_first = "failing check" in (inp.get("system") or "")
repo_map = bool((inp.get("context") or "").strip())
job = re.sub(r"-\d+$", "", os.path.basename(os.environ.get("EVALBENCH_JOB_DIR", "")))
seed = hashlib.sha256(f"{job}|{os.environ.get('EVALBENCH_RUN_ID')}".encode()).hexdigest()
rng = random.Random(seed)

skill = {"paginate": 0.97, "backoff": 0.95, "roman": 0.93, "semver": 0.8, "slug": 0.85, "csvline": 0.72, "intervals": 0.78,
         "deepmerge": 0.88, "duration": 0.7, "lru": 0.55, "wrap": 0.45, "bucket": 0.6}[case]
p = skill if size == "large" else skill ** 3
if tests_first:
    p += (1 - p) * (0.55 if size == "large" else 0.35)
if repo_map:
    p += (1 - p) * 0.3
ok = rng.random() < p

calls, trace, turns = [], [], 0
model = "demo-large" if size == "large" else "demo-small"
tid = 0


def msg(content):
    global turns
    turns += 1
    trace.append({"type": "assistant", "message": {"id": f"msg_{turns}", "model": model, "content": content,
                                                   "usage": {"input_tokens": rng.randint(900, 4000), "output_tokens": rng.randint(20, 400)}}})


def tool(name, args, result, error=False, text=None):
    global tid
    tid += 1
    content = ([{"type": "text", "text": text}] if text else []) + [{"type": "tool_use", "id": f"toolu_{tid}", "name": name, "input": args}]
    msg(content)
    trace.append({"type": "user", "message": {"role": "user", "content": [{"type": "tool_result", "tool_use_id": f"toolu_{tid}", "content": result, "is_error": error}]}})
    calls.append(name)


def sh(cmd):
    if os.name == "nt":
        cmd = cmd.replace("python3", f'"{sys.executable}"', 1)
    r = subprocess.run(cmd, shell=True, capture_output=True, text=True, timeout=20)
    out = (r.stdout + r.stderr).strip()
    return out[-1200:], r.returncode != 0


trace.append({"type": "system", "subtype": "init", "model": model, "tools": ["Bash", "Read", "Edit", "Write", "Glob", "Grep"]})
src = open(f"{m}.py", encoding="utf-8").read()
tool("Read", {"file_path": f"{m}.py"}, src, text=f"I'll read {m}.py and reproduce the bug first.")
probe = f"python3 -c \"from {m} import *; {v['probe']}\""
if tests_first:
    check = f"from {m} import *\n{v['probe']}\n"
    tool("Write", {"file_path": "check_bug.py", "content": check}, "File created successfully at: check_bug.py",
         text="Writing a quick check for the case in the spec.")
    open("check_bug.py", "w", encoding="utf-8", newline="").write(check)
    out, err = sh("python3 check_bug.py")
    tool("Bash", {"command": "python3 check_bug.py", "description": "Run the bug check"}, out or "(no output)", err)
else:
    out, err = sh(probe)
    tool("Bash", {"command": probe, "description": "Reproduce"}, out or "(no output)", err)

fix = None
if ok:
    fix = open(os.path.join(suite, "reference", f"{m}.py"), encoding="utf-8").read()
elif rng.random() < 0.7 and os.path.exists(os.path.join(suite, "partial", f"{m}.py")):
    fix = open(os.path.join(suite, "partial", f"{m}.py"), encoding="utf-8").read()

if fix:
    a, b = src.splitlines(keepends=True), fix.splitlines(keepends=True)
    ops = [o for o in difflib.SequenceMatcher(None, a, b).get_opcodes() if o[0] != "equal"]
    i1, i2, j1, j2 = ops[0][1], ops[-1][2], ops[0][3], ops[-1][4]
    old, new = "".join(a[i1:i2]), "".join(b[j1:j2])
    if old:
        tool("Edit", {"file_path": f"{m}.py", "old_string": old, "new_string": new}, f"The file {m}.py has been updated.",
             text="Found it. Applying the fix.")
    else:
        tool("Write", {"file_path": f"{m}.py", "content": fix}, f"The file {m}.py has been updated.", text="Rewriting the module.")
    open(f"{m}.py", "w", encoding="utf-8", newline="").write(fix)
    out, err = sh("python3 check_bug.py" if tests_first else probe)
    tool("Bash", {"command": "python3 check_bug.py" if tests_first else probe, "description": "Verify the fix"}, out or "(no output)", err)
    summary = f"Fixed {v['function']} in {m}.py so it matches the spec: {v['spec'].split(';')[0].rstrip('.')}."
else:
    tool("Grep", {"pattern": v["function"], "path": "."}, f"./{m}.py:1:{src.splitlines()[0]}", text="Checking for other call sites.")
    summary = f"{m}.py already behaves as described for the spec example; no change was needed."
if tests_first and os.path.exists("check_bug.py"):
    os.remove("check_bug.py")
msg([{"type": "text", "text": summary}])

diff = {"easy": 1.0, "medium": 1.35, "hard": 1.8}
d = "easy" if skill > 0.9 else "medium" if skill > 0.65 else "hard"
cost = (0.045 if size == "large" else 0.009) * diff[d] * (1.3 if tests_first else 1) * (1.35 if repo_map else 1) * rng.uniform(0.7, 1.4)
time.sleep((0.9 if size == "large" else 0.45) * diff[d] * (1.25 if tests_first else 1) * rng.uniform(0.7, 1.3))
in_tok = int(cost / (3e-6 if size == "large" else 8e-7) * 0.8)
out_tok = int(in_tok * rng.uniform(0.02, 0.05))
trace.append({"type": "result", "subtype": "success", "is_error": False, "num_turns": turns, "total_cost_usd": round(cost, 4), "result": summary,
              "usage": {"input_tokens": in_tok, "output_tokens": out_tok}})
logd = os.environ["EVALBENCH_LOGDIR"]
with open(os.path.join(logd, "trace.jsonl"), "w", encoding="utf-8", newline="") as f:
    for t in trace:
        f.write(json.dumps(t) + "\n")
json.dump({"output": summary, "trace": "trace.jsonl",
           "usage": {"in_tok": in_tok, "out_tok": out_tok, "cost_usd": round(cost, 5), "turns": turns, "tool_calls": len(calls)}},
          open(os.environ["EVALBENCH_RESULT"], "w"))
