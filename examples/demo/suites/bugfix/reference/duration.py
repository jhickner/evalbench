import re
UNITS = {"s": 1, "m": 60, "h": 3600, "d": 86400}
def parse_duration(s):
    parts = re.findall(r"(\d+)([smhd])", s)
    if not parts or "".join(n + u for n, u in parts) != s:
        raise ValueError(f"bad duration {s!r}")
    return sum(int(n) * UNITS[u] for n, u in parts)
