# SPDX-License-Identifier: Apache-2.0
"""The NoPACs installation the check runs beside the other products: one
tenant for each way in, so that the same files sent by six senders are six
archives and not one with duplicates, and one tenant for storage commitment
and rejection notes. The tenant pynetdicom sends to also sends on, and
answers queries and retrieves. Nothing here imports NoPACs' code.
"""

import json
import os
import shutil
import time

from nopacs_scripts.net import free_ports
from nopacs_scripts.paths import ROOT
from nopacs_scripts.proc import build_binaries
from nopacs_scripts.report import Failure
from nopacs_scripts.whole import QUIET, Proof
from nopacs_scripts.wholemore import failures

DIMSE = ("dcmtk", "pynetdicom", "orthanc", "dcm4chee")  # a tenant each, by the product that sends to it with C-STORE
WEB = ("orthanc-web", "web-client")  # a tenant each, by the product that sends to it with STOW-RS
MAIN = "pynetdicom"  # the tenant that sends on and is queried
ASK_COMMITMENT = ("orthanc", "dcm4chee")  # the tenants whose sender asks for a commitment as well
NOTES = "notes"  # the tenant for storage commitment and rejection notes
CALLERS = ("STORESCU", "PYNET", "ORTHANC", "DCM4CHEE")
# Where a caller may connect from: this machine, or a container of it.
RANGES = ("127.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")
ENDED = ("JOB_STATE_DONE", "JOB_STATE_PARTIAL", "JOB_STATE_FAILED", "JOB_STATE_CANCELED")


class Archive(Proof):
    """The installation, its tenants and their ports."""

    def __init__(self, args):
        super().__init__(args, prefix="compat.", under=args.work)
        ports = free_ports(len(DIMSE) + 5)
        self.ports = dict(zip((*DIMSE, NOTES), ports))
        self.storescp_port, self.scp_port, self.move_port, self.report_port = ports[len(DIMSE) + 1:]

    def install(self, orthanc, dcm4chee):
        """Makes everything with the program's own commands."""
        os.makedirs(self.roots)
        build_binaries(self.args.go, self.bin, self.sbin, cwd=ROOT)
        self.m("init")
        self.serve()
        self.key = self.m("key", "create", "--holder", "compatibility", "--no-expiry").splitlines()[0].strip()
        self.key_id = self.key.split("_")[1]
        self.m("setting", "set", "storage.directory-roots", "fast=" + self.roots)
        # The default reserve (10% free) would stop the receivers on a disk
        # that is nearly full, which says nothing about what is checked here.
        self.m("setting", "set", "storage.reserve", "1%,1GiB")
        self.m("setting", "set", "sender.allow-plain-http", "true")
        self.m("setting", "set", "sender.destinations", "127.0.0.1 ports=" + ",".join(map(str, (
            self.storescp_port, self.scp_port, self.move_port, self.report_port, orthanc.rest, orthanc.dimse, dcm4chee.http, dcm4chee.dimse))))
        for tenant in (*DIMSE, *WEB, NOTES):
            self.m("tenant", "create", tenant)
            self.m("setting", "set", "receiver.allow-as-received", "true", "--tenant", tenant)
            self.m("grant", "set", self.key_id, "--role", "admin", "--tenant", tenant)
            self.m("storage", "add", tenant, "main", "--type", "dir", "--root", "fast", "--path", "main")
        # The least time it waits for an instance it is asked to commit to and has not got.
        self.m("setting", "set", "commitment.timeout", "1m", "--tenant", NOTES)
        self.senders(orthanc, dcm4chee)
        for tenant in (*DIMSE, NOTES):
            self.m("setting", "set", "receiver.ports", str(self.ports[tenant]), "--tenant", tenant)
            self.m("receiver", "add", tenant, "in", "--storage", "main", "--port", str(self.ports[tenant]), "--aet", "NOPACS", "--quiet-period", QUIET,
                   "--as-received", "--enabled", *[x for c in CALLERS for x in ("--allow-aet", c)], *self.blocks(tenant))
            self.wait_receivers(("in",), tenant)
        for tenant in WEB:
            self.m("receiver", "add", tenant, "in", "--type", "stow", "--storage", "main", "--allow-key", self.key_id, "--quiet-period", QUIET, "--as-received", "--enabled")

    def senders(self, orthanc, dcm4chee):
        """The peers the main tenant sends to, and those a tenant
        reports a commitment to."""
        def dimse(tenant, name, port, aet):
            self.m("sender", "add", tenant, name, "--type", "dimse", "--host", "127.0.0.1", "--port", str(port), "--called-aet", aet, "--calling-aet", "NOPACS",
                   "--enabled", "--allow-identified")
        dimse(MAIN, "storescp", self.storescp_port, "STORESCP")
        dimse(MAIN, "pynetdicom", self.scp_port, "PYNET")
        dimse(MAIN, "movescu", self.move_port, "MOVESCU")
        dimse(MAIN, "orthanc", orthanc.dimse, orthanc.aet)
        dimse(MAIN, "dcm4chee", dcm4chee.dimse, dcm4chee.aet)
        for name, url in (("orthanc-web", orthanc_web(orthanc)), ("dcm4chee-web", dcm4chee.url())):
            self.m("sender", "add", MAIN, name, "--type", "stow", "--url", url, "--authentication", "none", "--enabled", "--allow-identified",
                   "--max-instances-per-request", "1")
        dimse("orthanc", "orthanc", orthanc.dimse, orthanc.aet)
        dimse("dcm4chee", "dcm4chee", dcm4chee.dimse, dcm4chee.aet)
        dimse(NOTES, "pynetdicom", self.report_port, "PYNET")

    def blocks(self, tenant):
        """What a receiver answers besides C-STORE."""
        def callers(flag):
            return [x for c in CALLERS for r in RANGES for x in (flag, "%s@%s" % (c, r))]
        if tenant == MAIN:
            return ["--qr-find", "--qr-move", "--qr-get", "--qr-allow-identified", *callers("--qr-caller"),
                    *[x for d in ("movescu", "pynetdicom", "orthanc") for x in ("--qr-destination", d)]]
        if tenant in ASK_COMMITMENT:
            return ["--commit-destination", tenant, *callers("--commit-caller")]
        if tenant == NOTES:
            return ["--commit-destination", "pynetdicom", *callers("--commit-caller"), *callers("--rejection-caller"),
                    *[x for t in ("quality", "patient-safety", "worklist", "retention", "withdrawn") for x in ("--rejection-title", t)]]
        return []

    def web_url(self, tenant, host="127.0.0.1", port=None):
        """A tenant's DICOMweb service."""
        return "http://%s:%d/tenants/%s/dicom-web" % (host, port or self.api_port, tenant)

    # ---- what arrived ----

    def archived(self, tenant, want, timeout=120):
        """Waits until the tenant's receptions have ended and it holds want
        instances, or no more come; returns {SOP Instance UID: (path, row)}
        read from the catalog by SQLite and from the storage."""
        deadline, last, since = time.time() + timeout, -1, time.time()
        while time.time() < deadline:
            rows = self.held(tenant)
            if len(rows) >= want:
                break
            if len(rows) != last:
                last, since = len(rows), time.time()
            if time.time() - since > 20:
                break
            time.sleep(0.5)
        if want:
            self.wait_receptions_ended(tenant)
        return {r["uid"]: (os.path.join(self.storage_root(tenant), r["storage_key"]), r) for r in self.held(tenant)}

    def quarantined(self, tenant):
        """{SOP Instance UID: reason} of the files the tenant holds in quarantine."""
        return {f.get("sopInstanceUid", "?"): f.get("reason", "").replace("QUARANTINE_REASON_", "").lower()
                for f in self.mj("quarantine", "list", tenant, "--all").get("files", [])}

    # ---- sending on ----

    def send_all(self, sender, rows, timeout=600):
        """One send job for each study of the main tenant; returns {SOP
        Instance UID: why it was not sent} once all have ended."""
        targets = os.path.join(self.work, "targets.txt")
        with open(targets, "w") as f:
            f.writelines(sorted({"%s/%s\n" % (r["patient"], r["study"]) for r in rows}))
        made = json.loads(self.m("job", "create", MAIN, "--sender", sender, "--file", targets, "--json"))
        ids = [j["id"] for j in made.get("jobs", [])]
        if len(ids) != len({r["study"] for r in rows}):
            raise Failure("job create made %d jobs for %d studies" % (len(ids), len({r["study"] for r in rows})))
        deadline, why = time.time() + timeout, {}
        for i in ids:
            while True:
                j = self.mj("job", "show", MAIN, i)["job"]
                if j["state"] in ENDED:
                    break
                if time.time() > deadline:
                    raise Failure("a job to %s has not ended after %d s: %s" % (sender, timeout, j["state"]))
                time.sleep(0.3)
            if j["state"] != "JOB_STATE_DONE" or int(j["counts"].get("instancesWarned", 0)):
                for x in failures(self, MAIN, i):
                    why[x.get("instanceId", "?")] = "%s %s" % (x.get("code", "").replace("SEND_FAILURE_CODE_", "").lower(), x.get("peerStatus") or x.get("detail") or "")
        return why

    def remove(self):
        """Ends the server and deletes the work directory."""
        self.stop()
        shutil.rmtree(self.work)


def orthanc_web(orthanc):
    """The DICOMweb service of Orthanc's plugin."""
    return "http://127.0.0.1:%d/dicom-web" % orthanc.rest
