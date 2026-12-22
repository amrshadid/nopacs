#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Builds the head template and face mask the defacing engine embeds.

  deface-template.py [--cache DIR] [--out DIR]

Downloads the MNI ICBM152 2009c nonlinear symmetric template (once, into the
cache, default ~/.cache/nopacs/deface), checks it against its SHA-256 pin,
and writes internal/deface/template/icbm152-2009c-2mm.gz and the template's
notice, internal/deface/template/NOTICE. A rebuild gives the same bytes.
Needs numpy and nibabel. The geometry of the mask, and the file's
layout, are in nopacs_scripts.defacetemplate.
"""

import argparse
import hashlib
import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "lib"))
from nopacs_scripts import defacetemplate, entry  # noqa: E402

ROOT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..")


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--cache", default=os.path.join(os.path.expanduser("~"), ".cache", "nopacs", "deface"),
                    help="where the downloaded template is kept")
    ap.add_argument("--out", default=os.path.join(ROOT, "internal", "deface", "template"),
                    help="the directory the embedded files are written to")
    args = ap.parse_args(argv)
    archive = defacetemplate.download(args.cache)
    raw, (intensity, face, brain, ears) = defacetemplate.build(archive)
    packed = defacetemplate.compress(raw)
    os.makedirs(args.out, exist_ok=True)
    path = os.path.join(args.out, "icbm152-2009c-2mm.gz")
    with open(path, "wb") as f:
        f.write(packed)
    with open(os.path.join(args.out, "NOTICE"), "w") as f:
        f.write(defacetemplate.notice(archive))
    print("grid %d x %d x %d at 2 mm; face voxels (share >= 1/2): %d; brain voxels: %d; both: %d; "
          "ear voxels for thick slices: %d"
          % (intensity.shape + (int((face >= 128).sum()), int((brain >= 128).sum()),
                                int(((face >= 128) & (brain >= 128)).sum()), int((ears >= 128).sum()))))
    print("%s: %d bytes, SHA-256 %s" % (path, len(packed), hashlib.sha256(packed).hexdigest()))


if __name__ == "__main__":
    sys.exit(entry.run(main, sys.argv[1:]))
