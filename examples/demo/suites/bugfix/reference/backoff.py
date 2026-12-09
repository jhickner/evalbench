def delays(attempts, base=0.5, cap=30.0):
    return [min(cap, base * 2 ** i) for i in range(max(0, attempts))]
