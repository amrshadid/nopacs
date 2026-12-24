# SPDX-License-Identifier: Apache-2.0
"""Check that an installation on Postgres survives the loss of its host, a
person starting a second server, with tools that are not nopacs.

Two hosts are made on this machine. The first holds a server, a master and a
tenant on Postgres, and a directory storage both hosts reach; the second holds
a streaming replica of that Postgres server (pg_basebackup) and a data
directory with a copy of the key file, the installation's id and the TLS files.
dcmtk's storescu sends studies; while a send is under way the first host's
server and its Postgres are killed (SIGKILL). Then the replica is promoted and
a server started on the second host. Each case is one such loss:

  in-step      the replica streams, asynchronously, when the host is lost
  synchronous  every commit waits for the replica (synchronous_standby_names)
  behind       the replica had stopped receiving some seconds before

each with the first host's incoming area lost with it, and moved to the second
host as a shared volume is. For every case: the seconds from the kill to the
first study read and received; where each file storescu saw acknowledged is now
(archived, held or lost), the archived ones compared with those sent by
pydicom; the old key, the rebuild's comparison of catalog and storage, the
label of a de-identified patient. Then the first host comes back by mistake,
in three ways: before and after the second took the storage's owner record
further, and with the second host's database.

Each check prints one line, "ok" or "FAIL" with what it saw; the exit status is
1 when one failed, and the work directory is then kept.
"""

import argparse
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time

from pydicom import dcmread

from nopacs_scripts.checks.upgrade import fill, patient_of, same_study, shasum
from nopacs_scripts.net import free_port
from nopacs_scripts.paths import ROOT
from nopacs_scripts.proc import build_binaries
from nopacs_scripts.proof import machine
from nopacs_scripts.report import Failure
from nopacs_scripts.sections.whole import quarantine
from nopacs_scripts.standby import Host, Pair, Send, say, whereabouts
from nopacs_scripts.upgrade import TENANT
from nopacs_scripts.whole import make_study

COPIED = ("key", "installation", "tls")  # what the second host's data directory is given beforehand
CASES = [(replication, incoming) for replication in ("in-step", "synchronous", "behind") for incoming in ("lost", "shared")]


def send_new(p, to, name, pid, n=1):
    """Sends one new study of n files to the raw receiver of a host; returns
    the files answered success."""
    files = make_study(p.args.corpus, p.studies, name, pid, ["CT_small.dcm"] * n)
    got, out = to.storescu(to.raw_port, files)
    if got != n:
        raise Failure("%d of %d files of %s were answered success: %s" % (got, n, pid, out[-400:]))
    return files


def add_tls(p):
    """A third receiver, whose certificate is in the data directory."""
    folder = os.path.join(p.data, "tls", TENANT)
    os.makedirs(folder, mode=0o700, exist_ok=True)
    subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2", "-subj", "/CN=archive", "-keyout", os.path.join(folder, "key.pem"),
                    "-out", os.path.join(folder, "cert.pem")], check=True, capture_output=True, timeout=60)
    os.chmod(os.path.join(folder, "key.pem"), 0o600)
    p.m("setting", "set", "receiver.ports", "%d,%d,%d" % (p.raw_port, p.deid_port, p.tls_port), "--tenant", TENANT)
    p.m("receiver", "add", TENANT, "secure", "--storage", "main", "--port", str(p.tls_port), "--aet", "ARCHIVE", "--allow-aet", "STORESCU", "--as-received",
        "--tls-certificate-file", "cert.pem", "--tls-private-key-file", "key.pem", "--enabled")


def prepare(p, replication):
    """The two hosts before the loss: the second server's data directory, and
    an attempt to start it too early. Returns the second host."""
    # One tenant: the takeover is proven on the installation the upgrade
    # starts from, without the upgrade's second tenant and its storages.
    fill(p, second=False)
    add_tls(p)
    p.wait_receivers(("raw", "deid", "secure"))
    q = p.second(COPIED)
    before = untouched(p.storage_root())
    code, said = q.refused()
    p.result("the second server, started while its Postgres is still a replica, refuses and changes nothing on the storage",
             code not in (None, 0) and untouched(p.storage_root()) == before, "exit %s: %s" % (code, said))
    if replication == "behind":
        p.pair.cut()
    return q


def replica_gone(p):
    """Synchronous replication with no replica to wait for."""
    p.pair.cut()
    files = make_study(p.args.corpus, p.studies, "Cut^Off", "CU-1", ["CT_small.dcm"] * 3)
    send = Send(p, p.raw_port, files)
    time.sleep(8)
    waiting = len(send.acknowledged()), send.process.poll() is None
    p.pair.mend()
    done = len(send.end())
    p.result("synchronous, with the replica stopped: a sender waits with nothing acknowledged, and goes on when the replica is back",
             waiting == (0, True) and done == 3, "after 8 s %d of 3 files acknowledged, the send %s; with the replica back %d" %
             (waiting[0], "waiting" if waiting[1] else "ended", done))
    p.wait_receptions_ended(expected=5)


def lose_the_host(p, q, shared):
    """Sends, kills the first host in the middle of it, and starts the second;
    returns the files of each kind and the seconds."""
    c = argparse.Namespace()
    _, c.new_label, _ = patient_of(p, make_study(p.args.corpus, p.studies, "New^Patient", "NE-1", ["CT_small.dcm"]))
    c.recent = send_new(p, p, "Recent^Study", "RE-1", 6)
    p.wait_receptions_ended(expected=6)
    waiting = send_new(p, p, "Waiting^Study", "WA-1", 10)
    stream = [f for i in range(3) for f in make_study(p.args.corpus, p.studies, "Stream^%d" % i, "ST-%d" % i, ["CT_small.dcm"] * 60)]
    send = Send(p, p.raw_port, stream)
    send.until(80)
    kill = subprocess.Popen([p.pair.docker, "kill", "-s", "KILL", p.pair.first], stdout=subprocess.DEVNULL)
    began = time.time()
    p.kill9()
    kill.wait(60)
    c.flight = waiting + send.end()
    if shared:
        shutil.move(os.path.join(p.data, "incoming"), os.path.join(q.data, "incoming"))
    p.pair.promote()
    c.promoted = time.time() - began
    q.serve()
    state, why = q.ready()
    code, wrong = same_study(q, p.mixed)
    c.read = time.time() - began
    q.wait_receivers()
    c.later = send_new(p, q, "Later^Study", "LA-1")
    c.received = time.time() - began
    p.result("the promoted replica and the second server serve: a study read with the old key is the one sent, and a new one is received",
             state == "ready" and code == 200 and not wrong, "tenant %s %s; HTTP %d, differences: %s; after the kill: promoted %.1f s, read %.1f s, received %.1f s" %
             (state, why, code, wrong or "none", c.promoted, c.read, c.received))
    q.settle()
    return c


def compare(q):
    """What a rebuild that only compares says of the catalog and the storage:
    (its state, the kinds of row that differ)."""
    job = q.job(TENANT, "rebuild", dict(q.db.rebuild, mode="REBUILD_JOB_MODE_COMPARE"))
    return job["state"], sorted(t["key"][len("differs|"):] for t in job.get("tallies", []) if t["key"].startswith("differs|"))


def count(p, q, c, replication, shared):
    """Where the acknowledged files are."""
    early = whereabouts(q, p.raw + p.mixed + c.recent)
    c.archived, c.where = whereabouts(q, c.recent), whereabouts(q, c.flight)
    whole = not early["different"] and not early["lost"] and (replication == "behind" or not early["uncatalogued"])
    p.result("every file archived before the loss is on the storage as it was sent (pydicom)" + ("" if replication == "behind" else ", and in the catalog"), whole, say(early))
    # Which of the files were archived at the kill is read from the promoted
    # catalog, not from the order they were sent in: a slow runner archives
    # more of them before the kill than a fast one. A file whose bytes reached
    # the storage and whose row did not is its own outcome, neither archived
    # nor lost; a rebuild that replaces the catalog takes it in, and a compare
    # rebuild lists it (catalog below).
    detail = "%d files acknowledged at the kill: %s" % (len(c.flight), say(c.where))
    names = {f.get("sopInstanceUid") for f in quarantine(q, "incoming-lost")}
    # In the order they were sent: whereabouts keeps the order of c.flight.
    listed = [dcmread(f, stop_before_pixels=True).SOPInstanceUID in names for f in c.where["lost"]]
    c.named = sum(listed)
    if not shared:
        accounted = sum(len(c.where[k]) for k in ("archived", "uncatalogued", "held", "lost"))
        # Each file is accounted as exactly one outcome, and every lost file
        # is listed in the quarantine as incoming lost but the last ones sent:
        # a sender is answered once its file is durable in the incoming area,
        # and its row is written with the next batch (at most the batch
        # interval later), so the files of the last moment before the kill
        # have no row to name them by. A file not named before one that is
        # named is one the server lost and never named, which this check is
        # for.
        tail = listed.index(False) if False in listed else len(listed)
        p.result("with the incoming area lost, each acknowledged file is archived, on the storage but not in the catalog, held or lost (every lost one listed in quarantine as incoming lost, but the last moment's), and none is different",
                 not c.where["different"] and accounted == len(c.flight) and not any(listed[tail:]),
                 detail + "; %d of the lost are listed in quarantine as incoming lost, the %d not listed the last sent" % (c.named, len(listed) - c.named)
                 if not any(listed[tail:]) else detail + "; %d of the lost are listed in quarantine as incoming lost; one not listed was sent before one that is" % c.named)
    elif replication == "synchronous":
        p.result("with the incoming area kept, no acknowledged file is lost", not c.where["lost"] and not c.where["different"], detail)
    else:
        kept = not c.where["lost"] and not c.where["different"]
        removed = [x for x in q.log() if "the incoming area was reconciled" in x]
        p.result("with the incoming area kept, a file whose row the replica lacks is not removed at the start", kept,
                 detail + ("" if kept else "; the start's log: %s" % (removed[:1] or "nothing")))
    held = [h for h in quarantine(q) if h["id"] == p.quarantined[0]["id"]]
    there = p.quarantined[0]["sha256"] in shasum(os.path.join(q.data, "incoming")).values()
    p.result("the file in quarantine before the loss keeps its record, and its bytes only with the incoming area", len(held) == 1 and there == shared,
             "%d record, its bytes %s" % (len(held), "there" if there else "gone"))


def catalog(p, q, c, replication):
    """The catalog against the storage, and the labels of patients."""
    state, differs = compare(q)
    if replication == "behind":
        p.result("a replica that was behind leaves studies on the storage that the catalog lacks; a comparison shows it", state == "JOB_STATE_DONE" and "instances|added" in differs,
                 "job %s; %s; differences in: %s" % (state, say(c.archived), ", ".join(differs)))
        q.m("job", "rebuild", TENANT, "--mode", "replace", "--scratch-schema", "rebuild", "--yes", "--wait")
        c.archived = whereabouts(q, c.recent)
        state, differs = compare(q)
        p.result("a rebuild that replaces the catalog brings them back", len(c.archived["archived"]) == len(c.recent) and not differs, say(c.archived))
    else:
        # The files of the loss that reached the storage and not the catalog
        # are the one difference a compare rebuild may list, and it must.
        extra = c.where["uncatalogued"]
        agrees = not differs if not extra else differs == ["instances|added"]
        p.result("the catalog agrees with what the storage holds (a compare rebuild)" + (", but for the %d files of the loss that it lacks" % len(extra) if extra else ""),
                 state == "JOB_STATE_DONE" and agrees, "job %s; differences: %s" % (state, differs or "none"))
    for who, name, pid, was in (("seen long before", "Gamma^Three", "GA-3", p.pseudonym), ("first seen just before the loss", "New^Patient", "NE-1", c.new_label)):
        _, label, _ = patient_of(q, make_study(p.args.corpus, p.studies, name, pid, ["CT_small.dcm"]))
        p.result("a de-identified patient %s keeps its label" % who, label == was, "%s before, %s after" % (was, label))


ALIVE = ".owner-alive.json"


def untouched(root):
    """What a server that may not write the storage must leave as it was:
    the SHA-256 of every file but the liveness record, and the run that
    wrote that record. The server that holds the storage rewrites the
    record each minute, so its bytes may change; only its writer may not."""
    files = {k: v for k, v in shasum(root).items() if not k.endswith(os.sep + ALIVE)}
    runs = []
    for d, _, names in os.walk(root):
        if ALIVE in names:
            with open(os.path.join(d, ALIVE), encoding="utf-8") as f:
                runs.append(json.load(f).get("run"))
    return files, sorted(runs)


def take_further(p, q):
    """The second host takes the storage's owner record further: an export of
    the tenant, which is thrown away, and a reclaim."""
    q.settle()
    began = time.time()
    out, key = (os.path.join(q.work, n) for n in ("handoff.export", "handoff.key"))
    q.m("tenant", "export", TENANT, "--out", out, "--key-out", key)
    os.remove(out)
    os.remove(key)
    q.m("tenant", "reclaim", TENANT)
    state, why = q.ready()
    took = time.time() - began
    q.wait_receivers()
    again = send_new(p, q, "After^Reclaim", "AF-1")
    q.settle()
    where, (code, wrong) = whereabouts(q, again), same_study(q, p.mixed)
    p.result("an export and a reclaim on the second host end with the tenant ready, its key good and its receivers up", state == "ready" and len(where["archived"]) == 1 and code == 200
             and not wrong, "%s %s after %.1f s; a new study: %s; a read: HTTP %d" % (state, why, took, say(where), code))


def back_fenced(p, q):
    """The first server started again with its own Postgres, after the second
    took the owner record further."""
    take_further(p, q)
    before = untouched(p.storage_root())
    p.pair.first_again()
    p.serve()
    state, why, took = p.until_fenced()
    code = p.curl("/tenants/%s/dicom-web/studies" % TENANT)[0]
    time.sleep(8)
    p.result("the first server, started again afterwards, finds its tenant fenced: it serves nothing of it and writes nothing to the storage",
             state == "fenced" and code not in (200, 204) and untouched(p.storage_root()) == before, "%s after %.0f s: %s; a read: HTTP %d" % (state, took, why, code))


def back_writing(p, q):
    """The first server started again with its own Postgres before the second
    took the owner record further: what it may do to the shared storage."""
    p.pair.first_again()
    p.serve()
    state, why = p.ready()
    # Both hosts are this machine, where the second server has the port: on a
    # host of its own the first would listen on the one it had.
    port = p.tls_port + 1 if p.tls_port < 65000 else p.tls_port - 1
    p.m("setting", "set", "receiver.ports", "%d,%d,%d,%d" % (p.raw_port, p.deid_port, p.tls_port, port), "--tenant", TENANT)
    p.m("receiver", "update", TENANT, "raw", "--port", str(port))
    was, p.raw_port = p.raw_port, port
    p.wait_receivers(("raw",))
    stray = send_new(p, p, "Stray^Study", "SY-1", 3)
    p.settle()
    p.raw_port = was
    one, two = whereabouts(p, stray), whereabouts(q, stray)
    differs = compare(q)[1]
    p.result("WARNED OF: the first server, started again before that, is not refused: both write the storage, and the second's catalog lacks what the first took",
             state == "ready" and len(one["archived"]) == 3 and len(two["uncatalogued"]) == 3 and "instances|added" in differs,
             "the first's tenant: %s %s; 3 files sent to it: by its own catalog %s; by the second's: %s" % (state, why, say(one), say(two)))
    take_further(p, q)
    state, why, took = p.until_fenced()
    p.result("the second host's export and reclaim stop it while it runs", state == "fenced", "%s after %.0f s: %s" % (state, took, why))
    q.m("job", "rebuild", TENANT, "--mode", "replace", "--scratch-schema", "rebuild", "--yes", "--wait")
    two = whereabouts(q, stray)
    p.result("a rebuild that replaces the second's catalog then takes in what the first had written", len(two["archived"]) == 3, say(two))


def back_same_database(p, q):
    """The first server started again with the second host's Postgres, as when
    the databases' address is a name that moved: the two are one
    installation, and nothing tells them apart."""
    files = send_new(p, q, "Shared^Database", "SD-1", 10)
    p.port = p.pair.second_port
    p.serve()
    state, why = p.ready()
    q.settle()
    p.settle()
    where, sent = whereabouts(q, files), set(shasum(os.path.join(q.data, "incoming")).values())
    left = sum(1 for f in quarantine(q, "incoming-lost") if f["sha256"] in sent)
    take_further(p, q)
    time.sleep(35)  # the owner record is looked at every 30 seconds
    after = p.ready()[0], q.ready()[0]
    p.result("WARNED OF: the first server, started again on the second's database, is not refused, and an export and a reclaim do not stop it",
             state == "ready" and after == ("ready", "ready"), "its tenant: %s %s, later %s; 10 files sent to the second just before: %s; %d listed as incoming lost "
             "though their bytes are in the second's incoming area; the first's log says so of %d" %
             (state, why, after[0], say(where), left, sum("incoming copy is gone" in x for x in p.log())))


def needed(p, q):
    """What the start says when a file of the second host's data directory is missing."""
    q.stop()
    r = p.second(())
    r.data, r.logs = os.path.join(p.work, "third"), 80
    r.fill_data(p.data, ("installation", "tls"))
    code, said = r.refused()
    p.result("without the key file the second server refuses", code not in (None, 0) and "key file" in said, "exit %s: %s" % (code, said))
    r.fill_data(p.data, ("key", "tls"))
    code, said = r.refused()
    p.result("without the file installation it refuses", code not in (None, 0) and "no installation id" in said, "exit %s: %s" % (code, said))
    other = os.path.join(p.work, "other")
    subprocess.run([p.sbin, "--data-dir", other, "init"], check=True, capture_output=True, timeout=60)
    r.fill_data(p.data, ("installation", "tls"))
    shutil.copy2(os.path.join(other, "key"), r.data)
    code, said = r.refused()
    p.result("with another installation's key file it refuses", code not in (None, 0) and "key file" in said, "exit %s: %s" % (code, said))
    r.fill_data(p.data, ("key", "installation"))
    r.serve()
    r.wait_receivers()
    time.sleep(2)
    doc = r.mj("receiver", "show", TENANT, "secure")
    health = doc.get("receiver", doc).get("health", {})
    p.result("without the TLS files it serves, and a receiver that uses them is down", health.get("state") == "RECEIVER_STATE_DOWN", "%s" % health)
    r.stop()
    r.fill_data(p.data, COPIED)
    r.serve()
    r.wait_receivers(("raw", "deid", "secure"))
    p.result("with the three it serves, every receiver up", True, "key, installation, tls")
    r.stop()


AFTER = {("in-step", "lost"): back_same_database, ("in-step", "shared"): back_writing, ("synchronous", "lost"): needed, ("synchronous", "shared"): back_fenced,
         ("behind", "shared"): back_fenced}


def one(args, programs, replication, incoming):
    """One loss of the host; returns (checks failed, its line of the table)."""
    print("== %s, incoming %s" % (replication, incoming), flush=True)
    pair, p, q, whole = Pair(args.docker, args.image), None, None, False
    try:
        pair.start()
        p = Host(args, programs, pair)
        p.tls_port = free_port()
        line = pair.follow(replication == "synchronous")
        want = "sync" if replication == "synchronous" else "async"
        p.result("the replica streams from the first host's Postgres (pg_stat_replication)", line == "second: streaming, " + want, line)
        q = prepare(p, replication)
        if (replication, incoming) == ("synchronous", "lost"):
            replica_gone(p)
        c = lose_the_host(p, q, incoming == "shared")
        count(p, q, c, replication, incoming == "shared")
        catalog(p, q, c, replication)
        if (replication, incoming) in AFTER:
            AFTER[replication, incoming](p, q)
        whole = not p.counts["FAIL"]
        row = "%-12s %-7s %5.1f %5.1f %9.1f   %4d %9d %13d %5d %5d   %s" % (replication, incoming, c.promoted, c.read, c.received, len(c.flight), len(c.where["archived"]),
                                                                            len(c.where["uncatalogued"]), len(c.where["held"]), len(c.where["lost"]), c.named)
        return p.counts["FAIL"], row
    finally:
        for host in (p, q):
            if host:
                host.stop()
        pair.close()
        if p and whole:
            shutil.rmtree(p.work)
        elif p:
            print("the work directory is kept: %s" % p.work, flush=True)


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--go", default="go")
    ap.add_argument("--dcmtk", default="", help="the directory of dcmtk's programs; default: the PATH")
    ap.add_argument("--docker", default="docker", help="the docker program, which runs both Postgres servers")
    ap.add_argument("--image", default="postgres:18", help="the Postgres image")
    ap.add_argument("--corpus", default=os.path.join(ROOT, "internal", "receive", "testdata"), help="a directory that holds CT_small.dcm and MR_small.dcm")
    ap.add_argument("--work", default="/tmp", help="where the work directories are made; a short path, since a socket's path is bounded")
    ap.add_argument("--case", action="append", metavar="REPLICATION,INCOMING", help="run this case alone, such as synchronous,shared; repeat for more")
    args = ap.parse_args(argv)
    args.python = sys.executable
    for tool in ("shasum", "curl", "openssl", args.docker, os.path.join(args.dcmtk, "storescu")):
        if not shutil.which(tool):
            raise Failure("check-standby: %s is needed" % tool)
    cases = [tuple(c.split(",")) for c in args.case or []] or CASES
    for c in cases:
        if c not in CASES:
            raise Failure("check-standby: no case %s; the cases are: %s" % (",".join(c), "; ".join(map(",".join, CASES))))
    programs = tempfile.mkdtemp(prefix="build.", dir=args.work)
    failed, rows = 0, []
    try:
        build_binaries(args.go, os.path.join(programs, "nopacs"), os.path.join(programs, "nopacs-server"), cwd=ROOT)
        for c in cases:
            bad, row = one(args, programs, *c)
            failed += bad
            rows.append(row)
    finally:
        shutil.rmtree(programs)
    print("\nSeconds from the kill, and the files acknowledged by the kill, by where each is now (%s):" % machine())
    print("replication  incoming promoted read received  files  archived not-in-catalog  held  lost   of them listed as lost")
    print("\n".join(rows), flush=True)
    print("%d checks failed" % failed)
    return 1 if failed else 0
