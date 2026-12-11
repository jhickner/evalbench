import json, sys

inp = json.loads(sys.stdin.read())
v = inp["vars"]
try:
    a = json.loads(inp["output"])
except ValueError:
    a = {}
m = {"team": float(a.get("team") == v["team"]), "specific_cause": float(a.get("cause_score", 0) >= 0.75)}
if v.get("cause_type"):
    top = a.get("cause_types") or []
    m["cause_type"] = float(bool(top) and top[0] == v["cause_type"])
    m["cause_type_top3"] = float(v["cause_type"] in top[:3])
ok = m["team"] == 1 and m["specific_cause"] == 1
print(json.dumps({"pass": ok, "score": sum(m.values()) / len(m), "metrics": m,
                  "checks": [{"name": k, "pass": x == 1} for k, x in sorted(m.items())]}))
