# SPDX-License-Identifier: Apache-2.0
"""Read the DICOM files under a folder with pydicom and write, as JSON on
standard output, what each is: its SOP Instance UID, its SHA-256, its Study
Instance UID and the SHA-256 of its pixel data.

Usage: disc-instances.py FOLDER

A file is recognized by the DICM prefix of PS3.10 7.1 and never by its name, so
the files of a disc with no extension are read. A DICOMDIR (a file with a
Directory Record Sequence) is left out. The output maps each SOP Instance UID
to {"sha256", "study", "pixels", "path"}; "pixels" is empty for an instance
without pixel data. The nopacs upload check compares one folder's answer with
another's: the files a disc holds against those the archive gave back.
"""

import hashlib
import json
import os
import sys

import pydicom

from nopacs_scripts.report import Failure


def sha256_of(path):
    """The SHA-256 of a whole file, as hex."""
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()


def has_prefix(path):
    """Whether the file starts as a DICOM Part 10 file: 128 bytes, then DICM."""
    with open(path, "rb") as f:
        head = f.read(132)
    return len(head) == 132 and head[128:] == b"DICM"


def instances(folder):
    """Maps each SOP Instance UID of the DICOM files under folder to what the
    check compares. Two files of one UID are a failure."""
    found = {}
    for root, _dirs, names in os.walk(folder):
        for name in sorted(names):
            path = os.path.join(root, name)
            if os.path.islink(path) or not has_prefix(path):
                continue
            ds = pydicom.dcmread(path, stop_before_pixels=False)
            if "DirectoryRecordSequence" in ds:
                continue
            uid = str(ds.SOPInstanceUID)
            if uid in found:
                raise Failure("two files hold the SOP Instance UID " + uid + ": " + found[uid]["path"] + " and " + path)
            pixels = ""
            if "PixelData" in ds:
                pixels = hashlib.sha256(bytes(ds["PixelData"].value)).hexdigest()
            found[uid] = {"sha256": sha256_of(path), "study": str(ds.StudyInstanceUID), "pixels": pixels, "path": path}
    return found


def main(argv):
    """Writes the instances under argv[0] as JSON."""
    if len(argv) != 1:
        raise Failure("usage: disc-instances.py FOLDER")
    json.dump(instances(argv[0]), sys.stdout, indent=1, sort_keys=True)
    return 0
