#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""The client packages, as a person who installs them gets them.

client-packages.py --out DIR   builds the wheel, the source
    archive and the npm archive into --out, looks at what they hold, installs
    the wheel and the npm archive in a new environment and a new project
    outside the repository, and uses each against a real server: is it up,
    who am I, every tenant, and a wrong key refused.
client-packages.py --published  installs both from PyPI and npm
    at the version of the file VERSION instead, and uses them the same way.

The server is this tree's, built for the check, or the one in the folder
--programs names. Building the packages needs those of scripts/requirements/client-python.txt, npm and Node 22.
"""

import argparse
import pathlib
import sys
import tempfile

REPO = pathlib.Path(__file__).resolve().parents[2]
sys.path.insert(0, str(REPO / "scripts/lib"))

from nopacs_scripts import client_packages as cp  # noqa: E402

if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--programs", type=pathlib.Path)
    what = ap.add_mutually_exclusive_group(required=True)
    what.add_argument("--out", type=pathlib.Path)
    what.add_argument("--published", action="store_true")
    args = ap.parse_args()
    version = (REPO / "VERSION").read_text().strip()
    problems = ["%s is not at version %s" % (p.relative_to(REPO), version) for p in cp.stale_files(REPO)]
    if args.published:
        python_package, npm_package = "nopacs==" + cp.pep440(version), "nopacs@" + version
    else:
        wheel, sdist, tgz = cp.build(REPO, args.out.resolve(), sys.executable)
        problems += cp.content_problems(wheel, sdist, tgz, version)
        python_package, npm_package = wheel, tgz
    # A short name: the server's local socket must fit a Unix socket's path.
    with tempfile.TemporaryDirectory(prefix="nopacs-cp.", dir="/tmp") as tmp:
        work = pathlib.Path(tmp)
        python, project = cp.install_python(python_package, work), cp.install_npm(npm_package, work)
        server = cp.Server(args.programs or cp.build_programs(REPO, work), work)
        try:
            problems += cp.use(server, python, project, version)
        finally:
            server.stop()
    for p in problems:
        print("client-packages: " + p, file=sys.stderr)
    print("client-packages: version %s, %d problems" % (version, len(problems)))
    sys.exit(1 if problems else 0)
