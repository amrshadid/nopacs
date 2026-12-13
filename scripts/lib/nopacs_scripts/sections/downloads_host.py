# SPDX-License-Identifier: Apache-2.0
"""What the download-packages proof does to the server and over HTTP: run the
program, set the installation up, call the API and fetch a link with curl."""

import hashlib
import json
import os
import subprocess
import time

from nopacs_scripts.report import Failure

PATTERN = r"^proj/(?P<study>[^/]+)/(?P<series>[^/]+)/[^/]+$"
QUIET = "5s"  # the least quiet period a receiver takes
ENDED = ("JOB_STATE_DONE", "JOB_STATE_PARTIAL", "JOB_STATE_FAILED", "JOB_STATE_CANCELED")


def sha256_of(path):
    """The SHA-256 of a file in hexadecimal, read in blocks."""
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()


class Host:
    """The server under proof and the ways to reach it; mixed into the run."""

    def run(self, *args):
        """Runs a command of the program on the local socket; the process, not its output."""
        return subprocess.run([self.exe(*args), "--data-dir", self.data, *args], capture_output=True, text=True, timeout=180)

    def m(self, *args):
        """Runs a command and returns its output; a failure stops the run."""
        p = self.run(*args)
        if p.returncode != 0:
            raise Failure("nopacs %s: exit %d: %s" % (" ".join(args), p.returncode, p.stderr.strip()))
        return p.stdout

    def serve(self):
        """Starts the server on the proof's port and waits until it answers."""
        log = open(os.path.join(self.work, "serve.log"), "a")
        self.server = subprocess.Popen([self.sbin, "--data-dir", self.data, "serve", "--listen", "127.0.0.1:%d" % self.api_port],
                                       stdout=log, stderr=log)
        for _ in range(300):
            if self.server.poll() is not None:
                raise Failure("the server exited at its start; see serve.log")
            if self.run("whoami").returncode == 0:
                return
            time.sleep(0.1)
        raise Failure("the server did not answer")

    def restart(self):
        """Ends the server as a person does and starts it again on the same port and data."""
        self.stop()
        self.serve()

    @property
    def base(self):
        return "http://127.0.0.1:%d" % self.api_port

    def make_key(self, holder, *flags):
        """Makes a key on the local socket and returns it (the first line of the command's output)."""
        out = self.m("key", "create", "--holder", holder, *flags)
        key = out.splitlines()[0].strip()
        if not key.startswith("nopacs_"):
            raise Failure("key create did not print a key")
        return key

    def setup(self, tree):
        """Builds the binaries' data directory: tenants, storage, a de-identifying profile, import receivers and their imports."""
        os.makedirs(self.roots)
        self.m("init")
        self.serve()
        self.m("setting", "set", "storage.directory-roots", "fast=" + self.roots)
        # The default reserve (10% free) would stop the receivers on a disk that is nearly full, which says nothing about packages.
        self.m("setting", "set", "storage.reserve", "1%,1GiB")
        self.m("setting", "set", "import.roots", "asis=%s\nanon=%s" % (os.path.join(self.tree, "asis"), os.path.join(self.tree, "anon")))
        self.m("setting", "set", "download.package-lifetime", "7d")
        doc = os.path.join(self.work, "basic.json")
        with open(doc, "w") as f:
            json.dump({"bases": ["annex-e/basic:2026d"]}, f)
        for t in ("lab", "anon"):
            self.m("tenant", "create", t)
            self.m("setting", "set", "import.allowed-roots", "asis,anon", "--tenant", t)
            self.m("setting", "set", "receiver.allow-as-received", "true", "--tenant", t)
            self.m("storage", "add", t, "main", "--type", "dir", "--root", "fast", "--path", t)
            self.m("profile", "create", t, "basic", "--document", doc, "--note", "the proof's de-identifying profile")
        common = ["--type", "import", "--storage", "main", "--layout", "pattern", "--pattern", PATTERN, "--unit-depth", "2",
                  "--max-file-size", "4MiB", "--quiet-period", QUIET, "--enabled"]
        # A receiver that de-identifies may name only by hashed values.
        hashed = ["--naming-patient", "pat-{#StudyInstanceUID}", "--naming-study", "stu-{#StudyInstanceUID}", "--naming-series", "ser-{#SeriesInstanceUID}"]
        asis = ["--naming-patient", "{study}", "--naming-study", "{study}", "--naming-series", "{series}"]
        self.m("receiver", "add", "lab", "asis", "--root", "asis", "--as-received", *asis, *common)
        self.m("receiver", "add", "lab", "anon", "--root", "anon", "--profile", "basic@1", *hashed, *common)
        self.m("receiver", "add", "anon", "anon", "--root", "anon", "--profile", "basic@1", *hashed, *common)
        for tenant, receiver in (("lab", "asis"), ("lab", "anon"), ("anon", "anon")):
            job = self.mj("job", "import", tenant, receiver, "proj")["job"]["id"]
            deadline = time.time() + 170
            j = self.mj("job", "show", tenant, job)["job"]
            while j["state"] not in ENDED and time.time() < deadline:
                time.sleep(0.3)
                j = self.mj("job", "show", tenant, job)["job"]
            self.result("0 the import of %s into %s ends done" % (receiver, tenant), j["state"] == "JOB_STATE_DONE", "job %s" % j["state"])
        # The de-identified study's series, by the labels the archive made: whatever the as-received studies are not.
        for tenant in ("lab", "anon"):
            rows = [r.strip() for r in self.m("search", tenant, "--all", "--refs").splitlines() if r.strip()]
            self.anon_refs[tenant] = sorted(r for r in rows if not r.startswith(("stuA/", "stuB/")))
            self.result("0 %s holds the de-identified study's 2 series" % tenant, len(self.anon_refs[tenant]) == 2, "%s" % self.anon_refs[tenant])
        self.reader = self.make_key("proof reader", "--role", "reader", "--tenant", "lab", "--role", "reader", "--tenant", "anon", "--expires", "1d")
        self.masked = self.make_key("proof masked", "--masked", "--role", "reader", "--tenant", "lab", "--role", "reader", "--tenant", "anon", "--expires", "1d")

    # ---- HTTP, with curl ----

    def api(self, procedure, body, key=None):
        """Calls a procedure of the API with curl: (the HTTP status, the decoded JSON or the text)."""
        cmd = ["curl", "-sS", "-X", "POST", "-H", "Content-Type: application/json", "-H", "Authorization: Bearer " + (key or self.reader),
               "-d", json.dumps(body), "-w", "\n%{http_code}", self.base + "/nopacs.v1." + procedure]
        out = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
        text, _, status = out.stdout.rpartition("\n")
        try:
            return int(status), json.loads(text)
        except ValueError:
            return int(status or 0), text

    def make(self, body, key=None):
        """CreatePackage: the answer's document; a refusal stops the run."""
        status, doc = self.api("DownloadService/CreatePackage", body, key)
        if status != 200:
            raise Failure("CreatePackage %s: %s %s" % (json.dumps(body), status, doc))
        return doc

    def fetch(self, path, name, *args):
        """GETs a link with curl and no key: (the status, the headers by lower-case name, the file the body went to)."""
        self.n += 1
        hdr, body = os.path.join(self.scratch, "%03d-%s.hdr" % (self.n, name)), os.path.join(self.scratch, "%03d-%s" % (self.n, name))
        out = subprocess.run(["curl", "-sS", "-D", hdr, "-o", body, "-w", "%{http_code}", *args, self.base + path],
                             capture_output=True, text=True, timeout=300)
        if out.returncode != 0:
            raise Failure("curl %s: exit %d: %s" % (" ".join(args), out.returncode, out.stderr.strip()))
        fields = {}
        with open(hdr, encoding="latin-1") as f:
            for line in f:
                if ":" in line:
                    k, v = line.split(":", 1)
                    fields[k.strip().lower()] = v.strip()
        return int(out.stdout.strip() or 0), fields, body

    def empty_dir(self, name):
        """A new, empty directory for what an archive is extracted into: an archive is untrusted input."""
        self.n += 1
        path = os.path.join(self.scratch, "%03d-%s" % (self.n, name))
        os.makedirs(path)
        return path
