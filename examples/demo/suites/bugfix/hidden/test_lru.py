from lru import LRUCache
def put_get():
    c = LRUCache(2); c.put("a", 1); assert c.get("a") == 1
def evicts_oldest():
    c = LRUCache(2); c.put("a", 1); c.put("b", 2); c.put("c", 3); assert c.get("a") is None
def get_refreshes():
    c = LRUCache(2); c.put("a", 1); c.put("b", 2); c.get("a"); c.put("c", 3); assert c.get("a") == 1 and c.get("b") is None
def update_refreshes():
    c = LRUCache(2); c.put("a", 1); c.put("b", 2); c.put("a", 9); c.put("c", 3); assert c.get("a") == 9 and c.get("b") is None
def capacity_one():
    c = LRUCache(1); c.put("a", 1); c.put("b", 2); assert c.get("a") is None and c.get("b") == 2
CHECKS = [(f.__name__, f) for f in (put_get, evicts_oldest, get_refreshes, update_refreshes, capacity_one)]
