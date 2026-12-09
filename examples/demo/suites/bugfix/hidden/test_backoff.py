from backoff import delays
def first_is_base(): assert delays(1) == [0.5]
def doubles(): assert delays(4, 1) == [1, 2, 4, 8]
def capped(): assert delays(8, 1, 10) == [1, 2, 4, 8, 10, 10, 10, 10]
def negative_attempts(): assert delays(-1) == []
CHECKS = [(f.__name__, f) for f in (first_is_base, doubles, capped, negative_attempts)]
