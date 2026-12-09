from paginate import paginate
xs = list(range(10))
def first_page(): assert paginate(xs, 1, 3) == [0, 1, 2]
def second_page(): assert paginate(xs, 2, 3) == [3, 4, 5]
def last_partial(): assert paginate(xs, 4, 3) == [9]
def past_end_empty(): assert paginate(xs, 5, 3) == []
def page_zero_raises():
    try: paginate(xs, 0, 3)
    except ValueError: return
    raise AssertionError("no ValueError for page 0")
CHECKS = [(f.__name__, f) for f in (first_page, second_page, last_partial, past_end_empty, page_zero_raises)]
