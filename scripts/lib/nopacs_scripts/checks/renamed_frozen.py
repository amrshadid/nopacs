# SPDX-License-Identifier: Apache-2.0
"""Fail when the contract's lists of exceptions grow after a stable release.

api/renamed.txt and api/renamed-methods.txt tell `make proto-breaking` to read
the base's old names as new ones, which is how the contract's words were
cleaned up before its first stable release. From the first stable release a
rename is a breaking change and becomes a new major version, so a line added
to either list would let one through. This check compares each list with the
one in the last stable release tag and fails on a line the tag does not have.

It does nothing, and says so, while VERSION is below 1.0.0, and while no
stable release tag exists yet: the release pull request that makes the first
one (and a pre-release of 1.0.0 before it) still holds the cleanup's lines. A
pre-release after the first stable one, such as 1.1.0-rc.1, is checked: it
may not rename what 1.0.0 published.

api/marked-reads.txt is not frozen: a line there gives a published method the
mark of a read (idempotency_level NO_SIDE_EFFECTS), which changes no message
and no path, so a client made before it keeps working, and more may be marked
after a stable release.

Usage: renamed-frozen.py [--root DIR] [--tag TAG]
       renamed-frozen.py --self-test
--tag names the release to compare with, in place of the newest stable tag
(a name of the form vMAJOR.MINOR.PATCH with no pre-release part). Prints one
line for each added line; exit status 1 when there is one. Standard library
and git only.
"""

import os
import re
import subprocess
import tempfile

from nopacs_scripts.report import failing

fail = failing("renamed-frozen: ")

LISTS = ("api/renamed.txt", "api/renamed-methods.txt")

# MAJOR.MINOR.PATCH with an optional pre-release part (semver 2.0.0 2 and 9).
SEMVER = re.compile(r"^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$")


def parse(version):
    """Returns (major, minor, patch, pre) for a version text such as 1.0.0 or
    v1.2.3-rc.1 (pre is "" for a release), or None when it is not one."""
    m = SEMVER.match(version.strip())
    if not m:
        return None
    return int(m.group(1)), int(m.group(2)), int(m.group(3)), m.group(4) or ""


def is_stable(version):
    """Whether version is 1.0.0 or above, a pre-release of a later version
    included: the version from which the contract's names may not be
    rewritten once a stable release exists (check skips while none does)."""
    p = parse(version)
    return p is not None and p[0] >= 1


def sort_key(tag):
    """Orders release tags by their number; only releases (no pre-release
    part) are compared."""
    p = parse(tag)
    return p[:3]


def lines_of(text):
    """The lines of a list that count: no blank line and no comment, each
    stripped, in the order written."""
    out = []
    for line in text.splitlines():
        line = line.strip()
        if line and not line.startswith("#"):
            out.append(line)
    return out


def added(head_text, base_text):
    """The lines head_text has that base_text does not."""
    have = set(lines_of(base_text))
    return [line for line in lines_of(head_text) if line not in have]


def git(root, *args):
    """Runs git in root; returns (status, output)."""
    out = subprocess.run(["git", "-C", root, *args], capture_output=True, text=True, timeout=60)
    return out.returncode, out.stdout


def last_release_tag(root):
    """The newest tag vMAJOR.MINOR.PATCH with no pre-release part, or ""."""
    status, out = git(root, "tag", "--list", "v[0-9]*")
    if status != 0:
        fail("git cannot list the tags in " + root)
    releases = [t for t in out.split() if parse(t) is not None and parse(t)[3] == ""]
    return max(releases, key=sort_key) if releases else ""


def check(root, tag=""):
    """Returns (messages, lines): what to print when nothing is to be checked,
    and the lines added since the release, each as "path: line"."""
    try:
        with open(os.path.join(root, "VERSION"), encoding="utf-8") as f:
            version = f.read().strip()
    except OSError as e:
        fail("cannot read VERSION: %s" % e)
    if not is_stable(version):
        return ["renamed-frozen: skipped, VERSION %s is below 1.0.0" % version], []
    tag = tag or last_release_tag(root)
    if not tag:
        return ["renamed-frozen: skipped, no stable release tag exists yet"], []
    found = []
    for path in LISTS:
        status, base = git(root, "show", "%s:%s" % (tag, path))
        if status != 0:
            base = ""  # A list the release did not have: every line of it is new.
        try:
            with open(os.path.join(root, path), encoding="utf-8") as f:
                head = f.read()
        except FileNotFoundError:
            continue
        found += ["%s: %s" % (path, line) for line in added(head, base)]
    return ["renamed-frozen: compared with %s" % tag], found


def self_test():
    """Tries the check on a git repository of its own with a release tag;
    returns the exit status."""
    assert parse("1.0.0") == (1, 0, 0, "") and parse("v1.2.3-rc.1") == (1, 2, 3, "rc.1") and parse("x") is None
    assert is_stable("1.0.0") and is_stable("2.3.4") and is_stable("1.1.0-rc.1") and not is_stable("0.9.0") and not is_stable("0.1.0-rc.2")
    assert added("# c\na b\nc d\n", "a b\n") == ["c d"] and added("a b\n", "a b\nc d\n") == []
    with tempfile.TemporaryDirectory() as root:
        os.makedirs(os.path.join(root, "api"))

        def write(path, text):
            with open(os.path.join(root, path), "w", encoding="utf-8") as f:
                f.write(text)

        def run(*args):
            subprocess.run(["git", "-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com", *args],
                           check=True, capture_output=True)

        run("init", "-q")
        write("api/renamed-methods.txt", "# kept\nnopacs.v1.A.Old nopacs.v1.A.New\n")
        write("api/renamed.txt", "")
        write("VERSION", "1.0.0\n")
        run("add", ".")
        run("commit", "-q", "-m", "release")
        run("tag", "v1.0.0")
        run("tag", "v1.1.0-rc.1")
        if last_release_tag(root) != "v1.0.0":
            return fail_test("the newest stable tag is not v1.0.0")
        messages, found = check(root)
        if found:
            return fail_test("a list equal to the release's was reported: %s" % found)
        write("api/renamed-methods.txt", "# kept\nnopacs.v1.A.Old nopacs.v1.A.New\nnopacs.v1.B.Old nopacs.v1.B.New\n")
        write("VERSION", "1.1.0\n")
        messages, found = check(root)
        if found != ["api/renamed-methods.txt: nopacs.v1.B.Old nopacs.v1.B.New"]:
            return fail_test("an added line was not found: %s" % found)
        # A pre-release after the stable one may not rename what it published.
        write("VERSION", "1.1.0-rc.1\n")
        messages, found = check(root)
        if found != ["api/renamed-methods.txt: nopacs.v1.B.Old nopacs.v1.B.New"]:
            return fail_test("a pre-release after the stable release was not checked: %s %s" % (messages, found))
        # Below 1.0.0 nothing is frozen yet.
        write("VERSION", "0.9.0\n")
        messages, found = check(root)
        if found or "skipped" not in messages[0]:
            return fail_test("a version below 1.0.0 was checked: %s %s" % (messages, found))
    print("renamed-frozen: self-test passed")
    return 0


def fail_test(reason):
    """Reports a failed step of the self-test and returns the failing status."""
    print("renamed-frozen: self-test failed: " + reason)
    return 1


def main(argv):
    """Runs the check (or its self-test); returns the exit status."""
    if argv and argv[0] == "--self-test":
        return self_test()
    root, tag = ".", ""
    args = list(argv)
    while args:
        flag = args.pop(0)
        if flag in ("--root", "--tag") and args:
            value = args.pop(0)
            if flag == "--root":
                root = value
            else:
                tag = value
        else:
            fail("unknown argument %s; usage: renamed-frozen.py [--root DIR] [--tag TAG] | --self-test" % flag)
    messages, found = check(root, tag)
    for line in messages:
        print(line)
    for line in found:
        print("%s (added since the release; a rename after 1.0.0 is a new major version)" % line)
    return 1 if found else 0
