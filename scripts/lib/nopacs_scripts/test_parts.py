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

import glob
import json
import math
import os
import re

TIMES = os.path.join(os.path.dirname(os.path.abspath(__file__)), "test_times.json")
SKIPS = os.path.join(os.path.dirname(os.path.abspath(__file__)), "test_skips.json")
MAKEFILE = os.path.join(os.path.dirname(os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))), "Makefile")

# Where the list sends a test that only needs tools a runner can be given, or
# a run without the race detector.
LEFT_OUT = "make test-left-out"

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


def read_events(lines):
    """What a "go test -json" run said: the end of each test by name (pass,
    fail or skip), the lines each printed, and the lines of no test, such as a
    package's own result or a compiler's error."""
    ends, said, rest = {}, {}, []
    for line in lines:
        try:
            event = json.loads(line)
            action = event["Action"]
        except (ValueError, KeyError, TypeError):
            rest.append(line)
            continue
        test = event.get("Test")
        if test and action in ("pass", "fail", "skip"):
            ends[test] = action
        elif action in ("output", "build-output"):
            (said.setdefault(test, []) if test else rest).append(event.get("Output", ""))
    return ends, said, rest


def text_of(ends, said, rest, whole):
    """What to print of a run: with whole every line, otherwise what "go test"
    prints without -v, the lines of the tests that did not pass and of no test.
    A test cut off by a timeout has no end, and is printed."""
    return "".join([l for t, ls in said.items() if whole or ends.get(t) not in ("pass", "skip") for l in ls] + rest)


def under(test, entry):
    """Whether an entry of the list, a test or a subtest, stands for a test:
    itself, or one below it."""
    return test == entry or test.startswith(entry + "/")


def entry_of(package, test, said, listed):
    """The group of the list that holds a skipped test, or None: by its name,
    or by its package and the words it printed, for a package whose tests run
    whole elsewhere with the service they ask for."""
    # Not go test's own lines: they hold the test's name, and one named for
    # Postgres may skip for another reason.
    reason = "".join(l for l in said.splitlines(True) if not l.lstrip().startswith(("=== ", "--- ")))
    for g in listed:
        if any(e.split(" ", 1)[0] == package and under(test, e.split(" ", 1)[1]) for e in g.get("tests", [])):
            return g
    for g in listed:
        if package in g.get("packages", []) and re.search(g["said"], reason):
            return g
    return None


def unlisted(package, ends, said, listed):
    """The tests a run skipped that are not on the list."""
    return ["%s %s was skipped and is not in test_skips.json" % (package, t) for t in sorted(ends)
            if ends[t] == "skip" and not entry_of(package, t, "".join(said.get(t, [])), listed)]


def left_out(listed):
    """The tests the list gives to the run of what the race tests leave out,
    by package."""
    by = {}
    for g in listed:
        if g["where"] == LEFT_OUT:
            for package, test in (e.split(" ", 1) for e in g["tests"]):
                by.setdefault(package, []).append(test)
    return by


def not_run(package, tests, ends, said, listed):
    """What a run of a package's left-out tests did not do: a test that did
    not pass, and a part of one skipped that the list does not send elsewhere."""
    wrong = ["%s %s did not run to its end: %s" % (package, t, ends.get(t, "there is no such test")) for t in tests if ends.get(t) != "pass"]
    for t in sorted(ends):
        if ends[t] == "skip" and t not in tests:
            g = entry_of(package, t, "".join(said.get(t, [])), [g for g in listed if g["where"] != LEFT_OUT])
            if not g:
                wrong.append("%s %s was skipped" % (package, t))
    return wrong


def skips():
    with open(SKIPS, encoding="utf-8") as f:
        return json.load(f)


def patterns(target, makefile, read):
    """What a make target gives go test to run: the -run patterns of its
    recipe and of the scripts it names, their variables put in. read returns
    the text of a file, or of every file a pattern with a star matches."""
    values = dict(re.findall(r"^([A-Z_0-9]+) *[:?]?= *((?:.*\\\n)*.*)$", makefile, re.M))
    recipe = "\n".join(re.findall(r"^(?:[a-z0-9-]+ )*%s(?: [a-z0-9 -]+)?:(?![=]).*\n((?:(?:\t.*|#.*)\n)+)" % re.escape(target), makefile, re.M))
    recipe += "".join(read(f) for f in sorted(set(re.findall(r"scripts/[\w/.-]+\.(?:py|sh)", recipe))))

    def put_in(m):
        names = re.fullmatch(r"(.*)\$\(shell sed .*?((?:internal/\S+\.go ?)+)\|.*\)", values.get(m.group(1), ""))
        if not names:
            return values.get(m.group(1), "")
        return names.group(1) + "|".join(names_in([read(f) for f in names.group(2).split()]))
    recipe = re.sub(r"\$\((\w+)\)", put_in, recipe)
    return [a or b or c for a, b, c in re.findall(r"""-run[= ]+(?:'([^']*)'|"([^"]*)"|(\S+))""", recipe.replace("$$", "$"))]


def runs(test, given):
    """Whether one of the patterns runs a test, by its top name."""
    for p in given:
        try:
            if p.strip("^$") and re.search(p.split("/")[0], test.split("/")[0]):
                return True
        except re.error:
            if test.split("/")[0] in p:
                return True
    return False


def list_faults(listed, makefile, read):
    """What is wrong with the list itself: a group without its reason or its
    place, a test named twice, a make target that is not there or whose
    recipe does not run a test the list says it does, and a package said to
    run whole on Postgres that make test-postgres-packages leaves out."""
    whole = {(p, g["where"]) for g in listed for p in g.get("packages", [])}
    wrong, seen = [], set()
    targets = set(re.findall(r"^([a-z0-9-]+)(?: [a-z0-9 -]+)?:", makefile, re.M)) | {n for m in re.findall(r"^([a-z0-9 -]+):", makefile, re.M) for n in m.split()}
    for g in listed:
        if not g.get("why") or not g.get("where") or not (g.get("tests") or (g.get("packages") and g.get("said"))):
            wrong.append("a group with no reason, place or tests: %r" % g)
            continue
        wrong += ["no make target %s" % t for t in re.findall(r"make ([a-z0-9-]+)", g["where"]) if t not in targets]
        for t in re.findall(r"^make ([a-z0-9-]+)$", g["where"]) if g["where"] != LEFT_OUT else []:
            given = patterns(t, makefile, read)
            wrong += ["make %s does not run %s" % (t, e) for e in g.get("tests", [])
                      if (e.split(" ")[0], g["where"]) not in whole and not runs(e.split(" ")[1], given)]
        wrong += ["%s is named twice" % e for e in g.get("tests", []) if e in seen]
        seen.update(g.get("tests", []))
        if g["where"] == "make test-postgres-packages" and "packages" in g:
            named = re.search(r"^POSTGRES_PACKAGES = ((?:.*\\\n)*.*)$", makefile, re.M)
            packages = {p[2:] for p in re.findall(r"\./\S+", named.group(1))} if named else set()
            wrong += ["make test-postgres-packages does not run %s" % p for p in g["packages"] if p not in packages]
    return wrong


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
    said = ['{"Action":"output","Test":"TestA","Output":"a\\n"}', '{"Action":"pass","Test":"TestA"}',
            '{"Action":"output","Test":"TestB","Output":"no tool\\n"}', '{"Action":"skip","Test":"TestB"}',
            '{"Action":"skip","Test":"TestC/x"}', '{"Action":"pass","Test":"TestC"}', '{"Action":"pass","Test":"TestD"}',
            '{"Action":"output","Test":"TestHung","Output":"stuck\\n"}', '{"Action":"build-output","Output":"p.go:1\\n"}', "not json\n"]
    ends, printed, rest = read_events(said)
    if text_of(ends, printed, rest, False) != "stuck\np.go:1\nnot json\n" or "no tool" not in text_of(ends, printed, rest, True):
        wrong.append("text_of")
    listed = [{"where": "x", "tests": ["p TestC", "q TestB"]}, {"where": LEFT_OUT, "tests": ["p TestB", "p TestD", "p TestGone"]}]
    if unlisted("p", ends, printed, listed[:1]) != ["p TestB was skipped and is not in test_skips.json"] or unlisted("p", ends, printed, listed):
        wrong.append("unlisted")
    for words, want in (("no t[o]+l", 0), ("no Postgres", 1)):
        if len(unlisted("p", ends, printed, [{"packages": ["p"], "said": words}, listed[0]])) != want:
            wrong.append("unlisted, by package and words")
    if left_out(listed) != {"p": ["TestB", "TestD", "TestGone"]}:
        wrong.append("left_out")
    if not_run("p", ["TestB", "TestD", "TestGone"], ends, printed, listed) != ["p TestB did not run to its end: skip", "p TestGone did not run to its end: there is no such test"]:
        wrong.append("not_run")
    if not_run("p", ["TestD"], ends, printed, []) != ["p TestB was skipped", "p TestC/x was skipped"]:
        wrong.append("not_run, a part skipped")
    made = "POSTGRES_PACKAGES = ./a \\\n\t./b\ntest-postgres-packages:\n"
    bad = [{"why": "", "where": "x", "tests": ["p T"]}, {"why": "w", "where": "make gone", "tests": ["p T", "p T"]},
           {"why": "w", "where": "make test-postgres-packages", "packages": ["a", "b", "c"], "said": "s"}]
    if len(list_faults(bad, made, str)) != 5 or list_faults(bad[2:], made, str) != ["make test-postgres-packages does not run c"]:
        wrong.append("list_faults: %r" % list_faults(bad, made, str))
    made = "NAMES = TestA|TestB\ncheck-x:\n\t@true\n\tgo test -run '^($(NAMES))$$' ./p\ncheck-y: check-x\n\tgo test -run '^TestScale' ./p\n"
    named = [{"why": "w", "where": "make check-x", "tests": ["p TestA", "p TestGone"]}, {"why": "w", "where": "make check-y", "tests": ["p TestScaleOne", "p TestB"]}]
    if list_faults(named, made, str) != ["make check-x does not run p TestGone", "make check-y does not run p TestB"]:
        wrong.append("list_faults, a target that runs another name: %r" % list_faults(named, made, str))
    if unlisted("p", {"TestOnPostgres": "skip"}, {"TestOnPostgres": ["=== RUN   TestOnPostgres\n", "    a_test.go:1: no tool\n", "--- SKIP: TestOnPostgres (0.00s)\n"]},
                [{"packages": ["p"], "said": "Postgres"}]) != ["p TestOnPostgres was skipped and is not in test_skips.json"]:
        wrong.append("unlisted, a test whose name holds the words")
    root = os.path.dirname(MAKEFILE)

    def read(name):
        text = []
        for path in sorted(glob.glob(os.path.join(root, name))):
            with open(path, encoding="utf-8") as f:
                text.append(f.read())
        return "\n".join(text)
    return wrong + list_faults(skips(), read("Makefile"), read)
