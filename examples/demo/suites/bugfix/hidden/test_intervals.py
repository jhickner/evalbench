from intervals import merge
def disjoint(): assert merge([(1, 2), (4, 5)]) == [(1, 2), (4, 5)]
def overlapping(): assert merge([(1, 3), (2, 6)]) == [(1, 6)]
def touching(): assert merge([(1, 2), (2, 3)]) == [(1, 3)]
def unsorted(): assert merge([(8, 9), (1, 4), (3, 5)]) == [(1, 5), (8, 9)]
def nested(): assert merge([(1, 10), (2, 3)]) == [(1, 10)]
CHECKS = [(f.__name__, f) for f in (disjoint, overlapping, touching, unsorted, nested)]
