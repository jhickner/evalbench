def _key(v):
    core, _, pre = v.partition("-")
    nums = tuple(int(x) for x in core.split("."))
    return nums, (0, pre) if pre else (1, "")
def compare(a, b):
    ka, kb = _key(a), _key(b)
    return (ka > kb) - (ka < kb)
