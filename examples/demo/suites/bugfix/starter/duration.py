UNITS = {"s": 1, "m": 60, "h": 3600, "d": 86400}
def parse_duration(s):
    return int(s[:-1]) * UNITS[s[-1]]
