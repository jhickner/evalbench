def delays(attempts, base=0.5, cap=30.0):
    return [base * 2 ** i for i in range(attempts)]
