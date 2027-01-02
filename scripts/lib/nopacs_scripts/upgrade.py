# SPDX-License-Identifier: Apache-2.0
"""What the check of an upgrade uses that is not a check: the old version
built from its tag and this tree's build beside it, an installation the old
one makes, the two kinds of database it may be on (SQLite, read by SQLite
itself; Postgres, read by psql), and copies of both that bring the
installation back to the moment before an upgrade. Nothing here imports
nopacs' code.
"""

import collections
import json
import os
import shlex
import shutil
import sqlite3
import subprocess
import tarfile
import time
import urllib.parse

from nopacs_scripts.paths import ROOT
from nopacs_scripts.proc import build_binaries
from nopacs_scripts.report import Failure
from nopacs_scripts.whole import HELD, Proof

MASTER_ENV = "NOPACS_UPGRADE_MASTER"  # holds the master's address when it is a Postgres database
TENANT_ENV = "NOPACS_UPGRADE_TENANT"  # the same for the tenant's
SECOND_ENV = "NOPACS_UPGRADE_SECOND"  # the same for the second tenant's
TENANT = "lab"
SECOND = "lab2"  # the second tenant: a directory storage with a replica, and an S3 storage

# The databases of an installation by the name this module reads them under:
# the master, the first tenant's and the second's.
DATABASES = ("master", "tenant", "second")


def build_old(go, tag, where):
    """Builds the two programs of the version tagged, from git archive, into
    where/old; the source is removed once they are built."""
    src, out = os.path.join(where, "source"), os.path.join(where, "old")
    os.makedirs(src)
    os.makedirs(out)
    archive = os.path.join(where, "source.tar")
    subprocess.run(["git", "-C", ROOT, "archive", "--format=tar", "-o", archive, tag], check=True)
    with tarfile.open(archive) as t:
        t.extractall(src)  # git wrote it from this repository's own tag
    for name in ("nopacs", "nopacs-server"):
        subprocess.run([go, "build", "-o", os.path.join(out, name), "./cmd/" + name], check=True, cwd=src)
    shutil.rmtree(src)
    os.remove(archive)
    return out


def build_new(go, where):
    """Builds this tree's two programs into where/new."""
    out = os.path.join(where, "new")
    os.makedirs(out)
    build_binaries(go, os.path.join(out, "nopacs"), os.path.join(out, "nopacs-server"), cwd=ROOT)
    return out


def plain(value):
    """A value of a row as text that compares: bytes as hexadecimal, a JSON
    value in one form."""
    if isinstance(value, bytes):
        return value.hex()
    if isinstance(value, (dict, list)):
        return json.dumps(value, sort_keys=True)
    return value


class SqliteDatabases:
    """The master and the tenant as files of the data directory, read by
    SQLite. A copy of the data directory is a copy of them."""

    kind = "sqlite"
    master_args = ()
    restore_args = ()
    rebuild = {}

    def __init__(self, p):
        self.p = p

    def path(self, which):
        if which == "master":
            return os.path.join(self.p.data, "master.db")
        return self.p.catalog(SECOND if which == "second" else TENANT)

    def tenant_args_of(self, name):
        """Nothing: a tenant's database is a file of the data directory."""
        return ()

    def rows(self, which, sql):
        """The rows of a query as dictionaries, read only. A file whose
        write-ahead log a killed server left is recovered by SQLite first."""
        db = sqlite3.connect("file:%s?mode=ro" % self.path(which), uri=True, timeout=30)
        db.row_factory = sqlite3.Row
        try:
            return [dict(r) for r in db.execute(sql)]
        finally:
            db.close()

    def execute(self, which, sql):
        db = sqlite3.connect(self.path(which), timeout=30)
        try:
            db.executescript(sql)
        finally:
            db.close()

    def tables(self, which):
        """{table: its columns}."""
        names = [r["name"] for r in self.rows(which, "SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%'")]
        return {n: [r["name"] for r in self.rows(which, "SELECT name FROM pragma_table_info('%s')" % n)] for n in names}

    def whole(self, which):
        """What SQLite's own integrity and foreign key checks say; "ok" when whole."""
        said = [r["integrity_check"] for r in self.rows(which, "PRAGMA integrity_check")]
        broken = self.rows(which, "PRAGMA foreign_key_check")
        return "ok" if said == ["ok"] and not broken else "%s; %d broken references" % (said[:3], len(broken))

    def schema(self, which):
        """Every table, index, view and trigger as SQLite holds its text."""
        return sorted((r["type"], r["name"], r["sql"] or "") for r in self.rows(which, "SELECT type, name, sql FROM sqlite_schema"))

    def kill_in_migration(self, target, table="", which="tenant"):
        """Starts the server and kills it (SIGKILL) as soon as the database
        (the tenant, or the master) is seen at version target, while the next
        file is applied or about to be; table is Postgres's alone. Returns
        what was seen."""
        db = sqlite3.connect(self.path(which), timeout=30, isolation_level=None)
        try:
            self.p.start()
            while db.execute("SELECT max(version) FROM schema_migrations").fetchone()[0] < target:
                if self.p.server.poll() is not None:
                    raise Failure("the server exited before the kill: %s" % " | ".join(self.p.log()[-3:]))
            self.p.kill9()
        finally:
            db.close()
        return "killed as version %d was seen" % target

    # A copy of the data directory is a copy of both files, and an empty one
    # holds neither, so nothing is left to do here.

    def copy(self):
        """Nothing: the data directory holds both."""

    def back(self):
        """Nothing: the data directory holds both."""

    def empty(self):
        """Nothing: the data directory holds both."""

    def drop(self):
        """Nothing: the data directory holds both."""


class PostgresDatabases:
    """The master and the tenant as two databases of this run's own on a
    server, read by psql. A copy is a database made from them as a template."""

    kind = "postgres"
    master_args = ("--master-env", MASTER_ENV)
    restore_args = ("--scratch-schema", "rebuild")
    rebuild = {"scratchSchema": "rebuild"}

    def __init__(self, p, address, psql):
        self.p, self.command = p, shlex.split(psql)
        stem = "nopacs_upgrade_%d_%d" % (os.getpid(), time.time())
        self.names = {"master": stem + "_master", "tenant": stem + "_tenant", "second": stem + "_second"}
        base = urllib.parse.urlsplit(address)
        for which, env in (("master", MASTER_ENV), ("tenant", TENANT_ENV), ("second", SECOND_ENV)):
            os.environ[env] = urllib.parse.urlunsplit((base.scheme, base.netloc, "/" + self.names[which], base.query, ""))
            self.psql("postgres", "CREATE DATABASE " + self.names[which])
        for which in ("tenant", "second"):
            self.psql(self.names[which], "CREATE SCHEMA rebuild")  # where a rebuild makes its shadow of the catalog

    def tenant_args_of(self, name):
        """The environment variable that holds the address of the database a tenant is made on."""
        return ("--db-env", SECOND_ENV if name == SECOND else TENANT_ENV)

    def psql(self, db, sql):
        r = subprocess.run([*self.command, "-X", "-d", db, "-v", "ON_ERROR_STOP=1", "-tAq", "-c", sql], capture_output=True, text=True, timeout=120)
        if r.returncode != 0:
            raise Failure("psql: %s" % r.stderr.strip())
        return r.stdout.strip()

    def rows(self, which, sql):
        return json.loads(self.psql(self.names[which], "SELECT coalesce(json_agg(answer), '[]') FROM (%s) AS answer" % sql))

    def execute(self, which, sql):
        self.psql(self.names[which], sql)

    def tables(self, which):
        out = {}
        for r in self.rows(which, "SELECT c.table_name AS t, c.column_name AS c FROM information_schema.columns c JOIN information_schema.tables b "
                           "USING (table_schema, table_name) WHERE c.table_schema = 'public' AND b.table_type = 'BASE TABLE' ORDER BY c.ordinal_position"):
            out.setdefault(r["t"], []).append(r["c"])
        return out

    def whole(self, which):
        """Postgres keeps its own pages whole; what a half run migration would
        leave is an index or a constraint not valid."""
        bad = self.rows(which, "SELECT indexrelid::regclass::text AS name FROM pg_index WHERE NOT indisvalid UNION ALL "
                        "SELECT conname FROM pg_constraint WHERE NOT convalidated")
        return "ok" if not bad else "not valid: %s" % [r["name"] for r in bad]

    def schema(self, which):
        """Every column, index, constraint and view as Postgres prints it."""
        return sorted((r["kind"], r["name"], r["text"]) for r in self.rows(which, """
            SELECT 'column' AS kind, table_name || '.' || column_name AS name, concat_ws(' ', data_type, is_nullable, column_default, collation_name) AS text
                FROM information_schema.columns WHERE table_schema = 'public'
            UNION ALL SELECT 'index', indexname, indexdef FROM pg_indexes WHERE schemaname = 'public'
            UNION ALL SELECT 'constraint', conrelid::regclass || '.' || conname, pg_get_constraintdef(oid) FROM pg_constraint
                WHERE connamespace = 'public'::regnamespace
            UNION ALL SELECT 'view', viewname, definition FROM pg_views WHERE schemaname = 'public'"""))

    def kill_in_migration(self, target, table, which="tenant"):
        """Starts the server while another session reads table of the
        database (the tenant, or the master), so the file after version
        target, which alters it, stops half way, not committed, waiting for
        that session (schema_migrations is not altered but written, at the end
        of every file: a session that lets others only read it holds that up);
        kills the server there (SIGKILL) and lets the session go. Returns what
        was seen."""
        name = self.names[which]
        mode = "SHARE" if table == "schema_migrations" else "ACCESS SHARE"
        waiting = "SELECT count(*) AS n FROM pg_locks WHERE NOT granted AND relation = '%s'::regclass" % table
        reader = subprocess.Popen([*self.command, "-X", "-q", "-d", name, "-c", "SET application_name = 'nopacs_upgrade_reader'", "-c",
                                   "BEGIN; LOCK TABLE %s IN %s MODE; SELECT pg_sleep(120)" % (table, mode)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            self._until("SELECT count(*) AS n FROM pg_locks WHERE granted AND relation = '%s'::regclass" % table, "the reading session took no lock", which)
            self.p.start()
            self._until(waiting, "no migration waited for the table %s" % table, which)
            at = self.p.version(which)
            self.p.kill9()
        finally:
            self.psql("postgres", "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '%s' AND application_name = 'nopacs_upgrade_reader'" % name)
            reader.wait(60)
        if at != target:
            raise Failure("the file that waited follows version %d, not %d" % (at, target))
        return "killed inside the file after version %d, its change of %s waiting (pg_locks)" % (at, table)

    def _until(self, sql, why, which="tenant"):
        """Waits until a query of a database (the tenant's by default)
        counts one or more."""
        deadline = time.time() + 30
        while not self.rows(which, sql)[0]["n"]:
            if time.time() > deadline:
                raise Failure(why)
            time.sleep(0.05)

    def _remake(self, name, template=""):
        self.psql("postgres", "DROP DATABASE IF EXISTS %s WITH (FORCE)" % name)
        self.psql("postgres", "CREATE DATABASE %s%s" % (name, " TEMPLATE " + template if template else ""))

    def copy(self):
        for name in self.names.values():
            self._remake(name + "_copy", name)

    def back(self):
        for name in self.names.values():
            self._remake(name, name + "_copy")

    def empty(self):
        """Both databases made again with nothing in them, as a restore asks,
        and the schema a tenant's catalog is rebuilt in."""
        for name in self.names.values():
            self._remake(name)
        for which in ("tenant", "second"):
            self.psql(self.names[which], "CREATE SCHEMA rebuild")

    def drop(self):
        for name in self.names.values():
            for n in (name, name + "_copy"):
                self.psql("postgres", "DROP DATABASE IF EXISTS %s WITH (FORCE)" % n)


class Installation(Proof):
    """An installation the old version makes and either version serves."""

    def __init__(self, args, programs, kind):
        super().__init__(args, prefix="up.", under=args.work)
        self.programs, self.logs, self.saved = programs, 0, os.path.join(self.work, "saved")
        self.use("old")
        self.db = SqliteDatabases(self) if kind == "sqlite" else PostgresDatabases(self, args.postgres, args.psql)

    def use(self, version):
        """Replaces both programs, as a person does: "old" or "new"."""
        self.bin, self.sbin = (os.path.join(self.programs[version], n) for n in ("nopacs", "nopacs-server"))

    def build(self):
        """Both versions are built once, before any installation."""

    def run(self, *args, data=None):
        if args[0] in ("init", "backup") and args[:2] != ("backup", "verify"):
            args = (*args, *self.db.master_args)
        return super().run(*args, data=data)

    def log_path(self):
        return os.path.join(self.work, "serve-%02d.log" % self.logs)

    def log(self):
        """The running server's log, one line each."""
        with open(self.log_path(), errors="replace") as f:
            return [x.strip() for x in f if x.strip()]

    def start(self, data=None):
        """Starts the server, with a log of its own, and does not wait."""
        self.logs += 1
        with open(self.log_path(), "w") as log:
            self.server = subprocess.Popen([self.sbin, "--data-dir", data or self.data, "serve", "--listen", "127.0.0.1:%d" % self.api_port,
                                            *self.db.master_args], stdout=log, stderr=log)

    def serve(self, data=None):
        self.start(data)
        for _ in range(600):
            if self.server.poll() is not None:
                raise Failure("the server exited %d at its start: %s" % (self.server.returncode, " | ".join(self.log()[-3:])))
            if self.run("whoami", data=data).returncode == 0:
                return
            time.sleep(0.1)
        raise Failure("the server did not answer; see %s" % self.log_path())

    def refused(self, timeout=60):
        """Starts a server that should refuse; returns its exit status and
        what it said, or (None, ...) when it went on serving."""
        self.start()
        try:
            code = self.server.wait(timeout)
        except subprocess.TimeoutExpired:
            self.stop()
            code = None
        return code, " | ".join(self.log()[-3:])

    def m(self, *args):
        if args[:2] == ("tenant", "create"):
            args = (*args, *self.db.tenant_args_of(args[2]))
        return super().m(*args)

    def held(self, tenant=TENANT, data=None):
        return self.db.rows("second" if tenant == SECOND else "tenant", HELD.replace("lower(hex(coalesce(i.archived_sha256, i.sha256)))",
                                                   "encode(coalesce(i.archived_sha256, i.sha256), 'hex')" if self.db.kind == "postgres"
                                                   else "lower(hex(coalesce(i.archived_sha256, i.sha256)))"))

    # ---- reading both databases whole ----

    def version(self, which):
        return self.db.rows(which, "SELECT max(version) AS v FROM schema_migrations")[0]["v"]

    def versions(self):
        """The version of the master, of the first tenant and of the second."""
        return tuple(self.version(which) for which in DATABASES)

    def rows(self, columns=None):
        """Every row of both databases, as {(database, table): (columns,
        Counter of rows)}; with columns, an earlier answer, each table's rows
        in the columns it had then, None for a table or a column gone."""
        out = {}
        for which in DATABASES:
            tables = self.db.tables(which)
            for name in sorted(tables) if columns is None else [t for w, t in columns if w == which]:
                cols = tables.get(name) if columns is None else columns[which, name][0]
                if cols is None or not set(cols) <= set(tables.get(name, [])):
                    out[which, name] = None
                    continue
                got = self.db.rows(which, "SELECT %s FROM %s" % (", ".join('"%s"' % c for c in cols), name))
                out[which, name] = (cols, collections.Counter(tuple(plain(r[c]) for c in cols) for r in got))
        return out

    # ---- back to the moment before the upgrade ----

    def save(self):
        """Keeps a copy of the stopped installation: its data directory and
        its databases. The storages are not touched by an upgrade, which the
        check proves apart."""
        shutil.copytree(self.data, self.saved, ignore=shutil.ignore_patterns("*.sock"))
        self.db.copy()

    def back(self):
        """Puts the stopped installation back as save found it."""
        shutil.rmtree(self.data)
        shutil.copytree(self.saved, self.data)
        self.db.back()

    def close(self):
        """Stops the server and drops this run's databases."""
        self.stop()
        self.db.drop()
