# SPDX-License-Identifier: Apache-2.0
"""A Modality Worklist and MPPS SCU (PS3.4 Annexes K and F) made with
pynetdicom, to check a DIMSE receiver's worklist block with a program that
is not NoPACs', and the writer of dcmtk worklist files for wlmscpfs.

Usage:
  worklist-scu.py find <spec.json> <query name>
  worklist-scu.py mpps <spec.json> <scenario name>
  worklist-scu.py store <spec.json>
  worklist-scu.py wlfiles <spec.json> <directory>
  worklist-scu.py uids <file>...

The spec names the receiver ("host", "port", "aet"), the steps of the
worklist as DICOM JSON ("steps"), the files to store ("files", stored by the
caller "storer"), the queries ("queries", by name: a Calling AE Title
"calling", the identifier as DICOM JSON "query", and "cancel_after", a count
of answers after which a C-CANCEL is sent) and the MPPS scenarios ("mpps",
by name: a Calling AE Title "calling" and its operations "ops", each "op"
"create" or "set", the SOP Instance UID "uid" (null for an N-CREATE that
names none; "$assigned" for the UID the archive assigned before), and the
attribute list as DICOM JSON "ds", null for none).

"find" prints one line of JSON: "refused" ("association" or "context") or
the final status, the pending statuses and each answer as DICOM JSON.
"mpps" prints one line of JSON: per operation its status, Error ID, Error
Comment, Attribute Identifier List, Offending Element, and the UID the
response named. "wlfiles" writes each step as a .wl file, as dcmtk's
wlmscpfs reads a worklist from a directory. Every value is synthetic.
"""
import json
import os

import pydicom
from pydicom.dataset import Dataset, FileMetaDataset
from pydicom.uid import ExplicitVRLittleEndian, generate_uid
from pynetdicom import AE, _config, evt
from pynetdicom.sop_class import ModalityPerformedProcedureStep, ModalityWorklistInformationFind, Verification


def dataset_of(dicom_json):
    """A pydicom data set from DICOM JSON (PS3.18 F.2)."""
    return Dataset.from_json(json.dumps(dicom_json) if not isinstance(dicom_json, str) else dicom_json)


def find(spec, name):
    """Sends one worklist C-FIND; returns the line to print."""
    q = spec["queries"][name]
    ae = AE(ae_title=q["calling"])
    ae.add_requested_context(Verification)
    ae.add_requested_context(ModalityWorklistInformationFind)
    out = {"refused": None, "status": None, "pending": [], "answers": [], "error_comment": None}
    assoc = ae.associate(spec["host"], spec["port"], ae_title=spec["aet"])
    if not assoc.is_established:
        out["refused"] = "association"
        return json.dumps(out)
    contexts = [c for c in assoc.accepted_contexts if c.abstract_syntax == ModalityWorklistInformationFind]
    if not contexts:
        out["refused"] = "context"
        assoc.release()
        return json.dumps(out)
    cancel_after = q.get("cancel_after")
    responses = assoc.send_c_find(dataset_of(q["query"]), ModalityWorklistInformationFind, msg_id=7)
    for status, identifier in responses:
        if status is None:
            break
        code = int(status.Status)
        if code in (0xFF00, 0xFF01):
            out["pending"].append(code)
            out["answers"].append(identifier.to_json_dict() if identifier is not None else None)
            if cancel_after is not None and len(out["answers"]) == cancel_after:
                assoc.send_c_cancel(7, contexts[0].context_id)
            continue
        out["status"] = code
        out["error_comment"] = str(status.get("ErrorComment", "")) or None
    if assoc.is_established:
        assoc.release()
    return json.dumps(out)


def tags(value):
    """The tags of a value of VR AT, one or several, as numbers: pydicom
    gives one tag as itself and several as a list."""
    if isinstance(value, int):
        return [int(value)]
    return [int(t) for t in value]


def mpps(spec, name):
    """Runs one MPPS scenario on one association; returns the line to
    print."""
    sc = spec["mpps"][name]
    received = []
    ae = AE(ae_title=sc["calling"])
    ae.add_requested_context(ModalityPerformedProcedureStep)
    assoc = ae.associate(spec["host"], spec["port"], ae_title=spec["aet"],
                         evt_handlers=[(evt.EVT_DIMSE_RECV, lambda e: received.append(e.message))])
    out = {"refused": None, "ops": []}
    if not assoc.is_established:
        out["refused"] = "association"
        return json.dumps(out)
    if not any(c.abstract_syntax == ModalityPerformedProcedureStep for c in assoc.accepted_contexts):
        out["refused"] = "context"
        assoc.release()
        return json.dumps(out)
    assigned = None
    for op in sc["ops"]:
        uid = op.get("uid")
        if uid == "$assigned":
            uid = assigned
        # A null "ds" sends no data set at all (Command Data Set Type 0101H,
        # PS3.7 10.1.5): pynetdicom does so for None, while an empty
        # Dataset() announces a data set it never sends.
        ds = dataset_of(op["ds"]) if op.get("ds") is not None else None
        if op["op"] == "create":
            status, _ = assoc.send_n_create(ds, ModalityPerformedProcedureStep, uid)
        else:
            status, _ = assoc.send_n_set(ds, ModalityPerformedProcedureStep, uid)
        row = {"status": None}
        if status is not None and "Status" in status:
            row["status"] = int(status.Status)
            row["error_id"] = int(status.ErrorID) if "ErrorID" in status else None
            row["error_comment"] = str(status.ErrorComment) if "ErrorComment" in status else None
            ail = status.get("AttributeIdentifierList")
            row["missing"] = [] if ail is None else tags(ail)
            off = status.get("OffendingElement")
            row["offending"] = [] if off is None else tags(off)
        if received:
            # The response's command set as it came: pynetdicom copies only
            # some of its status fields into the status it answers.
            cs = received[-1].command_set
            row["uid"] = str(cs.get("AffectedSOPInstanceUID", "")) or None
            for key, name in (("missing", "AttributeIdentifierList"), ("offending", "OffendingElement")):
                v = cs.get(name)
                if v is not None and not row.get(key):
                    row[key] = tags(v)
            if op["op"] == "create" and uid is None:
                assigned = row["uid"]
        out["ops"].append(row)
    if assoc.is_established:
        assoc.release()
    return json.dumps(out)


def store(spec):
    """Sends each file to the receiver on a context of exactly its own SOP
    class and transfer syntax; returns the problems."""
    _config.STORE_SEND_CHUNKED_DATASET = True
    problems = []
    for p in spec["files"]:
        ds = pydicom.dcmread(p, stop_before_pixels=True)
        ae = AE(ae_title=spec["storer"])
        ae.add_requested_context(str(ds.SOPClassUID), [str(ds.file_meta.TransferSyntaxUID)])
        assoc = ae.associate(spec["host"], spec["port"], ae_title=spec["aet"])
        if not assoc.is_established:
            problems.append("%s: the association was not established" % os.path.basename(p))
            continue
        status = assoc.send_c_store(p)
        assoc.release()
        if status is None or status.Status != 0x0000:
            problems.append("%s: C-STORE answered %s" % (os.path.basename(p), status))
    return problems


def wlfiles(spec, directory):
    """Writes each step as a dcmtk worklist file (a .wl file of Explicit VR
    Little Endian, as dcmtk's own sample worklists are)."""
    os.makedirs(directory, exist_ok=True)
    for i, step in enumerate(spec["steps"]):
        ds = dataset_of(step)
        meta = FileMetaDataset()
        meta.MediaStorageSOPClassUID = ModalityWorklistInformationFind
        meta.MediaStorageSOPInstanceUID = generate_uid(prefix="2.25.")
        meta.TransferSyntaxUID = ExplicitVRLittleEndian
        ds.file_meta = meta
        ds.is_little_endian, ds.is_implicit_VR = True, False
        ds.save_as(os.path.join(directory, "step%02d.wl" % i), write_like_original=False)


def uids(paths):
    """The placing UIDs of each file, by its base name: what a step and an
    MPPS of a check name it by."""
    out = {}
    for p in paths:
        ds = pydicom.dcmread(p, stop_before_pixels=True)
        out[os.path.basename(p)] = {"study": str(ds.StudyInstanceUID), "series": str(ds.SeriesInstanceUID),
                                    "sop": str(ds.SOPInstanceUID), "class": str(ds.SOPClassUID)}
    return out


def main(argv):
    usage = "usage: worklist-scu.py find|mpps <spec.json> <name> | store <spec.json> | wlfiles <spec.json> <directory> | uids <file>..."
    if len(argv) < 2:
        print(usage)
        return 2
    if argv[0] == "uids":
        print(json.dumps(uids(argv[1:])), flush=True)
        return 0
    with open(argv[1], encoding="utf-8") as f:
        spec = json.load(f)
    if argv[0] == "find" and len(argv) == 3:
        print(find(spec, argv[2]), flush=True)
        return 0
    if argv[0] == "mpps" and len(argv) == 3:
        print(mpps(spec, argv[2]), flush=True)
        return 0
    if argv[0] == "store":
        problems = store(spec)
        for p in problems:
            print(p)
        return 1 if problems else 0
    if argv[0] == "wlfiles" and len(argv) == 3:
        wlfiles(spec, argv[2])
        return 0
    print(usage)
    return 2
