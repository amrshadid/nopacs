# SPDX-License-Identifier: Apache-2.0
"""What an archive answers for, asked of nopacs and of dcm4chee-arc in the
same words: a storage commitment (PS3.4 Annex J), and a rejection note of each
title of IHE's Imaging Object Change Management (RAD TF-2 4.66; PS3.16 CID
7010). pynetdicom asks and sends, highdicom writes the notes and QIDO-RS tells
what is still shown. The archives' own requests for a commitment from nopacs
are here too.
"""

import json
import os
import time

from dicomweb_client.api import DICOMwebClient
from pydicom import dcmread
from pydicom.uid import generate_uid

from nopacs_scripts.checks import commitment_scu
from nopacs_scripts.checks.rejections import note, study
from nopacs_scripts.compat.files import source
from nopacs_scripts.compat.host import NOTES
from nopacs_scripts.compat.ways import associate, insist
from nopacs_scripts.report import Failure

TITLES = [("113001", "Rejected for Quality Reasons"), ("113037", "Rejected for Patient Safety Reasons"),
          ("113038", "Incorrect Modality Worklist Entry"), ("113039", "Data Retention Policy Expired")]
WITHDRAWN = "131360"


class Peer:
    """One archive as both questions see it: where it takes C-STORE, how to
    learn which instances of a study it still shows, and what to wait for
    before asking."""

    def __init__(self, name, port, aet, client):
        self.name, self.port, self.aet, self.client = name, port, aet, client

    def settle(self):
        """Waits until what was sent is archived."""

    def applied(self, uid):
        """Waits until the rejection note uid has been acted on."""

    def kept(self, uid):
        """What else became of an instance taken and not shown."""
        return ""

    def send(self, path):
        """The status of one C-STORE, as text."""
        ds = dcmread(path, stop_before_pixels=True)
        assoc = associate("PYNET", self.port, self.aet, [(str(ds.SOPClassUID), [str(ds.file_meta.TransferSyntaxUID)])])
        if not assoc.is_established:
            return "not accepted"
        status = assoc.send_c_store(path)
        assoc.release()
        return "%04XH" % status.Status if "Status" in status else "no status"

    def send_note(self, work, code, path):
        """Sends a note of a title that names one file, and waits for its effect."""
        made = note(work, code, [path])
        said = self.send(made["path"])
        self.applied(made["sop"])
        return said

    def shows(self, item):
        """Whether a QIDO-RS search of the study answers the instance."""
        self.settle()
        found = self.client.search_for_instances(study_instance_uid=item["study"])
        return item["sop"] in {r["00080018"]["Value"][0] for r in found}

    def state(self, item):
        return "shown" if self.shows(item) else "hidden" + self.kept(item["sop"])


class Nopacs(Peer):
    """nopacs decides after it has answered: a study is archived once its
    receiver has been quiet, and a note is then applied by a job."""

    def __init__(self, p):
        super().__init__("nopacs", p.ports[NOTES], "NOPACS", DICOMwebClient(url=p.web_url(NOTES), headers={"Authorization": "Bearer " + p.key}))
        self.p = p

    def settle(self):
        self.p.wait_receptions_ended(NOTES)

    def applied(self, uid):
        deadline = time.time() + 120
        while time.time() < deadline:
            for r in self.p.mj("rejection", "list", NOTES, "--all").get("rejections", []):
                waiting = any(c["outcome"] == "REJECTION_OUTCOME_PENDING" for c in r.get("counts", []))
                if r["noteInstanceUid"] == uid and r["state"] != "REJECTION_STATE_APPLYING" and not waiting:
                    return
            time.sleep(0.5)
        raise Failure("a rejection note has not been applied after 120 s")

    def kept(self, uid):
        reason = self.p.quarantined(NOTES).get(uid)
        return ", held in quarantine (%s)" % reason if reason else ""


def peers(p, dcm4chee):
    """nopacs and dcm4chee-arc, for the same questions."""
    return [Nopacs(p), Peer("dcm4chee-arc", dcm4chee.dimse, dcm4chee.aet, dcm4chee.client())]


def rejection(peer, code, work):
    """One note of a title and what follows: (the note's status and the
    instance after it, the status of the rejected instance sent again and the
    instance after it)."""
    files = study(source("ct-small"), os.path.join(work, "study"), 1, 3)["files"]
    sent = [peer.send(f["path"]) for f in files]
    if sent != ["0000H"] * 3 or not peer.shows(files[0]):
        return "the study was not stored: %s" % ", ".join(sent), ""
    said = peer.send_note(work, code, files[0]["path"])
    first = "%s, %s" % (said, peer.state(files[0]))
    if not all(peer.shows(f) for f in files[1:]):
        first += ", instances it does not name hidden"
    said = peer.send(files[0]["path"])
    return first, "%s, %s" % (said, peer.state(files[0]))


def withdrawal(peer, work):
    """A rejection for quality, then its withdrawal (131360, CP-2507): the
    withdrawal's status and the instance after it."""
    files = study(source("ct-small"), os.path.join(work, "study"), 1, 2)["files"]
    sent = [peer.send(f["path"]) for f in files]
    peer.settle()
    sent.append(peer.send_note(work, TITLES[0][0], files[0]["path"]))
    if sent != ["0000H"] * 3 or peer.shows(files[0]):
        return "the instance was not rejected: %s" % ", ".join(sent)
    said = peer.send_note(work, WITHDRAWN, files[0]["path"])
    return "%s, %s" % (said, peer.state(files[0]))


def rejections(p, dcm4chee, work):
    """{question: {archive: what it answered}} of every note sent to both."""
    out = {}
    for peer in peers(p, dcm4chee):
        here = os.path.join(work, peer.aet.lower())
        for code, meaning in TITLES:
            first, again = rejection(peer, code, os.path.join(here, code))
            out.setdefault("%s, %s" % (code, meaning), {})[peer.name] = first
            out.setdefault("%s, the instance sent again" % code, {})[peer.name] = again
        out.setdefault("%s, Rejection Withdrawn" % WITHDRAWN, {})[peer.name] = withdrawal(peer, os.path.join(here, WITHDRAWN))
    return out


# ---- storage commitment ----

def commitment_questions(p, dcm4chee, files, address):
    """{question: {archive: its answer}}: instances it holds, one it does not
    hold, and one named with another SOP class than its own (PS3.4 J.3.3). The
    reports come to one port: nopacs' over the loopback address, dcm4chee-arc's
    over the containers' gateway where that is another address (Linux)."""
    ct, mr = (next(f for f in files if f.name == n) for n in ("CT", "MR"))
    names = [os.path.basename(f.path) for f in (ct, mr)]
    missing = generate_uid()
    requests = {
        "two instances it holds": {"references": names},
        "an instance it does not hold": {"references": names[:1], "missing": [missing]},
        "an instance named with another SOP class": {"references": names[1:], "other_class": names[:1]},
    }
    out = {}
    for peer in peers(p, dcm4chee):
        for f in (ct, mr):
            peer.send(f.path)
        peer.settle()
        spec = {"host": "127.0.0.1", "port": peer.port, "aet": peer.aet, "files": [ct.path, mr.path], "requests": {
            q: dict(r, calling="PYNET", on="new", report_port=p.report_port, report_address="0.0.0.0" if address != "127.0.0.1" else address, wait=150) for q, r in requests.items()}}
        for q in requests:
            out.setdefault(q, {})[peer.name] = told(json.loads(commitment_scu.ask(spec, q)))
    return out


def told(answer):
    """A commitment's answer in a few words."""
    if answer["status"] != 0:
        return "N-ACTION %s" % (answer["refused"] or answer["status"])
    report = answer.get("report")
    if not report or "error" in report:
        return "no report"
    reasons = sorted({"%04XH" % f[2] for f in report["failed"]})
    said = "%d committed, %d failed%s" % (len(report["committed"]), len(report["failed"]), " (%s)" % ", ".join(reasons) if reasons else "")
    return said if report["transaction_matches"] else said + ", of another transaction"


def orthanc_commitment(orthanc, f, port, host):
    """Orthanc sends a file to nopacs and asks for its commitment."""
    ids = orthanc.load([f])
    orthanc.ask("PUT", "/modalities/nopacs", {"AET": "NOPACS", "Host": host, "Port": port, "AllowStorageCommitment": True})
    ok, said = orthanc.ask("POST", "/modalities/nopacs/store", {"Resources": [ids[f.sop]], "Synchronous": True, "StorageCommitment": True})
    if not ok:
        return str(said)[:200]
    return waited(lambda: orthanc.json("/storage-commitment/%s" % said["StorageCommitmentTransactionUID"]), lambda r: r["Status"] != "Pending",
                  lambda r: "%s, %d committed, %d failed" % (r["Status"].lower(), len(r.get("Success", [])), len(r.get("Failures", []))))


def dcm4chee_commitment(dcm4chee, study_uid):
    """dcm4chee-arc asks nopacs to commit to a study it sent before."""
    def request():
        status, said = dcm4chee.request("POST", "/aets/%s/rs/studies/%s/stgcmt/dicom:NOPACS" % (dcm4chee.aet, study_uid))
        return "" if status in (200, 202) else "HTTP %d %s" % (status, said[:200])
    why = insist(request)
    if why:
        return why

    def result():
        _, body = dcm4chee.request("GET", "/stgcmt?studyUID=" + study_uid, accept="application/json")
        return json.loads(body) if body.strip() else []
    return waited(result, lambda r: r and r[0]["status"] not in ("PENDING", "TO_SCHEDULE", "SCHEDULED", "IN PROCESS"),
                  lambda r: "%s, %s requested, %s failed" % (r[0]["status"].lower(), r[0]["requested"], r[0].get("failures", 0)))


def waited(ask, done, say, timeout=60):
    """Asks until done holds of the answer, at most timeout seconds."""
    deadline = time.time() + timeout
    while True:
        answer = ask()
        if done(answer):
            return say(answer)
        if time.time() > deadline:
            return "no report within %d s" % timeout
        time.sleep(0.5)
