# SPDX-License-Identifier: Apache-2.0
"""Read the files a local de-identification wrote with pydicom, a tool that is
not nopacs, and say what each names its patient.

    deid-out-pydicom.py <directory>

It prints one JSON array, a member per file under the directory, in the order
of their paths: the file's path below the directory, PatientName, PatientID,
PatientIdentityRemoved, and whether the SOP Instance UID, Series Instance UID
and Study Instance UID are the names of the file and its two directories. A
file pydicom refuses fails the run.
"""

import json
import os

from nopacs_scripts.report import Failure


def describe(root, path):
    """Returns what pydicom reads of one written file."""
    import pydicom

    ds = pydicom.dcmread(path)
    parts = os.path.relpath(path, root).split(os.sep)
    want = [str(ds.StudyInstanceUID), str(ds.SeriesInstanceUID), str(ds.SOPInstanceUID) + ".dcm"]
    return {
        "path": "/".join(parts),
        "name": str(ds.get("PatientName", "")),
        "id": str(ds.get("PatientID", "")),
        "removed": str(ds.get("PatientIdentityRemoved", "")),
        "named_by_uids": parts == want,
        "meta_uid": str(ds.file_meta.MediaStorageSOPInstanceUID) == str(ds.SOPInstanceUID),
    }


def main(argv):
    """Prints the description of every file as JSON."""
    if len(argv) != 1:
        raise Failure("usage: deid-out-pydicom.py <directory>")
    root = argv[0]
    paths = sorted(os.path.join(d, f) for d, _, files in os.walk(root) for f in files)
    print(json.dumps([describe(root, p) for p in paths]))
