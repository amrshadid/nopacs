# SPDX-License-Identifier: Apache-2.0
"""Check, with pydicom, that a defaced copy kept its lossless syntax.

  deface-syntax-pydicom.py check <json>

    Input: a list of
      {"file": <path of a defaced copy as the archive holds it>,
       "syntax": <the Transfer Syntax UID it must be in>,
       "pixels": <path of the pixels it must decode to, raw little endian>}

    For each file pydicom reads the File Meta Information's Transfer Syntax
    UID (0002,0010), which must be the one named (a lossless syntax the
    series came in, so the archive did not decode it to grow), and decodes
    the Pixel Data itself (pixel_array, its own decoder of RLE Lossless,
    PS3.5 Annex G), whose bytes in little endian must be the pixels named:
    the same series received uncompressed and defaced, so coding the copy
    again lost nothing and a reader that is not nopacs sees the defaced
    face.

Exit status 0 when every file agrees; the differences are printed otherwise.
"""

import json
import os

import pydicom


def check(entry):
    """The problems of one entry, an empty list when it agrees."""
    problems = []
    ds = pydicom.dcmread(entry["file"])
    syntax = str(ds.file_meta.TransferSyntaxUID)
    if syntax != entry["syntax"]:
        problems.append(f"the file is in {syntax}, want {entry['syntax']}")
    with open(entry["pixels"], "rb") as f:
        want = f.read()
    arr = ds.pixel_array
    got = arr.astype(arr.dtype.newbyteorder("<")).tobytes()
    if got != want:
        problems.append(f"pydicom decodes {len(got)} bytes of pixels that are not the {len(want)} wanted")
    return problems


def main(args):
    if len(args) != 2 or args[0] != "check":
        print(__doc__)
        return 2
    with open(args[1]) as f:
        entries = json.load(f)
    bad = 0
    for e in entries:
        try:
            problems = check(e)
        except Exception as err:  # a file the check itself cannot read is a difference to look at
            problems = [f"the check could not read it: {type(err).__name__}: {err}"]
        status = "ok" if not problems else "DIFFERS"
        print(f"{status} {os.path.basename(e['file'])} ({e['syntax']}, pydicom {pydicom.__version__})")
        for p in problems[:10]:
            print("    " + p)
        bad += bool(problems)
    print(f"{len(entries)} files, {bad} differ")
    return 1 if bad else 0
