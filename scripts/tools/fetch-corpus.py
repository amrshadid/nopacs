#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Downloads the public files the proof of kinds of imaging uses, checks each
against its SHA-256 pin, and builds the files no public source has.

  fetch-corpus.py [--optional] [--no-build] [--ffmpeg PATH]        (make fetch-corpus)
  fetch-corpus.py --kind KIND ...                                   (only those files, nothing built)

The cache is NOPACS_KINDS_CORPUS, or ~/.cache/nopacs/kinds. Needs pydicom,
numpy and highdicom (scripts/requirements/prove-kinds.txt), and ffmpeg with
libx264 and libx265 for the two video files; without ffmpeg the video files
are not built and the proof skips them, saying why. The work is in
nopacs_scripts.corpus and nopacs_scripts.corpusbuild.
"""

import argparse
import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import corpus, entry  # noqa: E402
from nopacs_scripts.report import Failure  # noqa: E402


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--optional", action="store_true", help="also fetch the optional files (a 48 MB tomosynthesis volume)")
    ap.add_argument("--no-build", action="store_true", help="fetch only; do not build the generated files")
    ap.add_argument("--ffmpeg", default="ffmpeg", help="the ffmpeg program for the video files")
    ap.add_argument("--kind", action="append", default=[], help="fetch only the files of this kind (repeatable), and build nothing")
    args = ap.parse_args(argv)
    cache = corpus.cache_dir()
    print("the cache: %s" % cache)
    problems = corpus.fetch(cache, optional=args.optional, kinds=tuple(args.kind))
    if problems:
        raise Failure("the corpus is not whole:\n  " + "\n  ".join(problems))
    for lic, files in sorted(corpus.licenses(args.optional).items()):
        print("%-10s %d files" % (lic, len(files)))
    if args.kind:
        return 0
    if not args.no_build:
        from nopacs_scripts import corpusbuild
        for line in corpusbuild.build_all(cache, args.ffmpeg):
            print(line)


if __name__ == "__main__":
    sys.exit(entry.run(main, sys.argv[1:]))
