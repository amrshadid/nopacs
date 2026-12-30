#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Run one machine's part of the Go tests (lib/nopacs_scripts/test_parts.py).

  go list ./... | test-parts.py --machine 3 --of 12 --times race -- -race -timeout 40m
      runs that machine's packages and parts, --at-once of them at a time,
      with "go test -count=1" and the arguments given after --
  ... --plan
      prints what each machine would run and for how long, and runs nothing
  ... --skips
      also fails on a test that was skipped and is not in test_skips.json,
      which says why each is and where it runs
  test-parts.py --left-out --at-once 3 -- -timeout 20m
      runs the tests that list gives to "make test-left-out", and fails when
      one of them, or a part of one, did not run
  test-parts.py --self-test
"""

import argparse
import concurrent.futures
import json
import os
import subprocess
import sys
import threading
import time

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
sys.path.insert(0, os.path.join(ROOT, "scripts", "lib"))
from nopacs_scripts import test_parts as parts  # noqa: E402


def main():
    given = sys.argv[1:]
    own, extra = (given[:given.index("--")], given[given.index("--") + 1:]) if "--" in given else (given, [])
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--go", default="go")
    ap.add_argument("--machine", type=int, default=1)
    ap.add_argument("--of", type=int, default=1)
    ap.add_argument("--times", choices=("race", "windows", "macos"), default="race")
    ap.add_argument("--at-once", type=int, default=2)
    ap.add_argument("--skips", action="store_true")
    ap.add_argument("--left-out", action="store_true")
    ap.add_argument("--plan", action="store_true")
    ap.add_argument("--self-test", action="store_true")
    a = ap.parse_args(own)
    # Windows gives a pipe its own code page, which has no place for much of
    # what a test prints.
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    if a.self_test:
        wrong = parts.self_test()
        print("\n".join(wrong + ["test-parts: %s" % ("%d wrong" % len(wrong) if wrong else "sound")]))
        return 1 if wrong else 0
    if not 1 <= a.machine <= a.of:
        ap.error("--machine is 1 to --of")

    module = subprocess.run([a.go, "list", "-m"], check=True, capture_output=True, text=True).stdout.strip()
    listed = parts.skips() if a.skips or a.left_out else []
    leaving = parts.left_out(listed) if a.left_out else {}
    paths = [module + "/" + p for p in leaving] if a.left_out else sys.stdin.read().split()
    short = {(p[len(module) + 1:] if p != module else "."): p for p in paths}

    def names(package):
        d = json.loads(subprocess.run([a.go, "list", "-json=Dir,TestGoFiles,XTestGoFiles", short[package]], check=True, capture_output=True, encoding="utf-8").stdout)
        texts = []
        for f in d.get("TestGoFiles", []) + d.get("XTestGoFiles", []):
            with open(os.path.join(d["Dir"], f), encoding="utf-8") as src:
                texts.append(src.read())
        return parts.names_in(texts)

    if a.left_out:
        made = [[(p, 0, p, ["-run", parts.one_of({t.split("/")[0] for t in tests})]) for p, tests in sorted(leaving.items())]]
    else:
        made = parts.plan(sorted(short), names, parts.times(a.times), a.of)
    if a.plan:
        for i, units in enumerate(made, 1):
            print("%2d  %5.1f min of tests  %s" % (i, sum(u[1] for u in units) / 60, ", ".join("%s (%.0f)" % (u[0], u[1] / 60) for u in units if u[1] >= 60)))
        return 0

    units, lock, failed, began = made[a.machine - 1], threading.Lock(), [], time.time()
    print("machine %d of %d: %d packages and parts of them" % (a.machine, a.of, len(units)), flush=True)

    def run(unit):
        label, _, package, args = unit
        start = time.time()
        done = subprocess.run([a.go, "test", "-json", "-count=1", *extra, *args, short[package]], stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                              text=True, encoding="utf-8", errors="replace")
        # A part that matches no test was cut from names the program does
        # not have: green, it would say nothing.
        empty = bool(args) and "testing: warning: no tests to run" in done.stdout
        ends, said, rest = parts.read_events([l + "\n" for l in done.stdout.split("\n") if l])
        wrong = parts.unlisted(package, ends, said, listed) if a.skips else []
        if a.left_out:
            wrong = parts.not_run(package, leaving[package], ends, said, listed)
        with lock:
            print("== %s: %.0f s, %d skipped\n%s" % (label, time.time() - start, sum(e == "skip" for e in ends.values()),
                                                    parts.text_of(ends, said, rest, "-v" in extra).rstrip()), flush=True)
            for w in wrong:
                why = " ".join("".join(said.get(w.split(" ")[1], [])).split())[-300:]
                print("::error::%s: %s" % (w, why), flush=True)
            if done.returncode or empty or wrong:
                failed.append(label + (": no tests to run" if empty else ": skipped tests" if wrong and not done.returncode else ""))

    with concurrent.futures.ThreadPoolExecutor(a.at_once) as pool:
        list(pool.map(run, units))
    print("machine %d of %d: %.1f min; failed: %s" % (a.machine, a.of, (time.time() - began) / 60, "; ".join(failed) or "none"), flush=True)
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
