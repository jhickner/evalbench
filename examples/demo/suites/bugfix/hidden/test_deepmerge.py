from deepmerge import merge
def flat(): assert merge({"a": 1}, {"b": 2}) == {"a": 1, "b": 2}
def nested(): assert merge({"db": {"host": "x", "port": 1}}, {"db": {"port": 2}}) == {"db": {"host": "x", "port": 2}}
def scalar_replaces_dict(): assert merge({"a": {"b": 1}}, {"a": 3}) == {"a": 3}
def lists_replaced(): assert merge({"a": [1, 2]}, {"a": [3]}) == {"a": [3]}
def no_mutation():
    a = {"db": {"port": 1}}; merge(a, {"db": {"port": 2}}); assert a == {"db": {"port": 1}}
CHECKS = [(f.__name__, f) for f in (flat, nested, scalar_replaces_dict, lists_replaced, no_mutation)]
