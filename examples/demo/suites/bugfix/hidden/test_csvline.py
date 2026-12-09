from csvline import split_csv
def plain(): assert split_csv("a,b,c") == ["a", "b", "c"]
def quoted_comma(): assert split_csv('a,"b,c",d') == ["a", "b,c", "d"]
def escaped_quote(): assert split_csv('"say ""hi""",x') == ['say "hi"', "x"]
def empty_fields(): assert split_csv("a,,c,") == ["a", "", "c", ""]
CHECKS = [(f.__name__, f) for f in (plain, quoted_comma, escaped_quote, empty_fields)]
