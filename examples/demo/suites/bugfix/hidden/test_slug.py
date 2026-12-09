from slug import slugify
def basic(): assert slugify("Hello World") == "hello-world"
def accents(): assert slugify("Crème Brûlée") == "creme-brulee"
def punctuation(): assert slugify("Q3: plan & budget!") == "q3-plan-budget"
def edges(): assert slugify("  --a--  ") == "a"
CHECKS = [(f.__name__, f) for f in (basic, accents, punctuation, edges)]
