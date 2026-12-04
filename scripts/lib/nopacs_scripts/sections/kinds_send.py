# SPDX-License-Identifier: Apache-2.0
"""The fifth check of every kind: what the DICOM peers were sent.

Two pynetdicom peers run beside the server, and the receiver that takes
files as received forwards every reception to both. One accepts every
storage SOP class in every transfer syntax; the other only in the two
uncompressed little endian syntaxes, as a modality or an old archive might.
What each was sent is read as it came off the wire: the data set bytes of
every C-STORE.

For the first peer the data set must be the stored file's, byte for byte
(the server sends the stored bytes, never a re-encoding). For the second a
file in an uncompressed syntax must equal the stored one too; a file in a
compressed syntax is either sent in a syntax the peer takes (when the server
converts it) or listed by its job as refused, with the code and the syntax
named, never sent wrong and never silently dropped.
"""

import os
import threading
import time

from pydicom.uid import AllTransferSyntaxes, ExplicitVRLittleEndian, ImplicitVRLittleEndian
from pynetdicom import AE, AllStoragePresentationContexts, evt
from pynetdicom.sop_class import Verification

from nopacs_scripts.send import split_part10
from nopacs_scripts.sections.kinds_common import label, stored_bytes
from nopacs_scripts.wholemore import failures

UNCOMPRESSED = (ImplicitVRLittleEndian, ExplicitVRLittleEndian)


class Receiver:
    """A C-STORE SCP of pynetdicom keeping the data set bytes of every
    instance as it came, by SOP Instance UID: {uid: [bytes, ...]}."""

    def __init__(self, port, aet, syntaxes=None):
        self.port, self.aet = port, aet
        self.syntaxes = list(syntaxes) if syntaxes else list(AllTransferSyntaxes)
        self.bytes, self.syntax = {}, {}
        self.lock = threading.Lock()
        self.server = None

    def start(self):
        ae = AE(ae_title=self.aet)
        ae.add_supported_context(Verification)
        for cx in AllStoragePresentationContexts:
            ae.add_supported_context(cx.abstract_syntax, self.syntaxes)
        self.server = ae.start_server(("127.0.0.1", self.port), block=False,
                                      evt_handlers=[(evt.EVT_C_STORE, self._store), (evt.EVT_C_ECHO, lambda e: 0x0000)])

    def stop(self):
        if self.server is not None:
            self.server.shutdown()
            self.server = None

    def _store(self, event):
        uid = str(event.request.AffectedSOPInstanceUID)
        with self.lock:
            self.bytes.setdefault(uid, []).append(event.request.DataSet.getvalue())
            self.syntax[uid] = str(event.context.transfer_syntax)
        return 0x0000

    def wait_for(self, uids, timeout=180):
        """Waits until every UID has come, up to timeout seconds; returns
        the ones that have not."""
        deadline = time.time() + timeout
        while time.time() < deadline:
            with self.lock:
                missing = [u for u in uids if u not in self.bytes]
            if not missing:
                return []
            time.sleep(0.5)
        return missing


def start_peers(p):
    """Starts the two peers, registers their stop with the run, and returns
    them as (accepts all, accepts uncompressed only)."""
    full = Receiver(p.peer_port, "PEER")
    narrow = Receiver(p.narrow_port, "NARROW", UNCOMPRESSED)
    full.start()
    narrow.start()
    p.cleanups += [full.stop, narrow.stop]
    p.peers = (full, narrow)
    return full, narrow


def job_failures(p):
    """{SOP Instance UID: [failure, ...]} of every forwarding job of the
    tenant, as the API lists them."""
    out = {}
    for job in p.mj("job", "list", "lab", "--all").get("jobs", []):
        if job.get("send", {}).get("sender") not in ("peer", "narrow"):
            continue
        for f in failures(p, "lab", job["id"]):
            f["sender"] = job["send"]["sender"]
            out.setdefault(f.get("instanceId", ""), []).append(f)
    return out


def sent(p, k):
    """What the two peers were sent for each raw instance of the kind."""
    full, narrow = p.peers
    bad, notes = [], []
    fails = p.failures_by_uid
    for e, o in k.subjects("raw"):
        if o["state"] != "archived":
            continue
        name = os.path.basename(e["source"])
        want = split_part10(stored_bytes(o))[1]
        got = full.bytes.get(e["sop"])
        if not got:
            bad.append("%s: the open peer was sent nothing (%s)" % (name, fails.get(e["sop"], "no failure listed")))
        elif any(b != want for b in got):
            bad.append("%s: the open peer got %d bytes, the stored data set is %d" % (name, len(got[0]), len(want)))
        got = narrow.bytes.get(e["sop"])
        compressed = e["syntax"] not in UNCOMPRESSED + ("1.2.840.10008.1.2.2",)
        if got:
            if not compressed and any(b != want for b in got):
                bad.append("%s: the narrow peer got other bytes than the stored ones" % name)
            notes.append("%s to the narrow peer in %s" % (name, full_syntax(narrow, e["sop"])))
        else:
            named = [f for f in fails.get(e["sop"], []) if f["sender"] == "narrow"]
            if not compressed:
                bad.append("%s: the narrow peer was sent nothing though the syntax is uncompressed" % name)
            elif not named or not (named[0].get("transferSyntaxUid") or named[0].get("detail")):
                bad.append("%s: refused by the narrow peer with no failure naming it (%s)" % (name, named))
            else:
                notes.append("%s refused by the narrow peer: %s %s" % (name, named[0].get("code"), named[0].get("detail")))
    p.result(label(k, 5, "sent to two DICOM peers"), not bad, "; ".join(notes)[:420] or "sent whole to the open peer", bad)


def full_syntax(peer, sop):
    return peer.syntax.get(sop, "?").replace("1.2.840.10008.1.2", "")
