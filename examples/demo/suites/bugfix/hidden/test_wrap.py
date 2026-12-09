from wrap import wrap
def short(): assert wrap("hi", 10) == ["hi"]
def basic(): assert wrap("the quick brown fox", 10) == ["the quick", "brown fox"]
def exact_width(): assert wrap("abcde fghij", 5) == ["abcde", "fghij"]
def long_word(): assert wrap("a supercalifragilistic word", 8) == ["a", "supercal", "ifragili", "stic", "word"]
def repeated_spaces(): assert wrap("a  b   c", 3) == ["a b", "c"]
CHECKS = [(f.__name__, f) for f in (short, basic, exact_width, long_word, repeated_spaces)]
