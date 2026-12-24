# SPDX-License-Identifier: Apache-2.0
"""What the check of a standby server uses that is not a check: two Postgres
servers in containers of its own, the second streaming from the first; two
hosts, each a data directory and a server program that reaches the Postgres
server PGHOST and PGPORT name; a send that is watched file by file; and where
each file a sender was told is kept can be found afterwards. Nothing here
imports nopacs' code.
"""

import copy
import os
import re
import secrets
import shutil
import subprocess
import time

from pydicom import dcmread

from nopacs_scripts.net import free_ports
from nopacs_scripts.report import Failure
from nopacs_scripts.upgrade import TENANT, Installation

REPLICA = "second"  # the name the replica gives itself, which synchronous_standby_names lists


class Pair:
    """Postgres on the first host and its streaming replica on the second,
    each a container with a name of this run and a free port of 127.0.0.1."""

    def __init__(self, docker, image):
        run = "nopacs-standby-%d-%s" % (os.getpid(), secrets.token_hex(3))
        self.docker, self.image, self.network, self.password = docker, image, run, secrets.token_hex(12)
        self.first, self.second = run + "-a", run + "-b"
        self.first_port, self.second_port = free_ports(2)
        self.made, self.synchronous = [], False

    def do(self, *args, check=True):
        r = subprocess.run([self.docker, *args], capture_output=True, text=True, timeout=170)
        if check and r.returncode != 0:
            raise Failure("docker %s: %s" % (args[0], r.stderr.strip()))
        return r.stdout.strip()

    def log(self, container):
        """The end of a server's log."""
        r = subprocess.run([self.docker, "logs", "--tail", "5", container], capture_output=True, text=True, timeout=60)
        return (r.stdout + r.stderr).strip()

    def psql(self, container, sql, check=True):
        return self.do("exec", container, "psql", "-U", "postgres", "-X", "-tAq", "-v", "ON_ERROR_STOP=1", "-c", sql, check=check)

    def wait(self, container, want, why, sql="SELECT pg_is_in_recovery()", timeout=60):
        """Waits until a query of the server answers want; returns the seconds it took."""
        began = time.time()
        while self.psql(container, sql, check=False) != want:
            if time.time() - began > timeout:
                raise Failure("%s; its log ends: %s" % (why, self.log(container)))
            time.sleep(0.1)
        return time.time() - began

    def start(self):
        """The first server, which lets a replica connect."""
        self.do("network", "create", self.network)
        self.made.append(("network", "rm", self.network))
        self.made.append(("rm", "-f", "-v", self.first))
        self.do("run", "-d", "--name", self.first, "--network", self.network, "-p", "127.0.0.1:%d:5432" % self.first_port,
                "-e", "POSTGRES_PASSWORD=" + self.password, self.image)
        # The image starts a server on its socket alone while it makes the
        # database, so the first answer over the network is the real one.
        self.wait_network(self.first)
        self.do("exec", self.first, "sh", "-c", 'echo "host replication all all scram-sha-256" >> "$PGDATA/pg_hba.conf"')
        self.psql(self.first, "SELECT pg_reload_conf()")

    def wait_network(self, container, timeout=60):
        deadline = time.time() + timeout
        while subprocess.run([self.docker, "exec", container, "pg_isready", "-q", "-h", "127.0.0.1"], capture_output=True, timeout=60).returncode:
            if time.time() > deadline:
                raise Failure("the Postgres server %s does not answer; its log ends: %s" % (container, self.log(container)))
            time.sleep(0.2)

    def follow(self, synchronous):
        """The second server: a copy of the first by pg_basebackup, which then
        streams from it. Returns its line in pg_stat_replication."""
        self.made.append(("rm", "-f", "-v", self.second))
        self.do("run", "-d", "--name", self.second, "--network", self.network, "-p", "127.0.0.1:%d:5432" % self.second_port, "--user", "postgres",
                "-e", "PGPASSWORD=" + self.password, "-e", "PGDATA=/var/lib/postgresql/standby", "--entrypoint", "sh", self.image, "-c",
                'pg_basebackup -d "host=%s user=postgres application_name=%s" -D "$PGDATA" -R -X stream -c fast && exec postgres -c listen_addresses="*"'
                % (self.first, REPLICA))
        self.wait(self.second, "t", "the copy of the first server did not start")
        self.wait(self.first, "1", "no replica streams from the first server", "SELECT count(*) FROM pg_stat_replication WHERE state = 'streaming' "
                  "AND application_name = '%s'" % REPLICA)
        self.synchronous = synchronous
        if synchronous:
            self.psql(self.first, "ALTER SYSTEM SET synchronous_standby_names = '%s'" % REPLICA)
            self.psql(self.first, "SELECT pg_reload_conf()")
            self.wait(self.first, "sync", "the replica did not become synchronous", "SELECT sync_state FROM pg_stat_replication")
        return self.psql(self.first, "SELECT application_name || ': ' || state || ', ' || sync_state FROM pg_stat_replication")

    def cut(self):
        """Stops the replica from receiving, as a broken line between the two
        servers does; what it already has stays."""
        self.conninfo = self.psql(self.second, "SHOW primary_conninfo")
        self._connect("host=unreachable.invalid")
        self.wait(self.first, "0", "the replica still streams", "SELECT count(*) FROM pg_stat_replication")

    def mend(self):
        """Lets the replica stream again."""
        self._connect(self.conninfo)
        self.wait(self.first, "1", "the replica did not come back", "SELECT count(*) FROM pg_stat_replication WHERE state = 'streaming'")

    def _connect(self, conninfo):
        self.psql(self.second, "ALTER SYSTEM SET primary_conninfo = '%s'" % conninfo.replace("'", "''"))
        self.psql(self.second, "SELECT pg_reload_conf()")

    def promote(self):
        """Makes the replica a server that takes writes."""
        self.psql(self.second, "SELECT pg_promote()")
        self.wait(self.second, "f", "the replica was not promoted")

    def first_again(self):
        """Starts the killed first server as it was. One that made each commit
        wait for the replica is then told to stop waiting, as docs/operate/standby.md says
        to: its replica was promoted and streams from it no more, so each of
        its commits would wait without end, and every request of a server on
        it with them."""
        self.do("start", self.first)
        self.wait_network(self.first)
        if self.synchronous:
            self.psql(self.first, "ALTER SYSTEM RESET synchronous_standby_names")
            self.psql(self.first, "SELECT pg_reload_conf()")

    def close(self):
        for args in reversed(self.made):
            self.do(*args, check=False)


class Host(Installation):
    """The first host, and with second() the other one. Both hold the storage
    at one path, as a shared file system does. The databases' addresses name
    no server: each host says in PGHOST and PGPORT which one it uses."""

    def __init__(self, args, programs, pair):
        self.pair, self.port = pair, pair.first_port
        self.view()
        args.postgres = "postgres://postgres:%s@/postgres?sslmode=disable" % pair.password
        args.psql = "%s exec -i %s psql -U postgres" % (pair.docker, pair.first)
        super().__init__(args, {"old": programs}, "postgres")

    def view(self):
        """Says to whatever is started next which Postgres server this host uses."""
        os.environ.update(PGHOST="127.0.0.1", PGPORT=str(self.port))

    def start(self, data=None):
        self.view()
        super().start(data)

    def run(self, *args, data=None):
        self.view()
        return super().run(*args, data=data)

    def second(self, files):
        """The second host, with only the files named copied from the first's
        data directory."""
        other = copy.copy(self)
        other.data, other.port, other.server, other.logs = os.path.join(self.work, "second"), self.pair.second_port, None, 50
        other.api_port = free_ports(1)[0]
        other.db = copy.copy(self.db)
        other.db.p, other.db.command = other, [self.pair.docker, "exec", "-i", self.pair.second, "psql", "-U", "postgres"]
        other.fill_data(self.data, files)
        return other

    def fill_data(self, source, files):
        """Makes this host's data directory anew with the files named."""
        shutil.rmtree(self.data, ignore_errors=True)
        os.mkdir(self.data, 0o700)
        for name in files:
            here, there = os.path.join(source, name), os.path.join(self.data, name)
            (shutil.copytree if os.path.isdir(here) else shutil.copy2)(here, there)

    def ready(self, timeout=60):
        """Waits until the tenant's state is known; returns it and its reason."""
        deadline = time.time() + timeout
        while True:
            t = self.mj("tenant", "show", TENANT)
            t = t.get("tenant", t)
            state = t.get("state", "").replace("TENANT_STATE_", "").lower()
            if state in ("ready", "fenced", "failed") or time.time() > deadline:
                return state, t.get("stateReason", "")
            time.sleep(0.2)

    def until_fenced(self, timeout=90):
        """Waits for the tenant to be fenced; returns (its state, its reason, seconds)."""
        began = time.time()
        while True:
            state, why = self.ready()
            if state == "fenced" or time.time() - began > timeout:
                return state, why, time.time() - began
            time.sleep(0.5)

    def steps(self):
        """{step: how many receptions stand at it}."""
        out = {}
        for r in self.mj("reception", "list", TENANT, "--all").get("receptions", []):
            step = r["step"].replace("RECEPTION_STEP_", "").lower()
            out[step] = out.get(step, 0) + 1
        return out

    def settle(self, timeout=90):
        """Waits until no reception is under way and nothing new came of it
        for a while; returns steps()."""
        deadline, last, same = time.time() + timeout, None, 0
        while time.time() < deadline and same < 8:
            now = self.steps()
            same = same + 1 if now == last and not set(now) & {"receiving", "complete", "identified", "archived", "verified"} else 0
            last = now
            time.sleep(0.5)
        return last


class Send:
    """A send by dcmtk's storescu that runs while the hosts are killed; what
    it was told is in its own output."""

    def __init__(self, p, port, files):
        self.out = os.path.join(p.work, "storescu-%d.log" % time.time_ns())
        with open(self.out, "w") as log:
            self.process = subprocess.Popen([os.path.join(p.args.dcmtk, "storescu"), "-v", "-aet", "STORESCU", "-aec", "ARCHIVE", "127.0.0.1", str(port), *files],
                                            stdout=log, stderr=log)

    def acknowledged(self):
        """The files answered success so far, each the last one named before
        its answer."""
        out, sending = [], ""
        with open(self.out, errors="replace") as f:
            for line in f:
                m = re.search(r"Sending file: (.+\.dcm)", line)
                if m:
                    sending = m.group(1)
                elif "Received Store Response" in line and "Success" in line and sending:
                    out.append(sending)
                    sending = ""
        return out

    def until(self, n, timeout=60):
        """Waits until n files are answered success."""
        deadline = time.time() + timeout
        while len(self.acknowledged()) < n:
            if self.process.poll() is not None or time.time() > deadline:
                raise Failure("the send ended or stalled at %d of %d files; see %s" % (len(self.acknowledged()), n, self.out))
            time.sleep(0.005)

    def end(self):
        self.process.wait(120)
        return self.acknowledged()


def same_file(sent, path):
    """Whether pydicom reads the same elements from the file sent and the
    file archived, trailing padding apart (PS3.10 7.2)."""
    a, b = dcmread(sent), dcmread(path)
    return all(b.get(e.tag) == e for e in a if e.keyword != "DataSetTrailingPadding")


def whereabouts(p, files):
    """Where each file a sender was told is kept is now, judged by its SOP
    Instance UID: {"archived", "uncatalogued", "held", "lost", "different":
    [files]}. Archived is in the catalog with its object on the storage, equal
    to the file sent; uncatalogued is on the storage alone; held is in
    quarantine with its bytes."""
    out = {k: [] for k in ("archived", "uncatalogued", "held", "lost", "different")}
    rows = {r["uid"]: r["storage_key"] for r in p.held()}
    objects = {n[:-len(".dcm")]: os.path.join(d, n) for d, _, names in os.walk(os.path.join(p.storage_root(), "data")) for n in names if n.endswith(".dcm")}
    quarantined = {f.get("sopInstanceUid") for f in p.mj("quarantine", "list", TENANT, "--all").get("files", [])
                   if f["state"] == "QUARANTINE_STATE_HELD" and f.get("contentKept", True)}
    for path in files:
        uid = str(dcmread(path, stop_before_pixels=True).SOPInstanceUID)
        if uid in rows and os.path.exists(os.path.join(p.storage_root(), rows[uid])):
            kind = "archived" if same_file(path, os.path.join(p.storage_root(), rows[uid])) else "different"
        elif uid in objects:
            kind = "uncatalogued" if same_file(path, objects[uid]) else "different"
        else:
            kind = "held" if uid in quarantined else "lost"
        out[kind].append(path)
    return out


def say(where):
    """A line of whereabouts' counts."""
    return ", ".join("%d %s" % (len(v), {"uncatalogued": "on the storage but not in the catalog"}.get(k, k)) for k, v in where.items() if v or k in ("archived", "held", "lost"))
