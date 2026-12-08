# SPDX-License-Identifier: Apache-2.0
"""Check a DICOM file-set NoPACs wrote or read with pydicom's FileSet.

Input: the path of a JSON file
  {"dir": <the file-set's directory, holding DICOMDIR>,
   "file_set_id": <the File-set ID the DICOMDIR must carry; absent or empty for any>,
   "instances": {<SOP Instance UID>: <Patient ID>, ...}  (every file the set
                 must index, with the patient its record sits under)}

pydicom reads the DICOMDIR (pydicom.fileset.FileSet) and the files under
DICOM/ are read with pydicom itself. The set must hold exactly the instances
named, each once, under the patient named; every file a record names must exist
at its File ID and carry the SOP Instance UID its record gives; no file under
DICOM/ may be left out of the index; every File ID must follow PS3.10 8.2 (at
most 8 components of at most 8 characters from A-Z, 0-9 and _); and the
patient, study and series records above an instance must hold the identifiers
its file holds.

Exit status 0 when everything agrees; the differences are printed otherwise.
"""
import json
import os
import re

import pydicom
from pydicom.fileset import FileSet

COMPONENT = re.compile(r"^[A-Z0-9_]{1,8}$")


def main(argv):
    with open(argv[0]) as f:
        want = json.load(f)
    root = os.path.realpath(want["dir"])
    fs = FileSet(os.path.join(root, "DICOMDIR"))
    problems = []
    if want.get("file_set_id") and fs.ID != want["file_set_id"]:
        problems.append("File-set ID %r, want %r" % (fs.ID, want["file_set_id"]))
    seen = {}
    named = set()
    for inst in fs:
        # inst.path is where the record's Referenced File ID leads; pydicom's
        # FileID attribute is the ID it would give the file on writing.
        parts = os.path.relpath(os.path.realpath(str(inst.path)), root).split(os.sep)
        if len(parts) > 8 or not all(COMPONENT.match(p) for p in parts):
            problems.append("File ID %r breaks PS3.10 8.2" % ("/".join(parts),))
        path = os.path.join(root, *parts)
        named.add(os.path.normpath(path))
        if not os.path.isfile(path):
            problems.append("a record names %s, which is not there" % "/".join(parts))
            continue
        ds = pydicom.dcmread(path, stop_before_pixels=True)
        sop = str(ds.SOPInstanceUID)
        if inst.SOPInstanceUID != sop:
            problems.append("%s: the record says SOP Instance UID %s, the file %s" % ("/".join(parts), inst.SOPInstanceUID, sop))
        if sop in seen:
            problems.append("%s is indexed twice" % sop)
        seen[sop] = str(ds.get("PatientID", ""))
        for level, rec_uid, file_uid in (
            ("study", inst.StudyInstanceUID, ds.StudyInstanceUID),
            ("series", inst.SeriesInstanceUID, ds.SeriesInstanceUID),
        ):
            if str(rec_uid) != str(file_uid):
                problems.append("%s: the %s record says %s, the file %s" % ("/".join(parts), level, rec_uid, file_uid))
        if inst.PatientID != seen[sop]:
            problems.append("%s: the patient record says %r, the file %r" % ("/".join(parts), inst.PatientID, seen[sop]))
    if seen != want["instances"]:
        problems.append("the set indexes %s, want %s" % (sorted(seen.items()), sorted(want["instances"].items())))
    for base, _, names in os.walk(os.path.join(root, "DICOM")):
        for n in names:
            p = os.path.normpath(os.path.join(base, n))
            if p not in named:
                problems.append("%s is in DICOM/ and no record names it" % os.path.relpath(p, root))
    for p in problems:
        print("FAIL: " + p)
    if problems:
        return 1
    print("ok   pydicom read %d instances of %s" % (len(seen), root))
    return 0
