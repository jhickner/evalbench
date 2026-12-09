import json, sys

inp = json.loads(sys.stdin.read())
out = " ".join(inp["output"].lower().split())
want = [" ".join(l.lower().split()) for l in inp["vars"]["expected"].splitlines() if l.strip()]
missing = [w for w in want if w not in out]
print(json.dumps({"pass": not missing, "score": 1 - len(missing) / len(want), "detail": "\n".join("missing: " + m for m in missing)}))
