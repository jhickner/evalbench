from roman import to_roman
def simple(): assert to_roman(8) == "VIII"
def four(): assert to_roman(4) == "IV"
def nine(): assert to_roman(9) == "IX"
def year_1994(): assert to_roman(1994) == "MCMXCIV"
def zero_raises():
    try: to_roman(0)
    except ValueError: return
    raise AssertionError("no ValueError for 0")
CHECKS = [(f.__name__, f) for f in (simple, four, nine, year_1994, zero_raises)]
