# SPDX-License-Identifier: Apache-2.0
"""Fail on a linked module whose license is not allowed, and on third-party
notices that no longer match what the binaries link.

For both binaries (on Linux, macOS and Windows, cgo off) it takes every module
outside the standard library, reads the license files in the module cache,
names each license from its text and fails on one outside the allow list in
nopacs_scripts.licenses, or on one it cannot name: a license nobody has read
is not an allowed license. It then generates the third-party notices text and
fails when the committed internal/notices/third_party.txt differs, so a
dependency change cannot ship without its notice.

Usage: licenses.py [--write] [root]. root defaults to the current directory.
With --write the notices file is rewritten instead of compared. Standard
library only; needs the go command and a module cache with the modules.
"""

import os
import sys

from nopacs_scripts import licenses
from nopacs_scripts.report import Failure

NOTICES = os.path.join("internal", "notices", "third_party.txt")


def main(argv):
    write = "--write" in argv
    args = [a for a in argv if a != "--write"]
    root = os.path.abspath(args[0] if args else ".")
    path = os.path.join(root, NOTICES)
    if write:
        text = licenses.notices(root)
        with open(path, "w", encoding="utf-8", newline="\n") as f:
            f.write(text)
        print("licenses: wrote %s (%d bytes)" % (NOTICES, len(text.encode("utf-8"))))
        return 0
    rows, problems = licenses.audit(root)
    for module, version, ids, binaries in rows:
        print("%-62s %-40s %-20s %s" % (module, version, "+".join(ids), ",".join(binaries)))
    if problems:
        for p in problems:
            print("licenses: " + p, file=sys.stderr)
        raise Failure("licenses: %d license(s) outside the allow list (%s)" % (len(problems), ", ".join(licenses.ALLOWED)))
    want = licenses.notices(root)
    try:
        with open(path, encoding="utf-8", newline="") as f:
            have = f.read()
    except FileNotFoundError:
        have = None
    if have != want:
        raise Failure("licenses: %s is %s; run: make notices" % (NOTICES, "missing" if have is None else "not what the linked modules produce"))
    print("licenses: %d modules, all on the allow list; %s is current" % (len(rows) - 1, NOTICES))
    return 0
