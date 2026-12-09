import re
UNITS = {"s": 1, "m": 60, "h": 3600, "d": 86400}
def parse_duration(s):
    return sum(int(n) * UNITS[u] for n, u in re.findall(r"(\d+)([smhd])", s))
