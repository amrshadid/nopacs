# SPDX-License-Identifier: Apache-2.0
"""Run the interactive program under a pseudo-terminal against a real server.

The terminal is Python's pty module (not NoPACs' code); the server is a real
nopacs-server process on a short /tmp directory, set up as the proofs set it up
(init, serve, a directory root, tenant "lab" with storage "main" and receivers
"raw" and "deid"), with public corpus files sent into it by dcmtk's storescu.
The program (`nopacs` with no arguments) reaches it through the data
directory's local socket, so it needs no key.

Every module of this package named scenario_*.py is one scenario: it has
run(scene) and raises on a failed expectation. Scenarios run in name order on
one installation, in one process; a failure prints the screen as the program
drew it, and the next scenarios still run. Outside tools check the effects:
dcmtk (storescu, echoscu), pydicom (the files downloaded), pynetdicom (a peer
that records what it is sent), curl, hashlib and SQLite.

Linux and macOS only: Windows has no pty module.
"""

import argparse
import importlib
import os
import pkgutil
import sys
import time
import traceback

from nopacs_scripts.checks.tui_real.scene import Check, Scene
from nopacs_scripts.report import Failure
from nopacs_scripts.whole import DEFAULT_CORPUS


def scenarios(only=""):
    """The scenario modules of this package, in name order; only is a comma-separated list of names (without the scenario_ prefix)."""
    names = sorted(m.name for m in pkgutil.iter_modules(__path__) if m.name.startswith("scenario_"))
    want = [n for n in only.split(",") if n]
    bad = [n for n in want if "scenario_" + n not in names]
    if bad:
        raise Failure("no scenario %s; scenarios are %s" % (bad, ", ".join(n[len("scenario_"):] for n in names)))
    if want:
        names = ["scenario_" + n for n in want]
    return [(n, importlib.import_module("%s.%s" % (__name__, n))) for n in names]


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--go", default="go", help="the Go tool that builds the two binaries")
    ap.add_argument("--dcmtk", default=os.environ.get("NOPACS_DCMTK", ""), help="the directory of dcmtk's programs")
    ap.add_argument("--python", default=sys.executable, help="the Python that runs the tools beside this one")
    ap.add_argument("--pydicom-corpus", default=os.environ.get("PYDICOM_TEST_FILES", DEFAULT_CORPUS), help="pydicom's test files directory")
    ap.add_argument("--binary", default="", help="a built nopacs to run, in place of building the working tree's; needs --server-binary")
    ap.add_argument("--server-binary", default="", help="a built nopacs-server to run, in place of building the working tree's")
    ap.add_argument("--only", default="", help="scenarios to run, comma separated, without the scenario_ prefix (default all)")
    args = ap.parse_args(argv)
    chosen = scenarios(args.only)

    scene = Scene(args)
    passed, failed = [], []
    t0 = time.time()
    try:
        print("== setting up the installation", flush=True)
        scene.setup()
        scene.seed()
        print("   (set up in %.0f s)" % (time.time() - t0), flush=True)
        for name, module in chosen:
            print("== %s" % name, flush=True)
            t1 = time.time()
            try:
                module.run(scene)
                passed.append(name)
            except Check as c:
                print(c.message, flush=True)
                failed.append(name)
            except Exception:  # noqa: BLE001 - a scenario's own error is a failed scenario, and the rest still run
                traceback.print_exc()
                failed.append(name)
            print("   (%s took %.0f s)" % (name, time.time() - t1), flush=True)
    finally:
        scene.close()
    print()
    print("%d scenario(s) passed, %d failed, in %.0f s" % (len(passed), len(failed), time.time() - t0))
    if failed:
        print("failed: " + ", ".join(failed))
        return 1
    return 0
