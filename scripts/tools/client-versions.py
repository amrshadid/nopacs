#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Write the version in the file VERSION into both client packages, or check it.

client-versions.py          writes it
client-versions.py --check  fails, naming the files, when one carries another
"""

import argparse
import pathlib
import sys

REPO = pathlib.Path(__file__).resolve().parents[2]
sys.path.insert(0, str(REPO / "scripts/lib"))

from nopacs_scripts import client_packages  # noqa: E402

if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--check", action="store_true")
    args = ap.parse_args()
    if args.check:
        stale = client_packages.stale_files(REPO)
        for path in stale:
            print("%s: not at the version of the file VERSION; run make client-versions" % path.relative_to(REPO), file=sys.stderr)
        sys.exit(1 if stale else 0)
    for path, text in client_packages.wanted_files(REPO).items():
        path.write_text(text)
