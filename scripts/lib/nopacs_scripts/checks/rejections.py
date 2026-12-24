# SPDX-License-Identifier: Apache-2.0
"""Check rejection notes (IHE IOCM) against tools that are not nopacs:
highdicom builds each Key Object Selection document, pynetdicom sends it,
dicomweb-client sees what is hidden.

Usage: rejections.py <mode> [...]

The modes, each run by a test that starts the server (scripts/check/
rejections.py only starts this):

  study <base> <dir> <series> <per>  writes a synthetic study made from the
                        public file <base>: <series> series of <per>
                        instances each, every UID new; prints the files and
                        their UIDs as JSON;
  note <dir> <code> <file>...  writes a rejection note of the CID 7010 title
                        <code> (113001, 113037, 113038, 113039 or 131360)
                        whose evidence is the files given, in the study of
                        the first; a file written +<path> is of another
                        study, which highdicom does not take, and is added
                        to the evidence with pydicom; prints its path and
                        UIDs as JSON;
  store <port> <calling> <file>...  sends each file by C-STORE to the
                        receiver at 127.0.0.1:<port>, called ARCHIVE, from
                        <calling>; prints each status as JSON;
  qido <url> <study>    the SOP Instance UIDs of the study a DICOMweb
                        search answers, and those a WADO-RS retrieve of each
                        brings back; the key is in NOPACS_DICOMWEB_KEY.

Exit status 0 when each step worked; a failure is printed.
"""
import json
import os
import sys

import highdicom
import pydicom
import pydicom.uid
from pydicom.sr.coding import Code
from pynetdicom import AE, StoragePresentationContexts

KOS_CLASS = "1.2.840.10008.5.1.4.1.1.88.59"

# PS3.16 CID 7010, the rejection titles and the withdrawal (CP-2507).
TITLES = {
    "113001": ("DCM", "Rejected for Quality Reasons"),
    "113037": ("DCM", "Rejected for Patient Safety Reasons"),
    "113038": ("DCM", "Incorrect Modality Worklist Entry"),
    "113039": ("DCM", "Data Retention Policy Expired"),
    "131360": ("DCM", "Rejection Withdrawn"),
}


def study(base, out, series, per):
    """Writes a study of new UIDs made from one public file."""
    os.makedirs(out, exist_ok=True)
    src = pydicom.dcmread(base)
    study_uid = pydicom.uid.generate_uid()
    files = []
    for s in range(int(series)):
        series_uid = pydicom.uid.generate_uid()
        for i in range(int(per)):
            ds = pydicom.dcmread(base)
            ds.StudyInstanceUID = study_uid
            ds.SeriesInstanceUID = series_uid
            ds.SeriesNumber = s + 1
            ds.InstanceNumber = i + 1
            ds.SOPInstanceUID = pydicom.uid.generate_uid()
            ds.file_meta.MediaStorageSOPInstanceUID = ds.SOPInstanceUID
            ds.PatientID = "REJ" + study_uid[-8:]
            ds.PatientName = "Rejection^Check"
            p = os.path.join(out, str(ds.SOPInstanceUID) + ".dcm")
            ds.save_as(p, enforce_file_format=True)
            files.append({"path": p, "study": study_uid, "series": series_uid, "sop": str(ds.SOPInstanceUID)})
    del src
    return {"study": study_uid, "files": files}


def note(out, code, paths):
    """Writes a rejection note naming the files given."""
    os.makedirs(out, exist_ok=True)
    evidence = [pydicom.dcmread(p) for p in paths if not p.startswith("+")]
    others = [pydicom.dcmread(p[1:]) for p in paths if p.startswith("+")]
    scheme, meaning = TITLES[code]
    content = highdicom.ko.KeyObjectSelection(document_title=Code(code, scheme, meaning), referenced_objects=evidence)
    doc = highdicom.ko.KeyObjectSelectionDocument(
        evidence=evidence, content=content,
        series_instance_uid=pydicom.uid.generate_uid(), series_number=99,
        sop_instance_uid=pydicom.uid.generate_uid(), instance_number=1, manufacturer="ACME Imaging")
    for o in others:
        sop = pydicom.Dataset()
        sop.ReferencedSOPClassUID = o.SOPClassUID
        sop.ReferencedSOPInstanceUID = o.SOPInstanceUID
        series = pydicom.Dataset()
        series.SeriesInstanceUID = o.SeriesInstanceUID
        series.ReferencedSOPSequence = [sop]
        item = pydicom.Dataset()
        item.StudyInstanceUID = o.StudyInstanceUID
        item.ReferencedSeriesSequence = [series]
        doc.CurrentRequestedProcedureEvidenceSequence.append(item)
    p = os.path.join(out, "note-" + code + "-" + str(doc.SOPInstanceUID) + ".dcm")
    doc.save_as(p, enforce_file_format=True)
    return {"path": p, "study": str(doc.StudyInstanceUID), "series": str(doc.SeriesInstanceUID), "sop": str(doc.SOPInstanceUID)}


def store(port, calling, paths):
    """Sends the files by C-STORE; the status of each, or why none came."""
    ae = AE(ae_title=calling)
    for cx in StoragePresentationContexts[:120]:
        ae.add_requested_context(cx.abstract_syntax)
    ae.add_requested_context(KOS_CLASS)
    assoc = ae.associate("127.0.0.1", int(port), ae_title="ARCHIVE")
    if not assoc.is_established:
        raise SystemExit("the association was not established")
    out = []
    try:
        for p in paths:
            st = assoc.send_c_store(pydicom.dcmread(p))
            out.append({"path": p, "status": int(st.Status) if "Status" in st else None})
    finally:
        assoc.release()
    return out


# How many times qido reads a study again when a retrieve answers 404 for
# an instance its search listed, and the pause between reads.
QIDO_READS = 5
QIDO_PAUSE = 0.5


def qido(url, study_uid):
    """The study's instances a search answers, and those a retrieve brings.

    An instance may be hidden between the search that lists it and its
    retrieve (a rejection applied meanwhile), which then answers 404: the
    search and the retrieves are made again, a few times, so the two lists
    come from one moment. An instance still listed and still not retrieved
    after the last read is left out of the retrieve list only, and the
    caller reports the two lists differing.
    """
    import time

    import requests
    from dicomweb_client.api import DICOMwebClient
    client = DICOMwebClient(url=url, headers={"Authorization": "Bearer " + os.environ["NOPACS_DICOMWEB_KEY"]})
    for read in range(QIDO_READS):
        rows = client.search_for_instances(study_instance_uid=study_uid, fields=["0020000E"])
        found = sorted(r["00080018"]["Value"][0] for r in rows)
        fetched, gone = [], False
        for r in rows:
            series = r["0020000E"]["Value"][0]
            sop = r["00080018"]["Value"][0]
            try:
                ds = client.retrieve_instance(study_uid, series, sop)
            except requests.exceptions.HTTPError as e:
                if e.response is None or e.response.status_code != 404:
                    raise
                gone = True
                continue
            fetched.append(str(ds.SOPInstanceUID))
        if not gone:
            break
        if read + 1 < QIDO_READS:
            time.sleep(QIDO_PAUSE)
    return {"search": found, "retrieve": sorted(fetched)}


def main(argv):
    """Runs one mode and prints its JSON; returns the exit status."""
    if not argv:
        print(__doc__, file=sys.stderr)
        return 2
    mode, rest = argv[0], argv[1:]
    if mode == "study" and len(rest) == 4:
        out = study(*rest)
    elif mode == "note" and len(rest) >= 3:
        out = note(rest[0], rest[1], rest[2:])
    elif mode == "store" and len(rest) >= 3:
        out = store(rest[0], rest[1], rest[2:])
    elif mode == "qido" and len(rest) == 2:
        out = qido(*rest)
    else:
        print(__doc__, file=sys.stderr)
        return 2
    print(json.dumps(out))
    return 0
