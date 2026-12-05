# SPDX-License-Identifier: Apache-2.0
"""The group of the proof of keeping the archive whole where a send job
meets the archive as it is now, not as it was when the job was made: 200
instances sent to a DICOM peer of pynetdicom, slowed so a person's
corrections land while it runs: a series deleted before its unit begins, an
instance replaced in the unit being sent. What the peer received, by its own
count, against the job's failures and tallies.

  jobs  a 200-instance send meeting a delete and a replace
"""

import os
import time

from nopacs_scripts.dicom import sop_uids
from nopacs_scripts.interrupt import KeepingPeer, data_set
from nopacs_scripts.net import free_port
from nopacs_scripts.report import Failure
from nopacs_scripts.send import rewrite
from nopacs_scripts.sections.whole import tallies
from nopacs_scripts.sections.whole_refs import replace_by, corrected_copy
from nopacs_scripts.wholemore import failures, storescu, wait_job

SERIES, PER = 4, 50  # four series of fifty: 200 instances, four series


def revisions(p, tenant, jid):
    """The revision of each replaced instance the job sent, from the job's
    report (a send job records, with each send, the revision it carried; an
    instance never replaced is not listed)."""
    out, token = {}, ""
    while True:
        body = {"tenant": tenant, "id": jid, "pageSize": 500}
        if token:
            body["pageToken"] = token
        st, a = p.call("nopacs.v1.JobService/GetJobReport", body)
        if st != 200:
            raise Failure("GetJobReport: HTTP %d %s" % (st, a))
        for r in a.get("send", {}).get("revisions", []):
            out[r["sopInstanceUid"]] = int(r.get("revision", 0))
        token = a.get("nextPageToken", "")
        if not token:
            return out


def group_jobs(p):
    p.setup()
    p.m("setting", "set", "scrub.interval", "0", "--tenant", "lab")
    src = os.path.join(p.args.pydicom_corpus, "CT_small.dcm")
    files, _ = rewrite([src] * (SERIES * PER), os.path.join(p.work, "many"), "JOB-1", "Jobs^Many", series_of=lambda i: i // PER)
    n, out = storescu(p, p.raw_port, files)
    if n != len(files) or p.wait_held(len(files), timeout=150) != len(files):
        raise Failure("the scene: %d of %d answered success, %d held: %s" % (n, len(files), len(p.held()), out[-300:]))
    p.wait_receptions_ended()
    rows = {r["uid"]: r for r in p.held()}
    patient = next(iter(rows.values()))["patient"]
    by_file = dict(zip(sop_uids(files), files))
    peer = KeepingPeer(free_port())
    p.cleanups = [peer.stop]
    p.m("setting", "set", "sender.destinations", "127.0.0.1 ports=%d" % peer.port)
    # About 40 KB an instance at 128 KiB a second: a series of fifty takes about fifteen seconds.
    p.m("sender", "add", "lab", "peer", "--type", "dimse", "--host", "127.0.0.1", "--port", str(peer.port), "--called-aet", "PEER",
        "--calling-aet", "NOPACS", "--max-associations", "1", "--max-bytes-per-second", "128KiB", "--enabled", "--allow-identified")
    jid = p.mj("job", "create", "lab", "--sender", "peer", patient)["job"]["id"]
    deadline = time.time() + 60
    while time.time() < deadline and not peer.bytes:
        time.sleep(0.1)
    if not peer.bytes:
        raise Failure("the peer received nothing in 60 s")
    first = next(iter(peer.bytes))
    current = rows[first]["series"]
    series = sorted({r["series"] for r in rows.values()})
    # the series to delete: one none of whose instances has reached the peer
    with peer.lock:
        got_series = {rows[u]["series"] for u in peer.bytes if u in rows}
    gone = [s for s in series if s not in got_series and s != current][-1]
    gone_uids = {u for u, r in rows.items() if r["series"] == gone}
    dele = p.mj("correction", "delete", "lab", "%s/%s/%s" % (patient, rows[first]["study"], gone), "--reason", "consent withdrawn for one series",
                "--yes")["correction"]["id"]
    # the instance to replace: the last of the unit being sent, not yet received
    with peer.lock:
        pending = sorted((u for u, r in rows.items() if r["series"] == current and u not in peer.bytes), key=lambda u: files.index(by_file[u]))
    if not pending:
        raise Failure("the unit %s ended before the replace could be made; slow the sender" % current)
    target = pending[-1]
    corr = replace_by(p, p.raw_port, corrected_copy(by_file[target], os.path.join(p.work, "replaced.dcm")))
    with peer.lock:
        before_commit = target in peer.bytes
    job = wait_job(p, "lab", jid, timeout=170)
    t = tallies(job)
    fails = failures(p, "lab", jid)
    received = set(peer.bytes)
    copies = sum(len(v) for v in peer.bytes.values())
    stored = {r["uid"]: os.path.join(p.storage_root(), r["storage_key"]) for r in p.held()}
    r2 = [c for c in peer.bytes.get(target, []) if target in stored and c == data_set(stored[target])]
    wrong = [u for u, cs in peer.bytes.items() if u != target and (u not in stored or any(c != data_set(stored[u]) for c in cs))]
    counts = job.get("counts", {})
    p.note("the job: %s; counts %s; tallies %s; %d failures %s" % (job["state"], counts, t, len(fails),
                                                                  sorted({(f.get("reason") or f.get("code") or str(f)[:60]) for f in fails})[:4]))
    p.result("15 the peer holds every instance but the deleted series', each once and each the stored bytes (pynetdicom's own record, compared with the stored object's data set)",
             received == set(rows) - gone_uids and copies == len(received) and not wrong,
             "%d of %d instances received (%d copies); none of the %d of the series deleted before its unit; %d whose bytes differ from the stored object"
             % (len(received), len(rows) - len(gone_uids), copies, len(gone_uids & received) or len(gone_uids), len(wrong)),
             ["deleted and received: %s" % sorted(gone_uids & received)[:3], "missing: %s" % sorted(set(rows) - gone_uids - received)[:3]])
    name = "15 the instance replaced in the unit being sent reached the peer as its new revision"
    during = t.get("superseded_during_send", 0)
    got = peer.bytes.get(target, [])
    # The job's own record of the revision each send carried, read from its
    # report: revision 2 listed for the instance says the unit sent the new
    # revision, and the peer's copy must then be the .r2 data set.
    sent_rev = revisions(p, "lab", jid)
    recorded = sent_rev.get(target, 0)
    if recorded >= 2:
        p.result(name, len(r2) == 1 and recorded == 2,
                 "the job recorded revision %d for the instance; copies at the peer equal to the .r2 data set: %d of %d (replace %s)"
                 % (recorded, len(r2), len(got), corr.get("id", "")[-8:]))
    elif (before_commit or during) and got and not r2:
        # No revision 2 in the job's record, and the old revision at the
        # peer: the unit met the instance before the replace committed, so
        # the old revision was the current one when its transfer started and
        # sending it was right, whether the transfer had finished at the
        # replace (the peer's record already holds it) or was still going
        # (the job tallies superseded_during_send). This run cannot show the
        # new revision going out, so it is said as not shown rather than
        # passed; a strict run counts it. A run where the replace committed
        # before the instance's turn (neither sign) fails below with the
        # job's record that no revision 2 was sent.
        p.skip(name, "the unit met the instance before the replace committed (%d copy at the peer, %d tallied superseded_during_send, "
               "no revision 2 in the job's record), so this run shows the old revision going out, which is right then" % (len(got), during))
    else:
        p.result(name, False,
                 "the job recorded no revision 2 for the instance; copies equal to the .r2 data set: %d of %d (replace %s)"
                 % (len(r2), len(got), corr.get("id", "")[-8:]))
    # A job counts an instance deleted after it was made as refused, with a
    # failure DELETED_IN_ARCHIVE naming it (job.proto), and goes on.
    sent_said, refused = int(counts.get("instancesSent", 0)), int(counts.get("instancesRefused", 0))
    codes = {f.get("code", "") for f in fails}
    named = {v for f in fails for v in f.values() if isinstance(v, str) and v in rows}
    p.result("15 the job's counts and failures add up: sent, the peer's count, and refused, the deleted series, make the 200 the job named",
             job["state"] in ("JOB_STATE_DONE", "JOB_STATE_PARTIAL") and int(counts.get("instances", 0)) == SERIES * PER and sent_said == len(received)
             and refused == len(gone_uids) == len(fails) and codes == {"JOB_FAILURE_CODE_DELETED_IN_ARCHIVE"} and (not named or named == gone_uids),
             "state %s; instances %s = sent %d (the peer received %d) + refused %d (the series held %d); %d failures, codes %s, naming %s; tallies %s; delete %s"
             % (job["state"].replace("JOB_STATE_", "").lower(), counts.get("instances"), sent_said, len(received), refused, len(gone_uids), len(fails),
                sorted(codes), "the deleted series' instances" if named == gone_uids else "%d of them" % len(named), t or "none", dele[-8:]),
             ["job: %s" % {k: v for k, v in job.items() if k in ("counts", "tallies", "state")}, "a failure: %s" % (fails[:1],)])


GROUPS = {"jobs": group_jobs}
