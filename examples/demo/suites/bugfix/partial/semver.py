def compare(a, b):
    ka = tuple(int(x) for x in a.split("-")[0].split("."))
    kb = tuple(int(x) for x in b.split("-")[0].split("."))
    return (ka > kb) - (ka < kb)
