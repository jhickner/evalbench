class TokenBucket:
    def __init__(self, rate, capacity, now=0.0):
        self.rate, self.capacity = rate, capacity
        self.tokens, self.last = capacity, now

    def take(self, now, n=1):
        if self.tokens < self.capacity:
            self.tokens += (now - self.last) * self.rate
        self.last = now
        if self.tokens >= n:
            self.tokens -= n
            return True
        return False
