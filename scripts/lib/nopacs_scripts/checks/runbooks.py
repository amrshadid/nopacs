# SPDX-License-Identifier: Apache-2.0
"""Run the runbooks of docs/operate/runbooks as they are written.

Each page's marked shell blocks are taken from the page itself and run in
order, page after page, as a person who follows the series does: on one fresh
installation of this tree's programs, with the master and the tenant on a
Postgres server in a container of its own, and synthetic studies sent by
dcmtk's storescu. A block that fails, or a check that prints anything but the
text the page shows, fails the run. The restore is rehearsed on a second host
with a Postgres of its own; the upgrade runs on an installation the older
release made, built from its tag. The Undo blocks run at the end, the last
page's first. What a page says to do by hand is listed, not run.

nopacs_scripts.runbooks says how a block is marked, and which names of the
pages are replaced here (addresses, ports, the root of the disk) and which
programs are stand-ins (sudo, systemctl, psql, install).

Needs Docker, dcmtk's storescu, jq, curl, openssl, git with the older
release's tag, and a Python with pydicom and its test files.
"""

import argparse
import copy
import os
import secrets
import shutil
import subprocess
import tempfile
import time

from pydicom import dcmread
from pydicom.uid import UltrasoundImageStorage

from nopacs_scripts import runbooks
from nopacs_scripts.net import free_port
from nopacs_scripts.report import Failure
from nopacs_scripts.upgrade import build_new, build_old
from nopacs_scripts.whole import DEFAULT_CORPUS, make_study

# The S3 server the storage driver is tested with (make s3-up), by its digest.
S3_IMAGE = "rustfs/rustfs@sha256:ee717072290bec9b11abfc0365f8310b00df1cd9b3639943edae47bdef05044a"
S3_KEY, S3_SECRET = "lab1-access-key", "change-this-secret"  # as runbook 03 writes them
UPGRADE = "09-upgrade.md"  # runs on an installation of the older release

# What the older release's installation is made with: the first runbooks, in
# the words that release knows.
OLD = """
sudo -u postgres psql -q -c "CREATE ROLE nopacs LOGIN PASSWORD 'change-this-password'" -c "CREATE DATABASE nopacs_master OWNER nopacs" -c "CREATE DATABASE nopacs_lab1 OWNER nopacs"
cat > /etc/nopacs/environment <<'ENV'
PGHOST=db1.example.org
PGPORT=5432
MASTER_DB=postgres://nopacs:change-this-password@/nopacs_master?sslmode=verify-full
LAB1_DB=postgres://nopacs:change-this-password@/nopacs_lab1?sslmode=verify-full
ENV
mkdir -p /etc/systemd/system/nopacs.service.d /srv/archive /var/backups/nopacs
echo 'ExecStart=/usr/local/bin/nopacs-server serve --data-dir /var/lib/nopacs --listen 127.0.0.1:0 --master-env MASTER_DB' > /etc/systemd/system/nopacs.service.d/local.conf
set -a; . /etc/nopacs/environment; set +a
export NOPACS_DATA_DIR=/var/lib/nopacs
nopacs-server init --master-env MASTER_DB
cp /var/lib/nopacs/key /safe/nopacs.key
systemctl start nopacs
until nopacs health > /dev/null 2>&1; do sleep 0.2; done
nopacs tenant create lab1 --db-env LAB1_DB
nopacs setting set storage.directory-roots fast=/srv/archive
nopacs setting set storage.reserve 1%,1GiB
nopacs setting set receiver.ports 11112 --tenant lab1
nopacs storage create lab1 main --type dir --root fast --path main
nopacs profile create lab1 research --base annex-e/basic:2026d
nopacs receiver create lab1 scanner1 --storage main --port 11112 --aet NOPACS --allow-aet PRISMA1 --profile research@1 --quiet-period 5s --enabled
until storescu -aet PRISMA1 -aec NOPACS +sd 127.0.0.1 11112 /srv/samples/ct > /dev/null 2>&1; do sleep 0.5; done
until [ "$(nopacs catalog studies lab1 --json | jq '.studies | length')" = 1 ]; do sleep 0.5; done
while nopacs reception list lab1 --in-progress | grep -q scanner1; do sleep 0.5; done
"""


class Container:
    """A server in a container with a name of this run, on a free port of
    127.0.0.1."""

    def __init__(self, docker, name, image, port, env, *command):
        self.docker, self.name, self.port = docker, name, free_port()
        settings = [x for k, v in env.items() for x in ("-e", "%s=%s" % (k, v))]
        r = subprocess.run([docker, "run", "-d", "--name", name, "-p", "127.0.0.1:%d:%d" % (self.port, port), *settings, image, *command],
                           capture_output=True, text=True, timeout=170)
        if r.returncode != 0:
            raise Failure("docker run %s: %s" % (image, r.stderr.strip()))

    def wait(self, *probe):
        """Waits until a command exits 0."""
        deadline = time.time() + 60
        while subprocess.run(probe, capture_output=True, timeout=60).returncode:
            if time.time() > deadline:
                raise Failure("the server %s does not answer" % self.name)
            time.sleep(0.2)


def samples(corpus, where):
    """The synthetic files the pages name: ct, a patient's study; us, an image
    whose header says ultrasound; typed, two studies with a name typed into
    the series description, a name no other element of the files has."""
    make_study(corpus, os.path.join(where, "ct"), "Sample^One", "SAMPLE-1", ["CT_small.dcm"] * 3)
    for path in make_study(corpus, os.path.join(where, "us"), "Sample^Two", "SAMPLE-2", ["CT_small.dcm"]):
        ds = dcmread(path)
        ds.Modality, ds.SOPClassUID, ds.file_meta.MediaStorageSOPClassUID = "US", UltrasoundImageStorage, UltrasoundImageStorage
        ds.save_as(path)
    for _ in range(2):
        for path in make_study(corpus, os.path.join(where, "typed"), "Sample^Three", "SAMPLE-3", ["MR_small.dcm"] * 2):
            ds = dcmread(path)
            ds.SeriesDescription = "T1 repeat for Okafor"
            ds.save_as(path)


class Run:
    """The hosts of one run and what came of each block."""

    def __init__(self, args, work):
        self.args, self.work, self.ok, self.by_hand, self.undo, self.wrong = args, work, 0, [], [], []
        self.hosts, self.servers = {}, []

    def prepare(self):
        """The three hosts, each with its Postgres, its programs and the
        synthetic files; the older release's installation is made."""
        new, old = build_new(self.args.go, self.work), build_old(self.args.go, self.args.tag, self.work)
        run = "nopacs-runbooks-%d-%s" % (os.getpid(), secrets.token_hex(3))
        docker = self.args.docker
        s3 = Container(docker, run + "-s3", self.args.s3_image, 9000, {"RUSTFS_ACCESS_KEY": S3_KEY, "RUSTFS_SECRET_KEY": S3_SECRET, "RUSTFS_ADDRESS": "0.0.0.0:9000"}, "/data")
        self.servers.append(s3)
        for name in ("live", "spare", "older"):
            pg = Container(docker, "%s-%s" % (run, name), self.args.postgres_image, 5432, {"POSTGRES_PASSWORD": secrets.token_hex(12)})
            self.servers.append(pg)
            h = self.hosts[name] = runbooks.Host(os.path.join(self.work, name), docker, pg.name, pg.port, s3.port, self.args.dcmtk)
            samples(self.args.corpus, h.root + "/srv/samples")
            for program in ("nopacs", "nopacs-server"):
                shutil.copy(os.path.join(old if name == "older" else new, program), h.root + "/usr/local/bin/")
        # The person with a key: the first host's files, a shell of their own.
        self.hosts["user"] = copy.copy(self.hosts["live"])
        shutil.copytree(new, self.hosts["older"].root + "/srv/nopacs-new")
        # The bucket the pages say is there: the server never makes one.
        s3.wait("curl", "-sSf", "-X", "PUT", "--aws-sigv4", "aws:amz:us-east-1:s3", "--user", S3_KEY + ":" + S3_SECRET, "http://127.0.0.1:%d/nopacs-lab1" % s3.port)
        for pg in self.servers[1:]:
            pg.wait(docker, "exec", pg.name, "pg_isready", "-q", "-h", "127.0.0.1")
        self.must(self.hosts["older"], OLD, "the installation of %s" % self.args.tag)

    def must(self, host, text, what):
        status, out = host.run(text)
        if status != 0:
            raise Failure("%s: exit %d\n%s\n%s" % (what, status, out.rstrip(), "\n".join("server: " + x for x in host.server_log())))
        return out

    def block(self, b):
        """Runs one block, compares a check's output, prints its line."""
        host = self.hosts[b.where or ("older" if b.page == UPGRADE else "live")]
        began = time.time()
        out = self.must(host, b.text, "FAIL %s (%s)" % (b, b.kind))
        wrong = runbooks.differs(host.here(b.want), out) if b.kind == "check" else ""
        if wrong:
            # The next blocks can still run, so one run shows every page
            # whose text is out of date.
            self.wrong.append("FAIL %s (check): %s\nAll it printed:\n%s" % (b, wrong, out.rstrip()))
            print(self.wrong[-1], flush=True)
            return
        self.ok += 1
        print("ok   %s %s%s, %.1f s" % (b, b.kind, " " + b.where if b.where else "", time.time() - began), flush=True)
        if self.args.show:
            print("\n".join("     | " + x for x in out.splitlines()), flush=True)

    def page(self, name, text):
        for b in runbooks.blocks(name, text):
            if b.kind == "by-hand":
                self.by_hand.append(b)
            elif b.kind == "undo":
                self.undo.append(b)
            else:
                self.block(b)
        if name.startswith("01-"):
            # A test machine's disk may be fuller than an archive's should
            # be: the default reserve would stop the receivers.
            self.must(self.hosts["live"], "nopacs setting set storage.reserve 1%,1GiB", "the reserve of a test machine")

    def close(self):
        for h in self.hosts.values():
            h.close()
        for s in self.servers:
            subprocess.run([self.args.docker, "rm", "-f", "-v", s.name], capture_output=True, timeout=120)


def main(argv):
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    p.add_argument("--go", default="go")
    p.add_argument("--dcmtk", default="", help="the directory of dcmtk's programs")
    p.add_argument("--docker", default="docker")
    p.add_argument("--postgres-image", default="postgres:18")
    p.add_argument("--s3-image", default=S3_IMAGE)
    p.add_argument("--corpus", default=DEFAULT_CORPUS, help="pydicom's test_files directory")
    p.add_argument("--tag", default="v0.1.0-rc.1", help="the older release the upgrade starts from")
    p.add_argument("--until", default="", help="stop after the page whose name begins so, with no undo")
    p.add_argument("--show", action="store_true", help="print what each block printed")
    p.add_argument("--list", action="store_true", help="check the pages' form and list their blocks, and run nothing")
    args = p.parse_args(argv)
    pages = runbooks.pages()
    if args.list:
        for name, text in pages.items():
            for b in runbooks.blocks(name, text):
                print(b, b.kind, b.where)
        return 0
    for tool in ("jq", "curl", "openssl", args.docker):
        if shutil.which(tool) is None:
            raise Failure("runbooks: no %s here" % tool)
    # A short path: a Unix socket's address holds 104 bytes on macOS.
    work = tempfile.mkdtemp(prefix="nrb.", dir="/tmp")
    run, began, failed = Run(args, work), time.time(), True
    try:
        run.prepare()
        for name, text in pages.items():
            run.page(name, text)
            if args.until and name.startswith(args.until):
                run.undo = []
                break
        for b in sorted(run.undo, key=lambda b: (b.page, -b.line), reverse=True):
            run.block(b)
        if run.wrong:
            raise Failure("%d checks printed something else than their page:\n%s" % (len(run.wrong), "\n".join(run.wrong)))
        failed = False
    finally:
        run.close()
        if failed:
            print("runbooks: the hosts' files are kept in %s" % work, flush=True)
        else:
            shutil.rmtree(work)
    for b in run.by_hand:
        print("not run: %s, marked as done by hand" % b)
    print("%d runbooks, %d blocks run, %d marked as done by hand, in %.0f s" % (len(pages), run.ok, len(run.by_hand), time.time() - began))
    return 0
