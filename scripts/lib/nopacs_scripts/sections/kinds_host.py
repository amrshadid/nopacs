# SPDX-License-Identifier: Apache-2.0
"""The installation the proof of kinds of imaging runs against, and how it
sends to it and reads it back.

One server on SQLite with a directory storage and two tenants: "lab", which
receives by DICOM (dcmtk's storescu) on five receivers, each a different way
of taking a file in, and "web", which receives by STOW-RS. lab's receivers:

  raw    as received, forwarding every reception to two DICOM peers
  basic  the Annex E basic profile
  longi  the longitudinal profile (dates shifted per patient)
  tmpl   the basic profile with pixel rules for ultrasound and angiography
  lists  the basic profile with the structured content and graphics options,
         a text list of planted words and a rule that keeps one value

Everything is made with the program's own commands; what is archived is read
by SQLite, hashlib and pydicom, and what is sent is read by the peers
(pynetdicom) and by curl. Nothing here imports nopacs' code.
"""

import json
import os
import subprocess
import time

from nopacs_scripts import deid as deidkit
from nopacs_scripts.db import query
from nopacs_scripts.net import free_ports
from nopacs_scripts.proc import store_successes
from nopacs_scripts.report import Failure
from nopacs_scripts.whole import Proof as WholeProof

TENANT, WEB = "lab", "web"
RECEIVERS = ("raw", "basic", "longi", "tmpl", "lists")
# The receivers whose profile shifts dates.
SHIFTING = ("longi",)
AETS = {"STORESCU": "the calling title every sender here uses"}
BAND = {"x": 0, "y": 0, "width": 64, "height": 12}
PLANTED_TERMS = ["Zorbulax", "Planterra Quillfeather", "Quillfeather"]

# The proposal option of dcmtk's storescu for each transfer syntax a file
# may be in; a syntax not listed is sent with the default proposal, which
# offers the uncompressed ones.
STORESCU_PROPOSAL = {
    "1.2.840.10008.1.2.4.50": "-xy", "1.2.840.10008.1.2.4.51": "-xx", "1.2.840.10008.1.2.4.70": "-xs", "1.2.840.10008.1.2.4.57": "-xs",
    "1.2.840.10008.1.2.4.90": "-xv", "1.2.840.10008.1.2.4.91": "-xw", "1.2.840.10008.1.2.4.80": "-xt", "1.2.840.10008.1.2.4.81": "-xu",
    "1.2.840.10008.1.2.4.102": "-xn", "1.2.840.10008.1.2.4.103": "-xl", "1.2.840.10008.1.2.4.107": "-x4", "1.2.840.10008.1.2.4.108": "-x5",
    "1.2.840.10008.1.2.5": "-xr", "1.2.840.10008.1.2.1.99": "-xd",
}

BASIC = {"bases": ["annex-e/basic:2026d"]}
LONGI = {"bases": ["nopacs/longitudinal:1"]}
TMPL = {"bases": ["annex-e/basic:2026d"], "pixelRules": [
    {"name": "band-%s" % m.lower(), "when": [{"subject": "CONDITION_SUBJECT_MODALITY", "equals": m}], "redact": {"rectangles": [BAND]},
     "reason": "the band this device writes names in"} for m in ("US", "XA")]}
LISTS = {"bases": ["annex-e/basic:2026d", "annex-e/clean-structured-content:2026d", "annex-e/clean-graphics:2026d"],
         "rules": [{"name": "keep-protocol", "selector": {"keyword": "ProtocolName"}, "action": {"keep": {}},
                    "reason": "kept as typed, so a planted word there is found by the check"}],
         "textLists": [{"name": "planted", "version": 1, "terms": PLANTED_TERMS}]}


class Host(WholeProof):
    """The run: its installation, its ports, the ways in, and its results."""

    def __init__(self, args):
        super().__init__(args, prefix="nopacs-kinds.")
        ports = free_ports(1 + len(RECEIVERS) + 3)
        self.api_port = ports[0]
        self.ports = dict(zip(RECEIVERS, ports[1:1 + len(RECEIVERS)]))
        self.peer_port, self.narrow_port, self.qr_peer_port = ports[1 + len(RECEIVERS):]
        self.counts = {"ok": 0, "FAIL": 0, "skip": 0}
        self.files = os.path.join(self.work, "files")
        self.numbers = []
        self.web_key = ""
        self.cleanups = []

    # ---- the installation ----

    def profile(self, name, doc, note):
        """Stores a document as the first version of a profile of lab;
        returns NAME@1."""
        path = os.path.join(self.work, "%s.json" % name)
        with open(path, "w") as f:
            json.dump(doc, f)
        self.m("profile", "create", TENANT, name, "--document", path, "--note", note)
        return "%s@1" % name

    def install(self):
        """init, serve, the tenants, the profiles, two senders, the five
        receivers and the STOW-RS receiver of the second tenant."""
        os.makedirs(self.roots)
        self.build()
        self.m("init")
        self.serve()
        self.key = self.m("key", "create", "--holder", "kinds proof", "--no-expiry").splitlines()[0].strip()
        self.key_id = self.key.split("_")[1]
        self.m("setting", "set", "storage.directory-roots", "fast=" + self.roots)
        # The default reserve (10% free) would stop the receivers on a disk
        # that is nearly full, which says nothing about what is proved here.
        self.m("setting", "set", "storage.reserve", "1%,1GiB")
        self.m("setting", "set", "sender.destinations", "127.0.0.1 ports=%d,%d,%d" % (self.peer_port, self.narrow_port, self.qr_peer_port))
        for t in (TENANT, WEB):
            self.m("tenant", "create", t)
            self.m("setting", "set", "receiver.allow-as-received", "true", "--tenant", t)
            self.m("grant", "set", self.key_id, "--role", "admin", "--tenant", t)
            self.m("storage", "add", t, "main", "--type", "dir", "--root", "fast", "--path", "main")
        self.m("setting", "set", "receiver.ports", ",".join(str(p) for p in self.ports.values()), "--tenant", TENANT)
        refs = {"basic": self.profile("basic", BASIC, "the basic profile"), "longi": self.profile("longi", LONGI, "dates shifted per patient"),
                "tmpl": self.profile("tmpl", TMPL, "bands filled for ultrasound and angiography"),
                "lists": self.profile("lists", LISTS, "structured content, graphics and a text list")}
        for name in ("peer", "narrow"):
            self.m("sender", "add", TENANT, name, "--type", "dimse", "--host", "127.0.0.1", "--port",
                   str(self.peer_port if name == "peer" else self.narrow_port), "--called-aet", name.upper(), "--calling-aet", "NOPACS",
                   "--max-associations", "1", "--enabled", "--allow-identified")
        common = ["--aet", "ARCHIVE", "--allow-aet", "STORESCU", "--quiet-period", "5s", "--enabled"]
        self.m("receiver", "add", TENANT, "raw", "--storage", "main", "--port", str(self.ports["raw"]), "--as-received",
               "--forward-to", "peer", "--forward-to", "narrow", *common)
        for r in ("basic", "longi", "tmpl", "lists"):
            self.m("receiver", "add", TENANT, r, "--storage", "main", "--port", str(self.ports[r]), "--profile", refs[r], *common)
        self.wait_receivers(RECEIVERS, TENANT)
        self.m("receiver", "add", WEB, "web", "--type", "stow", "--storage", "main", "--allow-key", self.key_id, "--quiet-period", "5s", "--enabled")

    # ---- sending, with dcmtk ----

    def storescu_files(self, port, entries):
        """Sends the files of entries (dicts with path, syntax and meta)
        with dcmtk's storescu, one association for each transfer syntax
        proposal; returns how many were answered success and the output."""
        exe = os.path.join(self.args.dcmtk, "storescu") if self.args.dcmtk else "storescu"
        groups = {}
        for e in entries:
            key = ("-f" if not e["meta"] else "", STORESCU_PROPOSAL.get(e["syntax"], ""))
            groups.setdefault(key, []).append(e["path"])
        ok, out = 0, ""
        for (read, propose), paths in sorted(groups.items()):
            cmd = [exe, "-v", "-R", "-aet", "STORESCU", "-aec", "ARCHIVE"] + [x for x in (read, propose) if x] + ["127.0.0.1", str(port), *paths]
            p = subprocess.run(cmd, capture_output=True, text=True, timeout=590)
            text = p.stdout + p.stderr
            ok += store_successes(text)
            out += text
        return ok, out

    # ---- the catalog, read by SQLite ----

    def q(self, sql, *params, tenant=TENANT):
        return query(self.catalog(tenant), sql, *params)

    def receptions(self, receiver, tenant=TENANT):
        return {r["id"] for r in self.q("SELECT id FROM receptions WHERE receiver = ?", receiver, tenant=tenant)}

    def settle(self, receiver, before, tenant=TENANT, timeout=300):
        """Waits until the receiver has receptions not in before, every one
        of them has ended, and none has appeared for two seconds; returns
        their ids."""
        deadline = time.time() + timeout
        stable_since, last = None, None
        while time.time() < deadline:
            rows = [r for r in self.q("SELECT id, ended FROM receptions WHERE receiver = ?", receiver, tenant=tenant) if r["id"] not in before]
            ids = frozenset(r["id"] for r in rows)
            if rows and all(r["ended"] for r in rows):
                if ids != last:
                    stable_since, last = time.time(), ids
                elif time.time() - stable_since >= 2:
                    return set(ids)
            else:
                last = None
            time.sleep(0.2)
        raise Failure("the receptions of %s did not end in %d s" % (receiver, timeout))

    def archived(self, receptions, tenant=TENANT):
        return deidkit.instances_of(lambda sql, *a: self.q(sql, *a, tenant=tenant), sorted(receptions))

    def held(self, receptions, tenant=TENANT):
        if not receptions:
            return []
        marks = ",".join("?" * len(receptions))
        return self.q("SELECT * FROM quarantine WHERE reception_id IN (%s)" % marks, *sorted(receptions), tenant=tenant)

    def stored_path(self, row, tenant=TENANT):
        return os.path.join(self.roots, tenant, "main", row["storage_key"])

    # ---- DICOMweb, by curl ----

    def web(self, path, accept, *extra, key=None):
        """GET path with the Accept header; returns (status, headers, body)."""
        code, headers, body, _ = self.curl(path, "-H", "Accept: " + accept, *extra, key=key)
        return code, headers, body

    def wait_jobs_ended(self, timeout=240):
        """Waits until no job of lab is queued or running (the forwarding
        jobs of the receptions have ended); raises Failure at the deadline."""
        deadline = time.time() + timeout
        while time.time() < deadline:
            if not self.mj("job", "list", TENANT, "--in-progress").get("jobs"):
                return
            time.sleep(1)
        raise Failure("the jobs of %s had not ended after %d s" % (TENANT, timeout))

    def stop_all(self):
        """Ends the server and what the proof started beside it."""
        for f in self.cleanups:
            try:
                f()
            except Exception as e:  # noqa: BLE001 - a peer already stopped is no failure of the run
                print("   (cleanup: %r)" % e, flush=True)
        self.cleanups = []
        self.stop()
