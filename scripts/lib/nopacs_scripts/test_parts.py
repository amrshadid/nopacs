# SPDX-License-Identifier: Apache-2.0
"""How the Go tests are dealt to machines that run side by side. Plain
functions: arguments in, data out.

A package that takes long is cut into parts by its tests, the rest are kept
whole, and all of them are dealt, the longest first, each to the machine with
the least so far. The times are measured ones (test_times.json) and only
decide who runs what: a package or a test they do not name is run all the
same, since the last part of a package is told what to leave out, not what to
run. A test's time counts that of its subtests: go gives a test whose subtests
run side by side next to none of its own.
"""

import json
import math
import os
import re

TIMES = os.path.join(os.path.dirname(os.path.abspath(__file__)), "test_times.json")

# The seconds of a part to aim at, and what is guessed for a package and a
# test with no time of its own.
PART = 480
UNKNOWN_PACKAGE = 20.0
UNKNOWN_TEST = 0.3


def times(kind):
    """The measured times for a kind of run: packages, tests, groups."""
    with open(TIMES, encoding="utf-8") as f:
        t = json.load(f)
    return t[kind], t["tests"], t["groups"]


def deal(weights, n):
    """The names of weights in n lists of about the same weight, the heaviest
    dealt first; the same input gives the same lists on every machine."""
    lists, load = [[] for _ in range(n)], [0.0] * n
    for name in sorted(weights, key=lambda k: (-weights[k], k)):
        i = min(range(n), key=lambda i: (load[i], i))
        lists[i].append(name)
        load[i] += weights[name]
    return lists


def one_of(names):
    return "^(" + "|".join(sorted(names)) + ")$"


def cut(package, seconds, names, test_times, groups):
    """The parts of a package: (label, seconds, go test arguments). names are
    its tests, read from its sources; groups maps a test made of independent
    subtests to their seconds, and such a test is cut by them."""
    known = {n: test_times.get(n, UNKNOWN_TEST) for n in names if n not in groups}
    grouped = {t: sum(g.values()) for t, g in groups.items() if t in names}
    total = sum(known.values()) + sum(grouped.values())
    scale = seconds / total if total else 0
    parts = []
    share = sum(known.values()) * scale
    count = max(1, min(len(known), math.ceil(share / PART)))
    lists = [l for l in deal(known, count) if l]
    for i, own in enumerate(lists):
        weight = sum(known[n] for n in own) * scale
        if i < len(lists) - 1:
            args = ["-run", one_of(own)]
        else:
            others = [n for l in lists[:-1] for n in l] + list(grouped)
            args = ["-skip", one_of(others)] if others else []
        parts.append(("%s %d/%d" % (package, i + 1, len(lists)), weight, args))
    for test in sorted(grouped):
        weights = groups[test]
        lists = [l for l in deal(weights, max(1, min(len(weights), math.ceil(grouped[test] * scale / PART)))) if l]
        for i, own in enumerate(lists):
            args = ["-run", one_of([test]) + "/" + one_of(own)]
            if i == len(lists) - 1:
                args = ["-run", one_of([test])]
                others = [n for l in lists[:-1] for n in l]
                if others:
                    args += ["-skip", one_of([test]) + "/" + one_of(others)]
            parts.append(("%s %s %d/%d" % (package, test, i + 1, len(lists)), sum(weights[n] for n in own) * scale, args))
    return parts


def plan(packages, names_of, kind_times, machines):
    """What each machine runs: machines lists of (label, seconds, package,
    arguments). names_of gives the tests of a package that is cut."""
    package_times, tests, groups = kind_times
    parts = {}
    for p in packages:
        seconds = package_times.get(p, UNKNOWN_PACKAGE)
        if seconds <= PART * 1.25:
            parts[p] = (seconds, p, [])
            continue
        for label, weight, args in cut(p, seconds, names_of(p), tests.get(p, {}), groups.get(p, {})):
            parts[label] = (weight, p, args)
    return [[(label,) + parts[label] for label in own] for own in deal({k: v[0] for k, v in parts.items()}, machines)]


def names_in(sources):
    """The tests, examples and fuzz targets the texts of test files declare."""
    return sorted({m for s in sources for m in re.findall(r"^func ((?:Test|Example|Fuzz)\w*)\(", s, re.M)} - {"TestMain"})


def matches(args, path):
    """Whether go test runs the test or subtest at path (names from the top)
    with these arguments: a pattern is cut at its slashes, each piece is for
    one level, and a test above the pattern's last level is entered."""
    given = dict(zip(args[::2], args[1::2]))
    run, skip = given.get("-run", "").split("/"), given.get("-skip", "").split("/")
    ran = all(re.search(p, n) for p, n in zip(run, path))
    skipped = bool(given.get("-skip")) and len(path) >= len(skip) and all(re.search(p, n) for p, n in zip(skip, path))
    return ran and not skipped


def self_test():
    """Returns the cases that do not answer as expected (none when sound)."""
    wrong = []
    names = ["Test%d" % i for i in range(40)] + ["TestBig", "ExampleX", "FuzzY"]
    groups = {"TestBig": {"A": 900.0, "B": 500.0, "C": 200.0}}
    # Two the times and the sources do not know: they must run once too.
    paths = [(n,) for n in names if n != "TestBig"] + [("TestNew",)]
    paths += [("TestBig", g) for g in ("A", "B", "C", "New")]
    for seconds in (100, 1000, 5000, 20000):
        kind = ({"p": seconds, "q": 5}, {"p": {"Test1": 50.0, "Test2": 9.0}}, {"p": groups})
        for machines in (1, 4, 12):
            made = plan(["p", "q", "r"], lambda p: names, kind, machines)
            units = [u for own in made for u in own]
            for path in paths:
                ran = [u[0] for u in units if u[2] == "p" and matches(u[3], path)]
                if len(ran) != 1:
                    wrong.append("%s with %d s on %d machines runs in %r" % ("/".join(path), seconds, machines, ran))
            if sorted(u[2] for u in units if u[2] != "p") != ["q", "r"] or len(made) != machines:
                wrong.append("the whole packages with %d s on %d machines: %r" % (seconds, machines, units))
    if names_in(["func TestA(t *testing.T) {\n", "func TestMain(m *testing.M) {\nfunc FuzzB(f *testing.F) {\nfunc helper() {\n"]) != ["FuzzB", "TestA"]:
        wrong.append("names_in")
    return wrong
