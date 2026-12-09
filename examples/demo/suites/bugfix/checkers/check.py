import json, os, subprocess, sys, traceback
v = json.loads(sys.stdin.read())["vars"]
m = v["module"]
sys.path.insert(0, os.getcwd())
checks, lines = [], []
try:
    ns = {}
    exec(open(f"test_{m}.py", encoding="utf-8").read(), ns)
    for name, fn in ns["CHECKS"]:
        try:
            fn()
            ok, detail = True, ""
        except Exception as e:
            ok, detail = False, f"{type(e).__name__}: {e}"
        checks.append({"name": name, "pass": ok, **({"detail": detail} if detail else {})})
        lines.append(f"{name} {'PASS' if ok else 'FAIL'} {detail}".rstrip())
except Exception:
    lines.append(traceback.format_exc())
if "expected" in v:
    want = v["expected"].strip()
    try:
        r = subprocess.run([sys.executable, "-c", f"from {m} import *\n{v['probe']}"], capture_output=True, text=True, timeout=10)
        got = r.stdout.strip() if r.returncode == 0 else f"exit {r.returncode}: {(r.stderr.strip().splitlines() or [''])[-1]}"
    except subprocess.TimeoutExpired:
        got = "timed out"
    ok = got == want
    checks.append({"name": "expected_output", "pass": ok, **({} if ok else {"detail": f"probe printed {got!r}, want {want!r}"})})
    lines.append(f"expected_output {'PASS' if ok else 'FAIL'}")
open("report.txt", "w", encoding="utf-8", newline="").write("\n".join(lines) + "\n")
n = sum(c["pass"] for c in checks)
print(json.dumps({"pass": bool(checks) and n == len(checks), "checks": checks, "metrics": {"checks_passed": n}}))
