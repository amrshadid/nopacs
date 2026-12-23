# SPDX-License-Identifier: Apache-2.0
"""Check, with pydicom, that a result joined its archived study.

  join-pydicom.py check <json>

    Input: {"source": <path of the source instance as the archive holds it>,
            "result": <path of the result as the archive holds it>,
            "patient_label": <the label of the study's patient>,
            "added": [<a value the application wrote into the result>, ...]}

    pydicom reads both files. The result's Study Instance UID and Frame of
    Reference UID must be the source's; the first item of its Source Image
    Sequence must name the source's SOP Instance UID and the first item of
    its Referenced Series Sequence the source's Series Instance UID, so its
    references resolve to the archived instances; its Patient ID must be
    the patient's label and its Patient's Name the source's; and no element
    of the result, at any depth, may hold a value the application added.

Exit status 0 when all of it holds; the differences are printed otherwise.
"""

import json

import pydicom


def _values(ds):
    """Every text value of ds, at any depth, Pixel Data excepted."""
    for elem in ds.iterall():
        if elem.VR in ("SQ", "OB", "OW", "OF", "OD", "OL", "OV", "UN"):
            continue
        v = elem.value
        for item in v if isinstance(v, (list, pydicom.multival.MultiValue)) else [v]:
            yield str(item)


def _first(ds, keyword, inner):
    """The value of inner in the first item of the sequence keyword, or ""."""
    seq = ds.get(keyword)
    if not seq:
        return ""
    return str(seq[0].get(inner, ""))


def check(spec):
    """The problems of the joined result, an empty list when it agrees."""
    src = pydicom.dcmread(spec["source"])
    res = pydicom.dcmread(spec["result"])
    problems = []
    for what, got, want in (
        ("Study Instance UID", res.StudyInstanceUID, src.StudyInstanceUID),
        ("Frame of Reference UID", res.get("FrameOfReferenceUID", ""), src.get("FrameOfReferenceUID", "")),
        ("Source Image Sequence", _first(res, "SourceImageSequence", "ReferencedSOPInstanceUID"), src.SOPInstanceUID),
        ("Referenced Series Sequence", _first(res, "ReferencedSeriesSequence", "SeriesInstanceUID"), src.SeriesInstanceUID),
        ("Patient ID", res.get("PatientID", ""), spec["patient_label"]),
        ("Patient's Name", str(res.get("PatientName", "")), str(src.get("PatientName", ""))),
    ):
        if str(got) != str(want) or not str(want) and what != "Patient's Name":
            problems.append(f"{what} is {str(got)!r}, want {str(want)!r}")
    found = set(_values(res))
    for v in spec["added"]:
        if any(v in f for f in found):
            problems.append(f"a value of {len(v)} characters the application added is still in the result")
    return problems


def main(args):
    if len(args) != 2 or args[0] != "check":
        print(__doc__)
        return 2
    with open(args[1]) as f:
        spec = json.load(f)
    problems = check(spec)
    for p in problems:
        print("DIFFERS " + p)
    print(f"joined result: {len(problems)} differences (pydicom {pydicom.__version__})")
    return 1 if problems else 0
