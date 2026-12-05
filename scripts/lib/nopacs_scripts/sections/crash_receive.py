# SPDX-License-Identifier: Apache-2.0
"""A server killed with signal 9 right after it answered success, over a real
C-STORE association and a real STOW-RS request, then started again.

A receiver answers success only once the file is whole and synced in the
server's incoming area; the promise to a sender is that it may delete its copy
from then on, whatever happens to the server. This part of section 7 of
scripts/prove/run.sh tests that promise from outside, with the real binaries
and tools that are not NoPACs:

  * dcmtk's storescu sends four public CT files in one association; the
    moment it reports the fourth success the server gets SIGKILL;
  * curl sends the same kind of study in one multipart STOW-RS request; the
    moment it has the answer, whose Referenced SOP Sequence (0008,1199) names
    the instances kept, the server gets SIGKILL;
  * the server is started again; what it answered success for must end
    archived exactly once, or held in quarantine with its bytes, with no
    reception left unfinished and no half-made file left in the incoming
    area;
  * the same files are sent again after the restart and must be answered
    success and archived once.

The server is killed well before the receivers' quiet period ends, so nothing
has been archived at the kill: the files are only in the incoming area, which
is what the checks read (the files, by their SHA-256) before the restart.
The installation has its own data directory and its own server, started and
killed here, so nothing else in the run depends on it.
"""

import argparse
import hashlib
import json
import os
import signal
import subprocess
import time
import uuid

import pydicom
from pydicom.uid import generate_uid

from nopacs_scripts import read as rk
from nopacs_scripts.net import free_port
from nopacs_scripts.proc import store_successes
from nopacs_scripts.sections.reading import comparable, make_key, wait_up
from nopacs_scripts.sections.steps import Work

TENANT = "kr"
FILES_PER_SEND = 4
# The receivers' quiet period: the kill must land well inside it.
QUIET_SECONDS = 5
# The longest the checks wait for a condition (an upper bound, never a delay).
WAIT = 120
TERMINAL = ("RECEPTION_STEP_DONE", "RECEPTION_STEP_FAILED")


class CrashState(rk.State):
    """The crash installation's state: the same as the reading installation's,
    in a directory of its own."""

    def __init__(self, work):
        super().__init__(work)
        self.dir = os.path.join(work.path, "kr-state")
        self.path = os.path.join(self.dir, "state.json")
        self.d = {}
        os.makedirs(os.path.join(self.dir, "keys"), mode=0o700, exist_ok=True)


class Server:
    """The server of the crash installation: started, killed and started
    again here. A server left running when this part stops is ended."""

    def __init__(self, state, sbin, cert, key, log):
        self.state, self.sbin, self.cert, self.key, self.log = state, sbin, cert, key, log
        self.proc = None

    def start(self):
        """Starts the server and returns once its local socket answers the
        health check, or raises RuntimeError when it exits or does not
        answer within 30 s."""
        with open(self.log, "ab") as log:
            self.proc = subprocess.Popen([self.sbin, "serve", "--data-dir", self.state["data"], "--listen", "127.0.0.1:%d" % self.state["port"],
                                          "--tls-cert", self.cert, "--tls-key", self.key], stdout=log, stderr=log)
        sock = os.path.join(self.state["data"], "run", "nopacs.sock")
        deadline = time.time() + 30
        while time.time() < deadline:
            if self.proc.poll() is not None:
                raise RuntimeError("the server exited with status %s" % self.proc.returncode)
            if os.path.exists(sock) and self.healthy(sock):
                return
            time.sleep(0.05)
        raise RuntimeError("the server did not answer its health check in 30 s")

    @staticmethod
    def healthy(sock):
        c = rk.UnixHTTP(sock, timeout=2)
        try:
            c.request("POST", "/grpc.health.v1.Health/Check", "{}", {"Content-Type": "application/json"})
            return c.getresponse().status == 200
        except OSError:
            return False
        finally:
            c.close()

    def kill(self):
        """SIGKILL, and the time it was sent (monotonic)."""
        os.kill(self.proc.pid, signal.SIGKILL)
        at = time.monotonic()
        self.proc.wait()
        return at

    def stop(self):
        if self.proc is not None and self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(timeout=20)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait()


def sha256_of(path):
    with open(path, "rb") as f:
        return hashlib.sha256(f.read()).hexdigest()


def make_study(state, name):
    """FILES_PER_SEND files of one new study, made from the public CT files
    with new UIDs, nothing else changed. Returns [(path, SOP Instance UID,
    SHA-256 of the file)] and the study's UID."""
    out = os.path.join(state.dir, "files-" + name)
    os.makedirs(out, exist_ok=True)
    study, series, files = str(generate_uid()), str(generate_uid()), []
    sources = [n for n in rk.SENT if n.startswith("ct5n")][:FILES_PER_SEND]
    for i, src in enumerate(sources):
        ds = pydicom.dcmread(os.path.join(rk.CORPUS, src))
        ds.StudyInstanceUID, ds.SeriesInstanceUID = study, series
        ds.SOPInstanceUID = ds.file_meta.MediaStorageSOPInstanceUID = generate_uid()
        path = os.path.join(out, "%02d.dcm" % i)
        ds.save_as(path, enforce_file_format=True)
        files.append((path, str(ds.SOPInstanceUID), sha256_of(path)))
    return files, study


def setup(state, args, server):
    """The tenant, storages, keys and the two receivers; raises RuntimeError
    when a command fails or a receiver does not come up."""
    rk.cli_ok(state, "setting", "set", "storage.directory-roots", "fast=" + state.d["roots"])
    rk.cli_ok(state, "setting", "set", "storage.reserve", "1%,1GiB")
    reader, writer = make_key(state, "reader"), make_key(state, "writer")
    rk.cli_ok(state, "tenant", "create", TENANT)
    dimse_port = free_port()
    rk.cli_ok(state, "setting", "set", "receiver.ports", str(dimse_port), "--tenant", TENANT)
    rk.cli_ok(state, "setting", "set", "receiver.allow-as-received", "true", "--tenant", TENANT)
    for storage in ("main", "web"):
        rk.cli_ok(state, "storage", "add", TENANT, storage, "--type", "dir", "--root", "fast", "--path", storage)
    rk.cli_ok(state, "receiver", "add", TENANT, "scanner", "--storage", "main", "--port", str(dimse_port), "--aet", "ARCHIVE",
              "--allow-aet", "STORESCU", "--quiet-period", "%ds" % QUIET_SECONDS, "--enabled")
    rk.cli_ok(state, "grant", "set", reader, "--role", "reader", "--tenant", TENANT)
    rk.cli_ok(state, "grant", "set", writer, "--role", "writer", "--tenant", TENANT)
    rk.cli_ok(state, "receiver", "add", TENANT, "web", "--type", "stow", "--storage", "web", "--allow-key", writer,
              "--quiet-period", "%ds" % QUIET_SECONDS, "--enabled")
    for r in ("scanner", "web"):
        if not wait_up(state, TENANT, r):
            raise RuntimeError("receiver %s is not up" % r)
    state.d["dimse_port"] = dimse_port
    state.save()


def incoming_files(state, receiver):
    """The files under a receiver's directory in the tenant's incoming area:
    [(path, name)]."""
    out = []
    for root, _, names in os.walk(os.path.join(state["data"], "incoming", TENANT, receiver)):
        out += [(os.path.join(root, n), n) for n in names]
    return out


def send_dimse(server, state, storescu, files):
    """Sends the files in one association with storescu and kills the server
    the moment the last success is read. Returns (successes read, ms from
    that line to the kill, storescu's exit status, its last lines)."""
    cmd = [storescu, "-v", "-R", "-aet", "STORESCU", "-aec", "ARCHIVE", "127.0.0.1", str(state["dimse_port"]), *[f[0] for f in files]]
    p = subprocess.Popen(cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    seen, lines, ms = 0, [], None
    try:
        for line in p.stdout:
            lines.append(line.rstrip())
            if store_successes(line):
                seen += 1
                if seen == len(files):
                    at = time.monotonic()
                    ms = (server.kill() - at) * 1000
                    break
        rest, _ = p.communicate(timeout=60)
        lines += rest.splitlines()
    except subprocess.TimeoutExpired:
        p.kill()
        p.communicate()
    return seen, ms, p.returncode, lines[-6:]


def stow_body(files):
    """A STOW-RS request body, one part a file (PS3.18 10.5.1.1)."""
    boundary = uuid.uuid4().hex
    parts = b""
    for path, _, _ in files:
        with open(path, "rb") as f:
            parts += b"--" + boundary.encode() + b"\r\nContent-Type: application/dicom\r\n\r\n" + f.read() + b"\r\n"
    return parts + b"--" + boundary.encode() + b"--\r\n", 'multipart/related; type="application/dicom"; boundary=' + boundary


def stow_answer(text):
    """The SOP Instance UIDs in the Referenced SOP Sequence (0008,1199) and
    the number of items in the Failed SOP Sequence (0008,1198) of a STOW-RS
    answer."""
    try:
        d = json.loads(text)
    except ValueError:
        return [], 0
    kept = [i.get("00081155", {}).get("Value", [""])[0] for i in d.get("00081199", {}).get("Value", [])]
    return kept, len(d.get("00081198", {}).get("Value", []))


def send_stow(server, state, curl, files):
    """Sends the files in one STOW-RS request with curl, with the writer key
    and TLS, and kills the server the moment curl has the answer. Returns
    (HTTP status, UIDs the answer lists as kept, failed items, ms from curl's
    end to the kill, curl's exit status)."""
    body, ctype = stow_body(files)
    path = os.path.join(state.dir, "stow-body-%s" % uuid.uuid4().hex)
    head = os.path.join(state.dir, "stow-auth")
    with open(path, "wb") as f:
        f.write(body)
    fd = os.open(head, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    os.write(fd, ("Authorization: Bearer %s\n" % state.key("writer")).encode())
    os.close(fd)
    cmd = [curl, "-sS", "--max-time", "60", "--cacert", state["ca"], "-H", "@" + head, "-H", "Content-Type: " + ctype,
           "-H", "Accept: application/dicom+json", "--data-binary", "@" + path, "-w", "\n%{http_code}",
           "https://127.0.0.1:%d/tenants/%s/dicom-web/studies" % (state["port"], TENANT)]
    try:
        p = subprocess.run(cmd, capture_output=True, text=True, timeout=90)
    finally:
        os.remove(path)
        os.remove(head)
    at = time.monotonic()
    ms = (server.kill() - at) * 1000
    answer, _, status = p.stdout.rpartition("\n")
    kept, failed = stow_answer(answer)
    return status.strip(), kept, failed, ms, p.returncode


def quarantined(state):
    """The SOP Instance UIDs of the tenant's quarantined files, as "nopacs
    quarantine list" answers them."""
    rc, out, _ = rk.cli(state, "--json", "quarantine", "list", TENANT)
    if rc != 0:
        return None
    return {f.get("sopInstanceUid", "") for v in json.loads(out).values() if isinstance(v, list) for f in v if isinstance(f, dict)}


def occurrences(state, storage):
    """How many manifest entries each SOP Instance UID has in a storage."""
    out = {}
    for _, m in rk.manifests(state, TENANT, storage):
        for e in m["files"]:
            out[e["sop_instance_uid"]] = out.get(e["sop_instance_uid"], 0) + 1
    return out


def settle(state, receiver, storage, uids, duplicates=0):
    """Waits, up to WAIT s, until every receiver reception has ended, every
    UID is archived or in quarantine, and the receptions together count at
    least `duplicates` duplicates; returns (whether it came true, what was
    seen)."""
    deadline, seen = time.time() + WAIT, ""
    while time.time() < deadline:
        recs, line = rk.receptions(state, TENANT, receiver)
        held, quar = occurrences(state, storage), quarantined(state)
        dups = sum(int(r["counts"].get("filesDuplicate", 0)) for r in recs or [])
        seen = "%s; %d of %d archived, %d quarantined" % (line, sum(1 for u in uids if u in held), len(uids), len(quar or ()))
        if recs and all(r["step"] in TERMINAL for r in recs) and quar is not None and all(u in held or u in quar for u in uids) and dups >= duplicates:
            return True, seen
        time.sleep(0.25)
    return False, seen


def judge(state, receiver, storage, files, study, ok_settle):
    """What a kept instance must be after the restart: archived once with
    the bytes that were sent (or in quarantine), counted once by the catalog,
    every reception of the receiver done, nothing left in the incoming area.
    Returns (problems, a description of what was found)."""
    problems = []
    held, quar = occurrences(state, storage), quarantined(state) or set()
    paths = rk.archived(state, TENANT, storage)
    sums = rk.sha256_tool([paths[u][0] for _, u, _ in files if u in paths])
    n_arch = n_quar = 0
    for path, uid, digest in files:
        if held.get(uid, 0) == 1 and uid in paths:
            n_arch += 1
            got = sums.get(paths[uid][0], "")
            if got != digest and comparable(pydicom.dcmread(paths[uid][0])) != comparable(pydicom.dcmread(path)):
                problems.append("%s: archived, but its data set is not the one sent" % uid)
            elif got != digest and storage == "web":
                problems.append("%s: archived with other bytes than STOW-RS sent (sha256 %s, sent %s)" % (uid, got[:12], digest[:12]))
        elif uid in quar and held.get(uid, 0) == 0:
            n_quar += 1
        else:
            problems.append("%s: archived %d times, quarantined %s" % (uid, held.get(uid, 0), uid in quar))
    if not ok_settle:
        problems.append("the receptions did not all end, or an instance is neither archived nor quarantined, within %d s" % WAIT)
    recs, _ = rk.receptions(state, TENANT, receiver)
    stuck = [r["step"] for r in recs or [] if r["step"] != "RECEPTION_STEP_DONE"]
    if stuck:
        problems.append("receptions not done: %s" % stuck)
    key = state.key("reader")
    rows, _ = rk.pages(state, "nopacs.v1.CatalogService/ListStudies", {"tenant": TENANT}, key, "studies", 100)
    counted = [int(s.get("instanceCount", 0)) for s in rows if s["studyInstanceUid"] == study]
    if counted != [n_arch]:
        problems.append("the catalog counts %s instances for the study, %d were archived" % (counted, n_arch))
    left = [n for _, n in incoming_files(state, receiver)]
    if left:
        problems.append("incoming area still holds %d files: %s" % (len(left), left[:4]))
    return problems, "%d archived once, as sent, %d in quarantine, catalog counts %s, %d files left in the incoming area" % (
        n_arch, n_quar, counted, len(left))


def cmd_crash(work, args):
    state = CrashState(work)
    state.d = {"bin": args.bin, "data": os.path.join(work.path, "kr"), "port": args.port, "ca": args.cert,
               "roots": os.path.join(state.dir, "roots")}
    os.makedirs(state.d["roots"], mode=0o700, exist_ok=True)
    server = Server(state, args.sbin, args.cert, args.key, os.path.join(work.path, "kr-serve.log"))
    try:
        init = subprocess.run([args.sbin, "init", "--data-dir", state["data"]], capture_output=True, text=True)
        if init.returncode != 0:
            raise RuntimeError("init: %s" % init.stderr.strip())
        server.start()
        setup(state, args, server)
        work.result("7.4 an installation for the kills: a tenant with a DIMSE receiver and a STOW-RS receiver, both with a %d s quiet period" % QUIET_SECONDS,
                    True, "own data directory and server on 127.0.0.1:%d with TLS; receiver scanner (DIMSE port %d, AE title ARCHIVE) and receiver web "
                    "(STOW-RS, writer key), each to a directory storage" % (state["port"], state["dimse_port"]), None)
        sent = {}
        for kind in ("dimse", "stow"):
            run_kind(work, state, server, args, kind, sent)
        resend(work, state, server, args, sent)
        leftover(work, state, sent)
    except Exception as e:  # a part that cannot go on is one failed check, never a stopped proof
        work.result("7.4 the kills of C-STORE and STOW-RS: the part ran to its end", False, "%s: %s" % (type(e).__name__, work.redact(str(e))))
    finally:
        server.stop()
    return 0


def run_kind(work, state, server, args, kind, sent):
    """One protocol: send a study, kill the server on the answer, read the
    incoming area, start the server again and judge."""
    files, study = make_study(state, kind)
    uids = [u for _, u, _ in files]
    receiver, storage = ("scanner", "main") if kind == "dimse" else ("web", "web")
    label = "C-STORE" if kind == "dimse" else "STOW-RS"
    if kind == "dimse":
        seen, ms, rc, tail = send_dimse(server, state, args.storescu, files)
        acked = uids[:seen]
        said = "storescu sent %d files in one association and read %d C-STORE responses with status 0000 (exit %s)" % (len(files), seen, rc)
        extra = tail
    else:
        status, kept, failed, ms, rc = send_stow(server, state, args.curl, files)
        acked = [u for u in uids if u in kept]
        said = "curl sent %d files in one request: HTTP %s, %d instances in the Referenced SOP Sequence (0008,1199), %d in the Failed SOP Sequence (exit %s)" % (
            len(files), status, len(acked), failed, rc)
        extra = [status, kept]
    if ms is None:
        work.result("7.5 %s: killed right after success" % label, False, "%s; the server was not killed on the answer" % said, extra)
        server.kill()
        return
    # Nothing was archived at the kill: the quiet period had not ended, and
    # the storage holds none of the files; the incoming area holds the files
    # the sender was told were kept.
    early = [u for u in uids if u in rk.archived(state, TENANT, storage)]
    in_area = incoming_files(state, receiver)
    too_late = ms >= QUIET_SECONDS * 1000 or bool(early)
    server.start()
    ok_settle, seen_after = settle(state, receiver, storage, acked)
    problems, found = judge(state, receiver, storage, [f for f in files if f[1] in acked], study, ok_settle)
    if len(acked) != len(files):
        problems.append("only %d of %d instances were answered success" % (len(acked), len(files)))
    if too_late:
        problems.append("the kill landed after the quiet period or after archiving (%d archived before it)" % len(early))
    if len(in_area) < len(acked):
        problems.append("the incoming area held %d files at the kill, %d were answered success" % (len(in_area), len(acked)))
    sent[kind] = (files, study, acked)
    work.result("7.%d %s: every instance answered success before kill -9 is archived once, or held in quarantine, after the restart" % (
        5 if kind == "dimse" else 6, label), not problems,
        "%s; kill -9 landed %.1f ms after the answer (quiet period %d s); at the kill %d files in the incoming area, %d archived; after the restart "
        "(%s): %s" % (said, ms, QUIET_SECONDS, len(in_area), len(early), seen_after, found), problems + list(extra if problems else []))


def resend(work, state, server, args, sent):
    """The same files sent again after the restart: answered success again,
    archived once."""
    problems, said = [], []
    for kind in ("dimse", "stow"):
        if kind not in sent:
            problems.append("%s: nothing was sent before the kill" % kind)
            continue
        files, study, acked = sent[kind]
        receiver, storage = ("scanner", "main") if kind == "dimse" else ("web", "web")
        if kind == "dimse":
            cmd = [args.storescu, "-v", "-R", "-aet", "STORESCU", "-aec", "ARCHIVE", "127.0.0.1", str(state["dimse_port"]), *[f[0] for f in files]]
            p = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
            n = store_successes(p.stdout + p.stderr)
            said.append("C-STORE %d of %d answered 0000 (exit %d)" % (n, len(files), p.returncode))
            if n != len(files):
                problems.append("C-STORE: %d of %d answered success: %s" % (n, len(files), (p.stdout + p.stderr).splitlines()[-4:]))
        else:
            body, ctype = stow_body(files)
            path = os.path.join(state.dir, "stow-again")
            with open(path, "wb") as f:
                f.write(body)
            head = os.path.join(state.dir, "stow-auth")
            fd = os.open(head, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
            os.write(fd, ("Authorization: Bearer %s\n" % state.key("writer")).encode())
            os.close(fd)
            p = subprocess.run(["curl", "-sS", "--max-time", "60", "--cacert", state["ca"], "-H", "@" + head, "-H", "Content-Type: " + ctype,
                                "-H", "Accept: application/dicom+json", "--data-binary", "@" + path, "-w", "\n%{http_code}",
                                "https://127.0.0.1:%d/tenants/%s/dicom-web/studies" % (state["port"], TENANT)],
                               capture_output=True, text=True, timeout=90)
            os.remove(path)
            os.remove(head)
            answer, _, status = p.stdout.rpartition("\n")
            kept, failed = stow_answer(answer)
            said.append("STOW-RS HTTP %s, %d of %d listed in (0008,1199)" % (status.strip(), len(kept), len(files)))
            if status.strip() not in ("200", "202") or sorted(kept) != sorted(f[1] for f in files) or failed:
                problems.append("STOW-RS: HTTP %s, kept %d, failed %d" % (status.strip(), len(kept), failed))
        ok_settle, seen = settle(state, receiver, storage, [f[1] for f in files], duplicates=len(files))
        more, found = judge(state, receiver, storage, files, study, ok_settle)
        problems += ["%s: %s" % (kind, m) for m in more]
        said.append("%s: %s" % (receiver, found))
    work.result("7.7 the same files sent again after the restart are answered success again and archived once", not problems,
                "; ".join(said), problems)


def leftover(work, state, sent):
    """Nothing half-made at the end: no reception unfinished, no file left in
    the incoming area, and the files received are all accounted for as
    archived, duplicate or quarantined."""
    problems, said = [], []
    for receiver in ("scanner", "web"):
        recs, _ = rk.receptions(state, TENANT, receiver)
        recs = recs or []
        total = {k: sum(int(r["counts"].get(k, 0)) for r in recs) for k in ("filesReceived", "filesArchived", "filesDuplicate", "filesQuarantined")}
        said.append("%s: %d receptions, %s" % (receiver, len(recs), ", ".join("%s %d" % (k, v) for k, v in total.items())))
        if any(r["step"] != "RECEPTION_STEP_DONE" for r in recs):
            problems.append("%s: a reception is not done" % receiver)
        if incoming_files(state, receiver):
            problems.append("%s: the incoming area is not empty" % receiver)
        if total["filesReceived"] and total["filesReceived"] != total["filesArchived"] + total["filesDuplicate"] + total["filesQuarantined"]:
            problems.append("%s: received %d, archived + duplicate + quarantined %d" % (
                receiver, total["filesReceived"], total["filesArchived"] + total["filesDuplicate"] + total["filesQuarantined"]))
    work.result("7.8 after the kills and resends no reception is unfinished, no file is left in the incoming area, and the counts add up", not problems,
                "; ".join(said), problems)


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--work", required=True)
    ap.add_argument("--bin", required=True)
    ap.add_argument("--sbin", required=True)
    ap.add_argument("--storescu", required=True)
    ap.add_argument("--curl", default="curl")
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--cert", required=True)
    ap.add_argument("--key", required=True)
    args = ap.parse_args(argv)
    cmd_crash(Work(args.work), args)
    return 0
