from duration import parse_duration
def seconds(): assert parse_duration("45s") == 45
def minutes(): assert parse_duration("5m") == 300
def combined(): assert parse_duration("1h30m") == 5400
def days_and_hours(): assert parse_duration("2d4h") == 187200
def invalid_raises():
    try: parse_duration("ten minutes")
    except ValueError: return
    raise AssertionError("no ValueError")
CHECKS = [(f.__name__, f) for f in (seconds, minutes, combined, days_and_hours, invalid_raises)]
