# SPDX-License-Identifier: Apache-2.0
"""Check an upgrade of a whole installation, from an older version's tag to
this tree, with tools that are not nopacs.

The older version is built from its tag, so the repository keeps no database
of it. With its own commands it makes an installation: a tenant, a storage, a
profile, two receivers and a key; dcmtk's storescu sends it three studies, one
of them through the de-identifying receiver, and one changed file that is
held in quarantine. A second tenant holds a study on a directory storage
that has a replica, and, when an S3 server is given (--s3), a study on a
bucket of it. It is stopped, backed up and copied. Then, once with the
master and the tenant on SQLite and once with both on Postgres:

  upgraded  this tree's programs replace the old ones and start. Every row of
            every database, in the columns it had, is there after (sqlite3 or
            psql), every stored and held file, the replica's too, has its
            SHA-256 (shasum), a study read over DICOMweb with the old key is
            the one sent (pydicom), the second tenant's studies, the one on
            S3 among them, as well, the held file is held, the catalogs agree
            with the storages, and new studies are received, the
            de-identified patient under the label the old version gave
  killed    the copy put back; the new server killed (SIGKILL) while it
            migrates; each database is at a whole version with every row; the
            next start ends with the schema of an upgrade never interrupted
  refused   the copy put back with something in the way of a migration, in
            the master (when the versions differ there) and then in the
            tenant: what the server says, what it leaves, and who opens the
            data after
  back      the copy put back serves under the old program; the old server
            refuses the upgraded databases (or, when the master's schema is
            the same, fails each upgraded tenant) and changes nothing; the backup
            restored by the old program serves, with every instance of the
            storage in its catalog

Between two versions with the same schema nothing migrates: "killed" and
"refused" say so, and in "back" the old program serves the data the new one
used.

Each check prints one line, "ok" or "FAIL", with what it saw; exit status 1
when one failed, and the work directory is then kept.
"""

import argparse
import io
import os
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.parse

from pydicom import dcmread

from nopacs_scripts.kindsweb import multipart
from nopacs_scripts.paths import ROOT
from nopacs_scripts.report import Failure
from nopacs_scripts.sections.whole import quarantine, wait_quarantine
from nopacs_scripts.net import free_ports
from nopacs_scripts.upgrade import DATABASES, SECOND, TENANT, Installation, build_new, build_old
from nopacs_scripts.whole import QUIET, make_study
from nopacs_scripts.wholemore import SECRET_ENV

# The rows a start of the server moves on by itself, whatever its version:
# marks of the clock, of the last change and of the audit's last checkpoint,
# one row each. Every other row of the old databases must be there after the
# upgrade as it was.
MARKS = {("master", "key_expiry_marks"), ("master", "audit_anchors")} | {
    (which, table) for which in ("tenant", "second") for table in ("audit_anchors", "change_mark", "correction_clock", "retention_state")}
# The second tenant has a replica and a scheduled scrub, whose jobs, queue
# and totals change as they run, before the backup and again after the start.
MARKS |= {("second", table) for table in ("jobs", "job_series", "work", "replica_series", "replica_totals")}

# The tables SQLite's full-text search keeps for its index (FTS5's shadow
# tables): made from the rows of the table they index, which are compared,
# and written again by the index as it merges its segments, so a start that
# adds to a search table changes them without losing a row of data.
FTS_SHADOWS = ("_fts_data", "_fts_idx", "_fts_docsize", "_fts_config")


def shasum(*roots):
    """{path: SHA-256} of every file under the directories, by shasum."""
    paths = sorted(os.path.join(d, n) for root in roots for d, _, names in os.walk(root) for n in names)
    if not paths:
        return {}
    out = subprocess.run(["shasum", "-a", "256", *paths], capture_output=True, text=True, check=True, timeout=120).stdout
    return {line[66:]: line[:64] for line in out.splitlines()}


def stored(p):
    """{path: SHA-256} of every file of the storages of both tenants (the
    replica's too) and of the incoming area, but the mark of the server that
    owns a storage (meta/.owner-alive.json), which each start writes again."""
    files = shasum(p.storage_root(), p.storage_root(SECOND, "main"), p.storage_root(SECOND, "copy"), os.path.join(p.data, "incoming"))
    return {k: v for k, v in files.items() if not k.endswith(".owner-alive.json")}


def s3_of(address):
    """(endpoint, access key, secret, bucket) of an address such as
    http://KEY:SECRET@127.0.0.1:PORT/BUCKET, as make s3-up prints it."""
    u = urllib.parse.urlsplit(address)
    return "%s://%s" % (u.scheme, u.netloc.rpartition("@")[2]), urllib.parse.unquote(u.username or ""), urllib.parse.unquote(u.password or ""), u.path.strip("/")


def lost(before, after):
    """The rows of before not in after, as "database.table: N of M rows", and
    the tables and columns gone."""
    out = []
    for at, (_, rows) in sorted(before.items()):
        if after[at] is None:
            out.append("%s.%s: the table or a column of it is gone" % at)
        elif at not in MARKS and not at[1].endswith(FTS_SHADOWS) and rows - after[at][1]:
            out.append("%s.%s: %d of %d rows" % (*at, sum((rows - after[at][1]).values()), sum(rows.values())))
    return out


def count(rows):
    return sum(sum(r.values()) for _, r in rows.values())


def patient_of(p, paths):
    """The patient label the catalog gives the files' series, found by what
    was archived since: the labels of the de-identifying receiver's patients."""
    known = {r["uid"] for r in p.held()}
    sent, _ = p.storescu(p.deid_port, paths)
    deadline = time.time() + 120
    while time.time() < deadline:
        new = [r for r in p.held() if r["uid"] not in known]
        if len(new) >= len(paths):
            return sent, sorted({r["patient"] for r in new}), new
        time.sleep(0.3)
    raise Failure("%d files sent to the de-identifying receiver were not archived" % len(paths))


def fill(p, second=True):
    """The old version's installation, with its commands and storescu; with
    second, the second tenant too (fill_second)."""
    p.setup()
    p.wait_receivers()
    p.studies = os.path.join(p.work, "studies")
    corpus = p.args.corpus
    p.raw = make_study(corpus, p.studies, "Alpha^One", "AL-1", ["CT_small.dcm", "CT_small.dcm"])
    p.mixed = make_study(corpus, p.studies, "Beta^Two", "BE-2", ["CT_small.dcm", "MR_small.dcm"])
    n = p.storescu(p.raw_port, p.raw)[0] + p.storescu(p.raw_port, p.mixed)[0]
    if n != 4 or p.wait_held(4) != 4:
        raise Failure("the old version: %d of 4 files sent as received answered success, %d archived" % (n, len(p.held())))
    n, p.pseudonym, _ = patient_of(p, make_study(corpus, p.studies, "Gamma^Three", "GA-3", ["CT_small.dcm", "CT_small.dcm"]))
    changed = dcmread(p.raw[0])
    changed.PatientComments = "another file under a SOP Instance UID the tenant holds"
    path = os.path.join(p.studies, "changed.dcm")
    changed.save_as(path)
    p.storescu(p.raw_port, [path])
    p.quarantined = wait_quarantine(p, 1, "different-file")
    p.wait_receptions_ended(expected=4)
    if n != 2 or len(p.pseudonym) != 1 or len(p.quarantined) != 1:
        raise Failure("the old version: %d of 2 files de-identified, patients %s, %d files held" % (n, p.pseudonym, len(p.quarantined)))
    if second:
        fill_second(p)


def fill_second(p):
    """The second tenant: a directory storage and its replica, a receiver of
    each, and when an S3 server was given a storage on it; a study in each,
    sent as received; waits until the replica holds what its primary does."""
    corpus = p.args.corpus
    dir_port, s3_port = free_ports(2)
    ports = [dir_port] + ([s3_port] if p.args.s3 else [])
    p.m("tenant", "create", SECOND)
    p.m("setting", "set", "receiver.ports", ",".join(map(str, ports)), "--tenant", SECOND)
    p.m("setting", "set", "receiver.allow-as-received", "true", "--tenant", SECOND)
    p.m("grant", "set", p.key_id, "--role", "admin", "--tenant", SECOND)
    p.m("storage", "add", SECOND, "main", "--type", "dir", "--root", "fast", "--path", "main")
    p.m("storage", "add", SECOND, "copy", "--type", "dir", "--root", "fast", "--path", "copy", "--replica-of", "main")
    p.m("receiver", "add", SECOND, "dirs", "--storage", "main", "--port", str(dir_port), "--aet", "ARCHIVE", "--allow-aet", "STORESCU",
        "--quiet-period", QUIET, "--as-received", "--enabled")
    p.second_receivers = ["dirs"]
    p.second_studies = [make_study(corpus, p.studies, "Zeta^Six", "ZE-6", ["CT_small.dcm", "MR_small.dcm"])]
    wanted = len(p.second_studies[0])
    if p.args.s3:
        endpoint, user, secret, bucket = s3_of(p.args.s3)
        os.environ[SECRET_ENV] = secret
        subprocess.run(["curl", "-sS", "-o", os.devnull, "-X", "PUT", "--aws-sigv4", "aws:amz:us-east-1:s3", "--user", "%s:%s" % (user, secret),
                        "%s/%s" % (endpoint, bucket)], check=True, timeout=60)
        p.m("setting", "set", "storage.s3-endpoints", endpoint + " plain-http private-address")
        # A prefix of this installation's own: another run's records of who owns a prefix would fence the tenant.
        p.m("storage", "add", SECOND, "cold", "--type", "s3", "--endpoint", endpoint, "--region", "us-east-1", "--bucket", bucket,
            "--prefix", "%s/" % os.path.basename(p.work), "--access-key-id", user, "--credential-env", SECRET_ENV, "--path-style")
        p.m("receiver", "add", SECOND, "bucket", "--storage", "cold", "--port", str(s3_port), "--aet", "ARCHIVE", "--allow-aet", "STORESCU",
            "--quiet-period", QUIET, "--as-received", "--enabled")
        p.second_receivers.append("bucket")
        p.second_studies.append(make_study(corpus, p.studies, "Eta^Seven", "ET-7", ["CT_small.dcm"]))
        wanted += 1
    p.wait_receivers(p.second_receivers, SECOND)
    sent = p.storescu(dir_port, p.second_studies[0])[0]
    if p.args.s3:
        sent += p.storescu(s3_port, p.second_studies[1])[0]
    if sent != wanted or p.wait_held(wanted, SECOND) != wanted:
        raise Failure("the old version: %d of %d files sent to the second tenant answered success, %d archived" % (sent, wanted, len(p.held(SECOND))))
    p.wait_receptions_ended(SECOND, expected=len(p.second_studies))
    replicated(p)
    p.second_ports = (dir_port, s3_port)


def replicated(p, timeout=120):
    """Waits until the second tenant's replica holds a file of every one its
    primary holds, and returns the paths: the server copies in the background."""
    main, copy = p.storage_root(SECOND, "main"), p.storage_root(SECOND, "copy")

    def names(root):
        return {os.path.relpath(os.path.join(d, n), root) for d, _, files in os.walk(root) for n in files}
    deadline = time.time() + timeout
    while names(copy) != names(main) or not names(main):
        if time.time() > deadline:
            raise Failure("the replica holds %d files, its primary %d, after %d s" % (len(names(copy)), len(names(main)), timeout))
        time.sleep(0.5)
    return names(main)


def prepare(p):
    """Fills the installation, stops it, backs it up with the old program and
    copies it; keeps what the checks compare with."""
    fill(p)
    # A job the old server queued by itself and stopped halfway would be
    # carried on by the next start, and its rows would change for that
    # reason alone: the rows are taken from an installation at rest.
    wait_jobs(p)
    p.stop()
    p.before, p.old_versions, p.total = p.rows(), p.versions(), len(p.held())
    p.files = stored(p)
    p.backup, p.keyfile = os.path.join(p.work, "before.backup"), os.path.join(p.work, "key.apart")
    p.m("backup", "create", "--out", p.backup)
    shutil.copy(os.path.join(p.data, "key"), p.keyfile)
    p.m("backup", "verify", p.backup, "--key-file", p.keyfile)
    p.save()
    p.note("%s made by %s: versions %s of the master and the two tenants, %d rows, %d and %d instances, %d files stored, replicated or held%s" %
           (p.db.kind, p.args.tag, p.old_versions, count(p.before), p.total, len(p.held(SECOND)), len(p.files),
            "" if p.args.s3 else "; no S3 storage (no --s3)"))


def wait_jobs(p):
    """Waits until no job of the tenant is queued or running: a start may
    queue some of its own."""
    deadline = time.time() + 120
    while [j for j in p.mj("job", "list", TENANT).get("jobs", []) if j["state"] in ("JOB_STATE_QUEUED", "JOB_STATE_RUNNING")]:
        if time.time() > deadline:
            raise Failure("the jobs the start queued did not end")
        time.sleep(0.5)


def same_study(p, paths, tenant=TENANT):
    """The study of the files read over DICOMweb (WADO-RS, PS3.18 10.4) with
    the key the old version made; pydicom compares each element with the file
    sent. Returns (HTTP status, differences)."""
    sent = {d.SOPInstanceUID: d for d in map(dcmread, paths)}
    uid = dcmread(paths[0], stop_before_pixels=True).StudyInstanceUID
    code, headers, body, _ = p.curl("/tenants/%s/dicom-web/studies/%s" % (tenant, uid), "-H",
                                    'Accept: multipart/related; type="application/dicom"; transfer-syntax=*')
    got = {d.SOPInstanceUID: d for d in (dcmread(io.BytesIO(b)) for _, b in multipart(body, headers.get("content-type")))}
    wrong = sorted(set(sent) ^ set(got))
    for u in set(sent) & set(got):
        wrong += ["%s %s" % (u[-8:], e.keyword) for e in sent[u] if e.keyword != "DataSetTrailingPadding" and got[u].get(e.tag) != e]
    return code, wrong


def complaints(p):
    """The warnings and errors of the running server's log."""
    return [x[:300] for x in p.log() if '"level":"WARN"' in x or '"level":"ERROR"' in x]


def newest(kind):
    """The schema versions this tree's programs bring the databases to: the
    number of the last migration file of each. Compared with the files, not
    with the old version, since a release may have none of its own."""
    root = os.path.join(ROOT, "internal", "driver", kind, "migrations")
    master, tenant = (max(int(f[:4]) for f in os.listdir(os.path.join(root, d)) if f.endswith(".sql")) for d in ("master", "tenant"))
    return master, tenant, tenant


def upgraded(p):
    """This tree's programs on the old version's data."""
    p.use("new")
    began = time.time()
    p.serve()
    up = time.time() - began
    p.wait_receivers()
    p.wait_receivers(p.second_receivers, SECOND)
    wait_jobs(p)
    p.new_versions, p.schemas = p.versions(), {w: p.db.schema(w) for w in DATABASES}
    p.result("the new server starts on the old databases and brings each to its newest schema", tuple(p.new_versions) == newest(p.db.kind) and not complaints(p),
             "versions %s -> %s, answering after %.1f s; warnings in its log: %s" % (p.old_versions, p.new_versions, up, complaints(p) or "none"))
    gone = lost(p.before, p.rows(p.before))
    p.result("every row of both databases is there in the columns it had, but the marks a start moves on", not gone,
             "%d rows of %d tables compared; lost or changed: %s" % (count(p.before), len(p.before), gone or "none"))
    now = stored(p)
    other = sorted(k for k in p.files if now.get(k) != p.files[k])
    p.result("every stored and every held file, the replica's too, has the SHA-256 it had (shasum)", not other, "%d files; different or gone: %s" % (len(p.files), other or "none"))
    code, wrong = same_study(p, p.mixed)
    p.result("a study read over DICOMweb with the key made before is the one sent (pydicom)", code == 200 and not wrong,
             "HTTP %d, %d files; differences: %s" % (code, len(p.mixed), wrong or "none"))
    read = [same_study(p, study, SECOND) for study in p.second_studies]
    p.result("the second tenant's studies, from its directory storage and %s, are read as they were sent (pydicom)" % ("its S3 storage" if p.args.s3 else "no S3 storage was given"),
             all(c == 200 and not w for c, w in read), "; ".join("HTTP %d, differences: %s" % (c, w or "none") for c, w in read))
    main, copy = p.storage_root(SECOND, "main"), p.storage_root(SECOND, "copy")
    # Each storage's liveness file says which installation holds it and when
    # it last said so, so a replica's own differs from its primary's.
    primary, replica = ({os.path.relpath(k, root): v for k, v in shasum(root).items() if not k.endswith(".owner-alive.json")} for root in (main, copy))
    p.result("the replica of the second tenant holds what its primary does, byte for byte (shasum)", bool(primary) and primary == replica,
             "%d files in the primary, %d in the replica" % (len(primary), len(replica)))
    held = quarantine(p)
    was = p.quarantined[0]
    p.result("the held file is held still, its bytes kept", [(h["id"], h["state"], h["sha256"]) for h in held] == [(was["id"], "QUARANTINE_STATE_HELD", was["sha256"])]
             and was["sha256"] in now.values(), "%s %s, SHA-256 %s... found among the incoming files" % (held[0]["id"][:9], held[0]["reason"], was["sha256"][:12]))
    job = p.job(TENANT, "rebuild", dict(p.db.rebuild, mode="REBUILD_JOB_MODE_COMPARE"))
    differs = [t for t in job.get("tallies", []) if t["key"].startswith("differs|")]
    again = p.job(SECOND, "rebuild", dict(p.db.rebuild, mode="REBUILD_JOB_MODE_COMPARE"))
    differs2 = [t for t in again.get("tallies", []) if t["key"].startswith("differs|")]
    p.result("the catalog agrees with what the storage holds (a compare rebuild), in each tenant", job["state"] == "JOB_STATE_DONE" and not differs
             and again["state"] == "JOB_STATE_DONE" and not differs2,
             "job %s; differences: %s; the second tenant's job %s; differences: %s" % (job["state"], differs or "none", again["state"], differs2 or "none"))
    later = make_study(p.args.corpus, p.studies, "Delta^Four", "DE-4", ["MR_small.dcm"])
    n, _ = p.storescu(p.raw_port, later)
    held = p.wait_held(p.total + 1)
    code, wrong = same_study(p, later)
    p.result("a new study is received, archived and read back", n == 1 and held == p.total + 1 and code == 200 and not wrong,
             "storescu: %d success; %d instances held; HTTP %d, differences: %s" % (n, held, code, wrong or "none"))
    n, label, new = patient_of(p, make_study(p.args.corpus, p.studies, "Gamma^Three", "GA-3", ["CT_small.dcm"]))
    name = str(dcmread(os.path.join(p.storage_root(), new[0]["storage_key"]), stop_before_pixels=True).get("PatientName", ""))
    p.result("a new study of the de-identified patient gets the label the old version gave it, and not the name", n == 1 and label == p.pseudonym and "Gamma" not in name,
             "patient %s before, %s after; PatientName in the file: %r" % (p.pseudonym, label, name))
    p.wait_receptions_ended(expected=6)
    held_before, sent = len(p.held(SECOND)), 0
    for port in p.second_ports[: 2 if p.args.s3 else 1]:
        sent += p.storescu(port, make_study(p.args.corpus, p.studies, "Theta^Eight", "TH-8", ["MR_small.dcm"]))[0]
    held2 = p.wait_held(held_before + sent, SECOND)
    p.result("a new study is received by each receiver of the second tenant", sent == (2 if p.args.s3 else 1) and held2 == held_before + sent,
             "storescu: %d success; %d instances held, %d before" % (sent, held2, held_before))
    p.wait_receptions_ended(SECOND, expected=len(p.second_studies) + sent)
    p.after = [r["uid"] for r in p.held()]
    p.after2 = [r["uid"] for r in p.held(SECOND)]
    p.stop()


def put_back(p, version):
    """The copy made before the upgrade, and the programs of a version."""
    p.stop()
    p.back()
    p.use(version)


# Files of Postgres that alter a table after a statement of their own, by the
# version before each and the table: 0009, 0019 and 0026. A server can be
# stopped half way in one, by a session that reads the table. From a later
# version it is stopped as the first file writes its version, all its
# statements done and none committed.
STOPPED_FILES = ((8, "corrections"), (18, "quarantine"), (25, "receptions"))


def stopped_file(old):
    """The first of STOPPED_FILES an upgrade from tenant version old applies,
    or the first file after old, as kill_in_migration takes it."""
    for before, table in STOPPED_FILES:
        if old <= before:
            return before, table, "tenant"
    return old, "schema_migrations", "tenant"


def refused_as_newer(code, said):
    """Whether a program refused a database because a newer one upgraded it:
    exit 8 is that refusal. Up to v1.1.1 only "the master database cannot be
    migrated" is printed with it, without the line that says why."""
    return code == 8 or (code not in (None, 0) and "newer" in said)


def killed(p):
    """The new server killed while it migrates, then started again."""
    if p.old_versions == p.new_versions:
        print("--   no migration between the two versions: a server killed in one is shown "
              "by an upgrade from an older version", flush=True)
        return
    old, new = p.old_versions[1], p.new_versions[1]
    if p.db.kind == "sqlite":
        # The version the old one left, then versions spread over what the
        # upgrade applies. From a version whose tenants have every migration,
        # the kill comes as the start migrates the master.
        targets = [(old, "", "tenant")] + [(v, "", "tenant") for v in (4, 8, 12, 20, 23) if old < v < new]
    elif old == new:
        # Only the master migrates: 0003 alters grants first.
        targets = [(p.old_versions[0], "grants", "master")]
    else:
        targets = [stopped_file(old)]
    for target, table, which in targets:
        put_back(p, "new")
        seen = p.db.kill_in_migration(target, table, which)
        at, whole = p.versions(), [p.db.whole(w) for w in DATABASES]
        gone = lost(p.before, p.rows(p.before))
        p.result("killed in a migration, every database is at a whole version and holds every row", whole == ["ok"] * len(DATABASES) and not gone and at != p.new_versions,
                 "%s; versions %s; checked by the database: %s; lost or changed: %s" % (seen, at, whole, gone or "none"))
        p.serve()
        p.wait_receivers()
        p.wait_receivers(p.second_receivers, SECOND)
        schemas = {w: p.db.schema(w) for w in DATABASES}
        gone = lost(p.before, p.rows(p.before))
        p.result("the next start ends the upgrade with the schema of one never interrupted", p.versions() == p.new_versions and schemas == p.schemas and not gone,
                 "versions %s -> %s; %d objects of the schema equal: %s; lost or changed: %s" %
                 (at, p.versions(), sum(map(len, schemas.values())), schemas == p.schemas, gone or "none"))
        p.stop()


# A way to make a migration fail, by the version it takes its database to:
# something of the name it makes put in its way, and what takes it out. The
# step blocks the last of these the old version lacks: from an old enough
# version the files before it are applied first, and from the latest one it
# is the first migration of all.
BLOCKS = {
    "master": {
        2: ("0002_key_requests.sql", "CREATE TABLE key_requests (in_the_way integer)", "DROP TABLE key_requests"),
        # SQLite makes the table again under a new name; Postgres replaces
        # the role's check, which is not there to drop once it is taken.
        3: ("0003_uploader_role.sql",
            {"sqlite": "CREATE TABLE grants_new (in_the_way integer)",
             "postgres": "ALTER TABLE grants DROP CONSTRAINT grants_role_check"},
            {"sqlite": "DROP TABLE grants_new",
             "postgres": "ALTER TABLE grants ADD CONSTRAINT grants_role_check CHECK (role IN ('reader', 'writer', 'operator', 'admin'))"}),
        4: ("0004_backup_runs.sql", "CREATE TABLE backup_runs (in_the_way integer)", "DROP TABLE backup_runs"),
        5: ("0005_backup_bucket.sql", "CREATE TABLE backup_bucket (in_the_way integer)", "DROP TABLE backup_bucket"),
    },
    "tenant": {
        17: ("0017_datasets.sql", "CREATE TABLE datasets (in_the_way integer)", "DROP TABLE datasets"),
        18: ("0018_owner_tried.sql", "ALTER TABLE storage_owners ADD COLUMN tried integer", "ALTER TABLE storage_owners DROP COLUMN tried"),
        26: ("0026_prepared_studies.sql", "CREATE TABLE prepared_patients (in_the_way integer)", "DROP TABLE prepared_patients"),
        27: ("0027_node_pulls.sql", "CREATE TABLE node_pulls (in_the_way integer)", "DROP TABLE node_pulls"),
        28: ("0028_discards.sql", "CREATE TABLE discard_counts (in_the_way integer)", "DROP TABLE discard_counts"),
        29: ("0029_search_owed.sql", "CREATE TABLE search_owed (in_the_way integer)", "DROP TABLE search_owed"),
        30: ("0030_audit_tenant_index.sql", "DROP INDEX audit_by_tenant", "CREATE INDEX audit_by_tenant ON audit (tenant_name, at, id)"),
    },
}


def block_of(p, which, index, first=False):
    """The block of the last migration of a database the old version lacks
    (with first, of the first one), or None when the two versions share
    every migration of it."""
    old, new = p.old_versions[index], p.new_versions[index]
    if old == new:
        return None
    known = [v for v in BLOCKS[which] if old < v <= new]
    if not known:
        raise Failure("no way to make a migration of the %s between %d and %d fail: add one to BLOCKS" % (which, old, new))
    name, put, take = BLOCKS[which][min(known) if first else max(known)]
    # A block written per database kind, where the two drivers' files differ.
    if isinstance(put, dict):
        put, take = put[p.db.kind], take[p.db.kind]
    return name, put, take


def tenant_newer(p, name):
    """Whether the running server holds a tenant failed as one a newer
    binary has upgraded, and what it says of it."""
    shown = p.mj("tenant", "show", name)
    shown = shown.get("tenant", shown)
    reason = shown.get("stateReason", shown.get("reason", ""))
    return shown.get("state") == "TENANT_STATE_FAILED" and "newer" in reason, "%s: %s" % (shown.get("state"), reason)


def refused(p):
    """A migration that cannot be applied: something of the name it makes is
    in the way."""
    # The master's first migration the old version lacks: none of the
    # master's files is applied, so the old program serves as it did.
    block = block_of(p, "master", 0, first=True)
    if block is None:
        print("--   no migration of the master between the two versions: a refused one is shown "
              "by an upgrade from an older version", flush=True)
    else:
        name, put, _ = block
        put_back(p, "new")
        p.db.execute("master", put)
        code, said = p.refused()
        p.result("a migration of the master that fails stops the start, naming the database and the file", code not in (None, 0) and "master" in said and name in said,
                 "exit %s: %s" % (code, said))
        at = p.versions()
        p.use("old")
        p.serve()
        code, wrong = same_study(p, p.raw)
        p.result("both databases are as they were, and the old program serves them", at == p.old_versions and code == 200 and not wrong,
                 "versions %s; the old server: HTTP %d, differences: %s" % (at, code, wrong or "none"))

    tenant_block = block_of(p, "tenant", 1)
    if tenant_block is None:
        print("--   no migration of a tenant between the two versions: a refused one is shown "
              "by an upgrade from an older version", flush=True)
        put_back(p, "new")
        p.serve()
        gone = lost(p.before, p.rows(p.before))
        p.result("with the cause removed the next start ends the upgrade", p.versions() == p.new_versions and not gone,
                 "versions %s; lost or changed: %s" % (p.versions(), gone or "none"))
        p.stop()
        return
    name, put, take = tenant_block
    put_back(p, "new")
    p.db.execute("tenant", put)
    p.serve()
    shown = p.mj("tenant", "show", TENANT)
    shown = shown.get("tenant", shown)
    code, _, body, _ = p.curl("/tenants/%s/dicom-web/studies" % TENANT)
    p.result("a migration of a tenant that fails leaves the server up and the tenant failed, naming the file", shown["state"] == "TENANT_STATE_FAILED"
             and name in shown.get("stateReason", shown.get("reason", "")), "%s: %s; versions %s; a read of it: HTTP %d %s" %
             (shown["state"], shown.get("stateReason", shown.get("reason")), p.versions(), code, body[:160]))
    p.stop()
    at = p.versions()
    p.use("old")
    if block is not None or at[1] > p.old_versions[1]:
        # The new server applied what it could before the failure: the
        # master's migrations, or the tenant's files before the blocked one.
        code, said = p.refused()
        p.result("the old program then refuses, since the master and the files before are applied", refused_as_newer(code, said), "exit %s: %s" % (code, said))
        p.db.execute("tenant", take)
        base = p.before
    else:
        # The master has no migration and the blocked one was the tenant's
        # first, so nothing of it was applied: the old program starts and
        # serves that tenant as it was, and fails the second tenant, which
        # the new server did upgrade, as one a newer binary has upgraded.
        p.db.execute("tenant", take)
        p.serve()
        code, wrong = same_study(p, p.raw)
        upgraded = tenant_newer(p, SECOND)
        p.result("nothing of the failed tenant was applied: the old program serves it as it was, and fails the upgraded one as newer",
                 at[:2] == p.old_versions[:2] and code == 200 and not wrong and upgraded[0],
                 "versions %s; the old server: HTTP %d, differences: %s; the upgraded tenant: %s" % (at, code, wrong or "none", upgraded[1]))
        p.stop()
        # The old server's read moved the key's last use: what follows is
        # compared with the rows as it left them. It also recorded the
        # second tenant as failed in the master's tenants, which the next
        # start sets ready again: those rows are compared with the ones
        # from before the upgrade.
        base = p.rows(p.before)
        base["master", "tenants"] = p.before["master", "tenants"]
    p.use("new")
    p.serve()
    gone = lost(base, p.rows(base))
    p.result("with the cause removed the next start ends the upgrade", p.versions() == p.new_versions and not gone, "versions %s; lost or changed: %s" % (p.versions(), gone or "none"))
    p.stop()


def back(p):
    """The ways back: the old program with a copy of the stopped
    installation put back, and with the backup it made."""
    put_back(p, "old")
    p.serve()
    code, wrong = same_study(p, p.mixed)
    held = {h["sha256"] for h in quarantine(p)} & set(shasum(os.path.join(p.data, "incoming")).values())
    p.result("a copy of the data directory and the databases made before, put back, serves under the old program with its key and its held file",
             code == 200 and not wrong and held == {p.quarantined[0]["sha256"]} and p.versions() == p.old_versions and len(p.held()) == p.total,
             "versions %s; HTTP %d, differences: %s; %d held file with its bytes; %d instances in the catalog, %d on the storage" %
             (p.versions(), code, wrong or "none", len(held), len(p.held()), len(p.after)))
    put_back(p, "new")
    p.serve()
    p.stop()
    at = p.versions()
    p.use("old")
    if p.old_versions[0] < p.new_versions[0]:
        code, said = p.refused()
        p.result("the old program refuses the upgraded databases and changes nothing", refused_as_newer(code, said) and p.versions() == at,
                 "exit %s: %s; versions %s" % (code, said, p.versions()))
    elif p.old_versions == p.new_versions:
        p.serve()
        code, wrong = same_study(p, p.mixed)
        p.stop()
        p.result("the two versions share one schema: the old program serves the data the new one used", code == 200 and not wrong and p.versions() == at,
                 "HTTP %d, differences: %s; versions %s" % (code, wrong or "none", p.versions()))
    else:
        # The two versions share the master's schema: the old program starts,
        # and fails each upgraded tenant as one a newer binary has upgraded,
        # serving nothing of it.
        p.serve()
        first, second = tenant_newer(p, TENANT), tenant_newer(p, SECOND)
        code, _, body, _ = p.curl("/tenants/%s/dicom-web/studies" % TENANT)
        p.stop()
        p.result("the old program fails each upgraded tenant as newer, serves nothing of it and changes nothing",
                 first[0] and second[0] and code >= 400 and p.versions() == at,
                 "%s; %s; a read: HTTP %d %s; versions %s" % (first[1], second[1], code, body[:120], p.versions()))
    shutil.move(p.data, p.data + ".upgraded")
    p.db.empty()
    r = p.run("backup", "restore", p.backup, "--key-file", p.keyfile, *p.db.restore_args)
    print("     the restore said: " + "\n     ".join((r.stdout + r.stderr).strip().splitlines()), flush=True)
    if r.returncode != 0:
        raise Failure("the restore ended with exit %d" % r.returncode)
    p.serve()
    p.wait_receivers()
    p.wait_receivers(p.second_receivers, SECOND)
    code = p.curl("/tenants/%s/dicom-web/studies" % TENANT)[0]
    p.m("key", "reinstate", p.key_id)
    again, wrong = same_study(p, p.mixed)
    held = [r["uid"] for r in p.held()]
    p.result("the backup restored by the old program serves, its keys suspended until reinstated", p.versions() == p.old_versions and code in (401, 403) and again == 200 and not wrong,
             "versions %s; the key: HTTP %d, reinstated: HTTP %d, differences: %s" % (p.versions(), code, again, wrong or "none"))
    p.result("the catalog holds every instance of the storage, those received after the upgrade too", held == p.after, "%d of %d" % (len(held), len(p.after)))
    held2 = [r["uid"] for r in p.held(SECOND)]
    read = [same_study(p, study, SECOND) for study in p.second_studies]
    p.result("the second tenant's catalog, rebuilt from its storages, holds every instance they hold and its studies are read as sent",
             held2 == p.after2 and all(c == 200 and not w for c, w in read),
             "%d of %d instances; %s" % (len(held2), len(p.after2), "; ".join("HTTP %d, differences: %s" % (c, w or "none") for c, w in read)))
    n, _ = p.storescu(p.raw_port, make_study(p.args.corpus, p.studies, "Epsilon^Five", "EP-5", ["CT_small.dcm"]))
    p.result("the old program receives again", n == 1 and p.wait_held(len(held) + 1) == len(held) + 1, "storescu: %d success; %d instances held" % (n, len(p.held())))


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--go", default="go")
    ap.add_argument("--dcmtk", default="", help="the directory of dcmtk's programs; default: the PATH")
    ap.add_argument("--tag", default="v0.1.0-rc.1", help="the version to upgrade from, a tag of this repository")
    ap.add_argument("--corpus", default=os.path.join(ROOT, "internal", "receive", "testdata"), help="a directory that holds CT_small.dcm and MR_small.dcm")
    ap.add_argument("--work", default="/tmp", help="where the work directories are made; a short path, since a socket's path is bounded")
    ap.add_argument("--postgres", default="", help="postgres://USER:PASSWORD@HOST:PORT/DB of a server whose login may make databases")
    ap.add_argument("--psql", default="", help='the command that runs psql against it, such as "docker exec -i CONTAINER psql -U postgres"')
    ap.add_argument("--s3", default="", help="http://KEY:SECRET@HOST:PORT/BUCKET of an S3 server (make s3-up prints one); the second tenant then has a storage on it")
    args = ap.parse_args(argv)
    args.python = sys.executable
    for tool in ("shasum", "curl", os.path.join(args.dcmtk, "storescu")):
        if not shutil.which(tool):
            raise Failure("check-upgrade: %s is needed" % tool)
    kinds = ["sqlite"] + (["postgres"] if args.postgres and args.psql else [])
    if len(kinds) == 1:
        print("skip Postgres: no --postgres and --psql given", flush=True)
    if not args.s3:
        print("skip S3: no --s3 given", flush=True)
    builds = tempfile.mkdtemp(prefix="build.", dir=args.work)
    failed = 0
    try:
        programs = {"old": build_old(args.go, args.tag, builds), "new": build_new(args.go, builds)}
        for kind in kinds:
            p = Installation(args, programs, kind)
            whole = False
            try:
                prepare(p)
                for step in (upgraded, killed, refused, back):
                    print("== %s: %s" % (kind, step.__name__), flush=True)
                    step(p)
                whole = not p.counts["FAIL"]
            finally:
                p.close()
                if whole:
                    shutil.rmtree(p.work)
                else:
                    print("the work directory is kept: %s" % p.work, flush=True)
            failed += p.counts["FAIL"]
            print("%s: %d ok, %d FAIL" % (kind, p.counts["ok"], p.counts["FAIL"]), flush=True)
    finally:
        shutil.rmtree(builds)
    return 1 if failed else 0
