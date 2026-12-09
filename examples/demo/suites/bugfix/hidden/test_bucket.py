from bucket import TokenBucket
def starts_full():
    b = TokenBucket(1, 3); assert all(b.take(0) for _ in range(3))
def rejects_when_empty():
    b = TokenBucket(1, 1); b.take(0); assert not b.take(0)
def refills():
    b = TokenBucket(2, 2); b.take(0); b.take(0); assert b.take(0.5)
def capped_at_capacity():
    b = TokenBucket(1, 2); assert sum(b.take(100) for _ in range(5)) == 2
CHECKS = [(f.__name__, f) for f in (starts_full, rejects_when_empty, refills, capped_at_capacity)]
