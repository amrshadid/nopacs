# SPDX-License-Identifier: Apache-2.0
"""A storage commitment requestor (PS3.4 Annex J) made with pynetdicom, to
check a DIMSE receiver's Storage Commitment service with a program that is
not NoPACs'.

Usage:
  commitment-scu.py store <spec.json>
  commitment-scu.py ask <spec.json> <request name>

The spec names the receiver ("host", "port", "aet"), the files to store
("files", stored by the caller "storer"), and the requests ("requests", by
name): each a Calling AE Title ("calling"), the references to ask about
("references", from the stored files by file name, and "missing", made up
UIDs the archive cannot hold), where the report is awaited ("on": the
request's own "association", or a "new" association to "report_port"),
"other_class" (stored files asked about under a SOP class other than the
one they were stored with: a Class / Instance conflict, PS3.4 J.3.3), and
how long to wait for it ("wait", seconds). "report_address" is the address
to listen on for a report on a new association, for an archive that does not
reach this machine's loopback address; 127.0.0.1 when it is not given.

"store" sends each file on a context of its own SOP class and transfer
syntax and prints nothing on success. "ask" sends one N-ACTION (action type
1) and prints one line of JSON: the N-ACTION's status (null when the
association or its context was refused, with "refused" saying which) and
how many seconds its response took ("response_seconds"), and, once the
report came, where it came ("came": "association" or "new"), how many
seconds after the N-ACTION was sent ("seconds"), its event type, whether
its Transaction UID is the request's, and the references it listed as
committed and as failed, with their Failure Reasons, exactly as the report
wrote them.
"""
import json
import os
import queue
import time

import pydicom
from pydicom.dataset import Dataset
from pydicom.uid import generate_uid
from pynetdicom import AE, _config, evt
from pynetdicom.sop_class import StorageCommitmentPushModel, Verification

# The well-known SOP Instance UID of the push model (PS3.4 J.3.1).
PUSH_INSTANCE = "1.2.840.10008.1.20.1.1"

# The reference class a made-up UID is asked about under: CT Image Storage.
MISSING_CLASS = "1.2.840.10008.5.1.4.1.1.2"

# The classes a stored file is asked about under when its reference must
# name another than its own: MR Image Storage, or CT Image Storage for an MR.
OTHER_CLASS = "1.2.840.10008.5.1.4.1.1.4"
OTHER_CLASS_FOR_MR = "1.2.840.10008.5.1.4.1.1.2"


def store(spec):
    """Sends each file to the receiver on a context of exactly its own SOP
    class and transfer syntax, its data set sent from the file as it is;
    returns the problems."""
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


def references(spec, request):
    """Returns the references a request asks about: each stored file's SOP
    class and instance as it was sent, then stored files under another
    class, then the made-up ones."""
    refs = []
    by_name = {os.path.basename(p): p for p in spec["files"]}
    for name in request.get("references", []):
        ds = pydicom.dcmread(by_name[name], stop_before_pixels=True)
        refs.append([str(ds.SOPClassUID), str(ds.SOPInstanceUID)])
    for name in request.get("other_class", []):
        ds = pydicom.dcmread(by_name[name], stop_before_pixels=True)
        cls = OTHER_CLASS_FOR_MR if str(ds.SOPClassUID) == OTHER_CLASS else OTHER_CLASS
        refs.append([cls, str(ds.SOPInstanceUID)])
    for uid in request.get("missing", []):
        refs.append([MISSING_CLASS, uid])
    return refs


def action_dataset(transaction, refs):
    """The N-ACTION's data set: the Transaction UID and the Referenced SOP
    Sequence (PS3.4 J.3.2.1.1)."""
    ds = Dataset()
    ds.TransactionUID = transaction
    items = []
    for cls, uid in refs:
        item = Dataset()
        item.ReferencedSOPClassUID = cls
        item.ReferencedSOPInstanceUID = uid
        items.append(item)
    ds.ReferencedSOPSequence = items
    return ds


def report_of(event_type, ds, came, transaction):
    """What a report said, as the line "ask" prints holds it."""
    out = {"came": came, "event_type": event_type, "transaction_matches": str(ds.get("TransactionUID", "")) == transaction,
           "committed": [], "failed": []}
    for item in ds.get("ReferencedSOPSequence", []):
        out["committed"].append([str(item.ReferencedSOPClassUID), str(item.ReferencedSOPInstanceUID)])
    for item in ds.get("FailedSOPSequence", []):
        out["failed"].append([str(item.ReferencedSOPClassUID), str(item.ReferencedSOPInstanceUID), int(item.get("FailureReason", 0))])
    return out


def ask(spec, name):
    """Sends one request and waits for its report; returns the line to
    print."""
    request = spec["requests"][name]
    refs = references(spec, request)
    transaction = generate_uid(prefix="2.25.")
    reports = queue.Queue()
    sent = [time.time()]

    def on_report(event, came):
        try:
            out = report_of(int(event.request.EventTypeID), event.event_information, came, transaction)
            out["seconds"] = round(time.time() - sent[0], 3)
            reports.put(out)
        except Exception as exc:  # noqa: BLE001 - the answer says what failed.
            reports.put({"came": came, "error": str(exc)})
        return 0x0000, None

    ae = AE(ae_title=request["calling"])
    # Verification too, so a caller the archive admits for another service
    # is associated and refused the commitment class alone.
    ae.add_requested_context(Verification)
    ae.add_requested_context(StorageCommitmentPushModel)
    server = None
    if request["on"] == "new":
        # The archive that opens the association proposes the SCP role of
        # the class (PS3.4 J.3.3); this side accepts it and takes the SCU
        # role, whose part the N-EVENT-REPORT is, and refuses the archive as
        # an SCU, as a requestor that holds to the roles does.
        ae.add_supported_context(StorageCommitmentPushModel, scu_role=False, scp_role=True)
        server = ae.start_server((request.get("report_address", "127.0.0.1"), request["report_port"]), block=False,
                                 evt_handlers=[(evt.EVT_N_EVENT_REPORT, lambda e: on_report(e, "new"))])
    out = {"status": None, "refused": None, "references": refs}
    try:
        assoc = ae.associate(spec["host"], spec["port"], ae_title=spec["aet"],
                             evt_handlers=[(evt.EVT_N_EVENT_REPORT, lambda e: on_report(e, "association"))])
        if not assoc.is_established:
            out["refused"] = "association"
            return json.dumps(out)
        if not any(c.abstract_syntax == StorageCommitmentPushModel for c in assoc.accepted_contexts):
            out["refused"] = "context"
            assoc.release()
            return json.dumps(out)
        assoc.dimse_timeout = request.get("dimse_timeout", 90)
        sent[0] = time.time()
        status, _reply = assoc.send_n_action(action_dataset(transaction, refs), 1, StorageCommitmentPushModel, PUSH_INSTANCE)
        out["response_seconds"] = round(time.time() - sent[0], 3)
        out["status"] = None if status is None else int(status.Status)
        deadline = time.time() + request.get("wait", 60)
        if request["on"] == "association" and out["status"] == 0:
            # The report follows the N-ACTION response on this association
            # when the archive decides within its wait.
            while time.time() < deadline and reports.empty() and assoc.is_established:
                time.sleep(0.1)
        if assoc.is_established:
            assoc.release()
        if out["status"] == 0:
            try:
                out["report"] = reports.get(timeout=max(0.0, deadline - time.time()))
            except queue.Empty:
                out["report"] = None
    finally:
        if server is not None:
            server.shutdown()
    return json.dumps(out)


def main(argv):
    if len(argv) < 2:
        print("usage: commitment-scu.py store <spec.json> | ask <spec.json> <request name>")
        return 2
    with open(argv[1], encoding="utf-8") as f:
        spec = json.load(f)
    if argv[0] == "store":
        problems = store(spec)
        for p in problems:
            print(p)
        return 1 if problems else 0
    if argv[0] == "ask" and len(argv) == 3:
        print(ask(spec, argv[2]), flush=True)
        return 0
    print("usage: commitment-scu.py store <spec.json> | ask <spec.json> <request name>")
    return 2
