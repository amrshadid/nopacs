#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Makes the documentation's screenshots of the interactive program, or checks them.

  docs_screens.py [--out DIR]       writes one SVG per scene          (make docs-screens)
  docs_screens.py --check           writes nothing; fails naming the scene and the words
                                    its screen lacks                  (make check-docs-screens)

Starts a real nopacs-server on a short /tmp directory with synthetic and
public corpus files, drives the program on a pseudo-terminal, and stops and
removes everything it started, also when it fails. The work is in
nopacs_scripts.docscreens; the scenes are in nopacs_scripts.docscenes.
Linux and macOS only.
"""

import argparse
import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import docscreens, entry  # noqa: E402
from nopacs_scripts.paths import ROOT  # noqa: E402
from nopacs_scripts.report import Failure  # noqa: E402
from nopacs_scripts.whole import DEFAULT_CORPUS  # noqa: E402


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--check", action="store_true", help="run the scenes and write no file")
    ap.add_argument("--out", default=os.path.join(ROOT, "docs", "images", "screens"), help="the directory the SVG files are written to")
    ap.add_argument("--go", default="go", help="the Go tool that builds the two binaries")
    ap.add_argument("--dcmtk", default=os.environ.get("NOPACS_DCMTK", ""), help="the directory of dcmtk's programs")
    ap.add_argument("--python", default=sys.executable, help="the Python that runs the tools beside this one")
    ap.add_argument("--pydicom-corpus", default=os.environ.get("PYDICOM_TEST_FILES", DEFAULT_CORPUS), help="pydicom's test files directory")
    ap.add_argument("--binary", default="", help="a built nopacs to run, in place of building the working tree's; needs --server-binary")
    ap.add_argument("--server-binary", default="", help="a built nopacs-server to run, in place of building the working tree's")
    ap.add_argument("--grpcurl", default="", help="the grpcurl program for the gRPC transcript (default: the one on the PATH; none skips it)")
    ap.add_argument("--client-python", default="", help="a Python that can import the repository's Python client (grpcio and protobuf at the versions it needs); none skips that transcript")
    ap.add_argument("--only", default="", help="scenes and transcripts to run, comma separated (default all)")
    ap.add_argument("--dump", action="store_true", help="print each scene's screen text")
    args = ap.parse_args(argv)
    if bool(args.binary) != bool(args.server_binary):
        raise Failure("--binary and --server-binary go together")
    failures = docscreens.run(args, None if args.check else args.out, args.out)
    if failures:
        raise Failure("\n\n".join(failures))
    return 0


if __name__ == "__main__":
    sys.exit(entry.run(main, sys.argv[1:]))
