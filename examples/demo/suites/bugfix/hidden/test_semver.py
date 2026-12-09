from semver import compare
def equal(): assert compare("1.2.3", "1.2.3") == 0
def patch(): assert compare("1.2.4", "1.2.3") == 1
def two_digit_minor(): assert compare("1.10.0", "1.9.0") == 1
def major(): assert compare("2.0.0", "10.0.0") == -1
def prerelease_lower(): assert compare("1.0.0-rc.1", "1.0.0") == -1
CHECKS = [(f.__name__, f) for f in (equal, patch, two_digit_minor, major, prerelease_lower)]
