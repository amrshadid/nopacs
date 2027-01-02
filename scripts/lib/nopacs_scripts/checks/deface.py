# SPDX-License-Identifier: Apache-2.0
"""Defacing at reception, judged on real public head scans by tools that are
not nopacs.

The scans are IXI (T1 and T2 MR, NIfTI, turned here into DICOM series),
CQ500 (head CT, already DICOM) and OpenNeuro T1 scans that were defaced
before upload (a negative control). Each series is sent with dcmtk's
storescu to a real server built from this tree, to three tenants that
differ only in their receiver's setting: deface off (the reference for time
and memory), on, and required. What the archive then holds is read with
pydicom and compared:

  1. the tissue nopacs filled against the tissue pydeface's face mask takes
     from the same volume, within the field of view of pydeface's template
     (Dice coefficient, the share of pydeface's that is filled too, and the
     share filled beyond it; FSL's flirt does pydeface's registration);
  2. the voxels changed inside a brain mask from HD-BET (for CT, which HD-BET
     does not take, a mask of the soft tissue inside the skull made here);
  3. a view of the skin surface before and after from the front and from
     each side (the profiles show the cheeks, the jaw and the ears, which the
     front sees edge on), through deepface's detector, and the front views
     through its embedding model; a face found after on any view of a
     defaced series fails;
  4. the gate: a series defacing refuses is held under required and archived
     as received under on, with its reason;
  5. the time the archive step took with and without defacing and the
     server's peak resident memory while a series was received.

Nothing is downloaded here: the inputs are directories the caller filled
(docs/develop/testing.md says how). Nothing is written into the repository.
The run's results are kept as one JSON file per series in --cache, so a long
run can be made in parts (--only) and the table printed from what is there
(--table-only).

Usage: deface.py --server PATH --nopacs PATH --dcmtk DIR --tools BIN_DIR
                 --fsl DIR --cache DIR [--hdbet-device cpu|mps] [--ixi DIR ...] [--cq500 DIR]
                 [--openneuro DIR] [--only NAME,...] [--table-only]
                 [--work DIR] [--cq500-pick thin|both]

Exit status 0 when every series passed the gate checks and no brain voxel
changed; 1 otherwise, with the failing lines printed.
"""

import argparse
import glob
import json
import os
import platform
import shutil
import subprocess
import threading
import time

import numpy as np

from nopacs_scripts import defacekit as kit
from nopacs_scripts.net import free_ports
from nopacs_scripts.report import Failure

TENANTS = (("dfoff", "off"), ("dfon", "on"), ("dfreq", "required"))
QUIET = "5s"
# A CT head's skin against air, in Hounsfield units: the surface rendered.
CT_SKIN = -300.0


def parser():
    ap = argparse.ArgumentParser(description="defacing at reception on real public head scans")
    ap.add_argument("--server", help="the nopacs-server binary")
    ap.add_argument("--nopacs", help="the nopacs binary")
    ap.add_argument("--dcmtk", default="", help="the directory of dcmtk's programs")
    ap.add_argument("--tools", help="the bin directory of the environment that has pydeface, hd-bet and deepface")
    ap.add_argument("--hdbet-device", default="cpu", choices=("cpu", "mps", "cuda"), help="where HD-BET runs (default cpu)")
    ap.add_argument("--fsl", help="FSLDIR of a directory that has flirt in bin")
    ap.add_argument("--cache", required=True, help="where each series' results and views are kept")
    ap.add_argument("--ixi", action="append", default=[],
                    help="a directory holding IXI T1 or T2 NIfTI files (*.nii.gz, searched below it); repeat for more")
    ap.add_argument("--cq500", help="a directory of CQ500 studies, each unzipped in a folder of its own")
    ap.add_argument("--cq500-pick", default="thin", choices=("thin", "both"),
                    help="per study the series with the most slices, or also its thickest (default thin)")
    ap.add_argument("--openneuro", help="a directory holding defaced T1 NIfTI files (*.nii.gz, searched below it)")
    ap.add_argument("--only", default="", help="comma separated series names to run (default all found)")
    ap.add_argument("--table-only", action="store_true", help="print the table of the results in --cache and stop")
    ap.add_argument("--work", default="/tmp/nxd-proof", help="the server's directory (short: a socket path must fit)")
    return ap


# ---- the series ----

def find_cases(args):
    """The series to run, each a dict with a name, its source, modality,
    kind and its DICOM files; the MR ones are made from NIfTI files here, in
    the work directory."""
    cases = []
    series_dir = os.path.join(args.work, "series")
    roots = [(d, "IXI") for d in args.ixi] + ([(args.openneuro, "OpenNeuro (defaced)")] if args.openneuro else [])
    for root, source in roots:
        for path in sorted(glob.glob(os.path.join(root, "**", "*.nii.gz"), recursive=True)):
            name = os.path.basename(path)[:-len(".nii.gz")]
            site = ""
            for s in ("Guys", "HH", "IOP"):
                if "-%s-" % s in name:
                    site = s
            kind = "T2" if "T2" in name else "T1"
            cases.append({"name": name, "source": source + (" " + site if site else ""), "modality": "MR " + kind,
                          "nifti": path, "dir": os.path.join(series_dir, name), "control": source != "IXI"})
    if args.cq500:
        found = kit.series_in(args.cq500)
        for s in kit.pick_series(found, args.cq500_pick):
            name = "%s-%s" % (s["study"], s["kind"])
            cases.append({"name": name, "source": "CQ500", "modality": "CT %s %gmm" % (s["kind"], s["thickness"]),
                          "paths": s["paths"], "tilt": s["tilt"], "control": False})
    only = [x for x in args.only.split(",") if x]
    if only:
        cases = [c for c in cases if c["name"] in only]
    return cases


def materialize(case):
    """Writes the DICOM files of a case made from NIfTI; returns them."""
    if "paths" not in case:
        case["paths"] = kit.mr_series_from_nifti(case["nifti"], case["dir"], case["name"].replace("-", "")[:14],
                                                 description=case["modality"])
    return case["paths"]


# ---- the server ----

class Server:
    """A real server on its own data directory, and the commands that set it
    up; ends with stop()."""

    def __init__(self, args, tenants=TENANTS):
        self.args = args
        self.tenants = tenants
        self.work = args.work
        self.data = os.path.join(self.work, "data")
        self.roots = os.path.join(self.work, "roots", "fast")
        self.proc = None
        self.ports = {}

    def run(self, *a):
        return subprocess.run([self.args.nopacs, "--data-dir", self.data, *a], capture_output=True, text=True, timeout=300)

    def m(self, *a):
        p = self.run(*a)
        if p.returncode != 0:
            raise Failure("nopacs %s: exit %d: %s" % (" ".join(a), p.returncode, p.stderr.strip()))
        return p.stdout

    def mj(self, *a):
        return json.loads(self.m("--json", *a))

    def start(self):
        if os.path.exists(self.work):
            shutil.rmtree(self.work)
        os.makedirs(self.roots)
        subprocess.run([self.args.server, "--data-dir", self.data, "init"], check=True, capture_output=True)
        log = open(os.path.join(self.work, "serve.log"), "w")
        self.proc = subprocess.Popen([self.args.server, "--data-dir", self.data, "serve"], stdout=log, stderr=log)
        for _ in range(300):
            if self.proc.poll() is not None:
                raise Failure("the server exited at its start; see %s/serve.log" % self.work)
            if self.run("whoami").returncode == 0:
                break
            time.sleep(0.2)
        else:
            raise Failure("the server did not answer")
        self.m("setting", "set", "storage.directory-roots", "fast=" + self.roots)
        # The default reserve would stop a receiver on a disk that is fairly full.
        self.m("setting", "set", "storage.reserve", "1%,1GiB")
        doc = os.path.join(self.work, "basic.json")
        with open(doc, "w") as f:
            json.dump({"bases": ["annex-e/basic:2026d"]}, f)
        ports = free_ports(len(self.tenants))
        for (tenant, mode), port in zip(self.tenants, ports):
            self.ports[tenant] = port
            self.m("tenant", "create", tenant)
            self.m("setting", "set", "receiver.ports", str(port), "--tenant", tenant)
            self.m("storage", "add", tenant, "main", "--type", "dir", "--root", "fast", "--path", "main")
            self.m("profile", "create", tenant, "basic", "--document", doc, "--note", "the basic profile alone")
            self.m("receiver", "add", tenant, "rx", "--storage", "main", "--port", str(port), "--allow-aet", "CHK",
                   "--aet", "ARCHIVE", "--quiet-period", QUIET, "--profile", "basic@1", "--deface", mode, "--enabled")
        for tenant, _ in self.tenants:
            for _ in range(100):
                r = self.mj("receiver", "show", tenant, "rx")
                if r.get("receiver", r).get("health", {}).get("state") == "RECEIVER_STATE_UP":
                    break
                time.sleep(0.2)
            else:
                raise Failure("the receiver of %s did not come up" % tenant)

    def stop(self):
        if self.proc is not None and self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(60)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait(60)
        if os.path.exists(self.work):
            shutil.rmtree(self.work, ignore_errors=True)

    def rss_mib(self):
        """The server's resident memory now, in MiB."""
        p = subprocess.run(["ps", "-o", "rss=", "-p", str(self.proc.pid)], capture_output=True, text=True)
        try:
            return int(p.stdout.strip()) / 1024.0
        except ValueError:
            return 0.0

    def series(self, tenant):
        return self.mj("catalog", "series", tenant, "--all").get("series", [])

    def held(self, tenant):
        d = self.mj("quarantine", "list", tenant, "--all")
        for v in d.values():
            if isinstance(v, list):
                return v
        return []

    def send(self, tenant, files):
        exe = os.path.join(self.args.dcmtk, "storescu") if self.args.dcmtk else "storescu"
        # -xs also proposes JPEG Lossless, the syntax of some CQ500 series, so
        # a file is sent as it is stored.
        p = subprocess.run([exe, "-xs", "-aet", "CHK", "-aec", "ARCHIVE", "127.0.0.1", str(self.ports[tenant]), *files],
                           capture_output=True, text=True, timeout=1800)
        if p.returncode != 0:
            raise Failure("storescu to %s: exit %d: %s" % (tenant, p.returncode, p.stderr.strip()[-300:]))


class Peak(threading.Thread):
    """Samples the server's resident memory while a series is received."""

    def __init__(self, server):
        super().__init__(daemon=True)
        self.server, self.peak, self.stopped = server, 0.0, threading.Event()

    def run(self):
        while not self.stopped.is_set():
            self.peak = max(self.peak, self.server.rss_mib())
            time.sleep(0.05)

    def finish(self):
        self.stopped.set()
        self.join()
        return self.peak


def receive(server, tenant, files, timeout=900):
    """Sends a series to a tenant and waits until the server archived or
    held it; returns what became of it: the new series' record or the held
    files, the seconds from the end of the send to the outcome (the quiet
    period included), and the peak resident memory in MiB."""
    before_s = {s["id"] for s in server.series(tenant)}
    before_h = len(server.held(tenant))
    peak = Peak(server)
    peak.start()
    try:
        server.send(tenant, files)
        t0 = time.time()
        while time.time() - t0 < timeout:
            new = [s for s in server.series(tenant) if s["id"] not in before_s]
            held = server.held(tenant)
            if new and int(new[0]["instanceCount"]) >= len(files):
                return {"series": new[0], "held": [], "seconds": time.time() - t0, "peak": peak.finish()}
            if len(held) - before_h >= len(files):
                return {"series": None, "held": held[:len(held) - before_h], "seconds": time.time() - t0, "peak": peak.finish()}
            time.sleep(0.5)
    finally:
        peak.finish()
    raise Failure("%s: the server neither archived nor held the series in %ds" % (tenant, timeout))


def archived_files(server, record):
    """The files an archived series holds, read from the storage directory."""
    d = os.path.join(server.roots, record["tenant"], "main", "data", record["patientLabel"], record["studyLabel"], record["label"])
    return sorted(glob.glob(os.path.join(d, "*.dcm")))


# ---- one series ----

def judge(case, server, args, out_dir):
    """Runs one series through the three tenants and the outside tools;
    returns its result as a dict, with the failures it found in "failures"."""
    paths = materialize(case)
    vol = kit.Volume(paths)
    res = {"name": case["name"], "source": case["source"], "modality": case["modality"], "slices": len(paths),
           "failures": [], "notes": []}
    fail = res["failures"].append
    outcome = {}
    for tenant, _ in TENANTS:
        o = receive(server, tenant, paths)
        outcome[tenant] = o
    res["memory_mib"] = {t: round(o["peak"]) for t, o in outcome.items()}
    res["seconds"] = {t: round(o["seconds"], 1) for t, o in outcome.items()}
    # Time of the defacing step: the archive step with it less the archive
    # step without it, the quiet period being in both.
    res["deface_seconds"] = round(outcome["dfon"]["seconds"] - outcome["dfoff"]["seconds"], 1)

    on, req = outcome["dfon"], outcome["dfreq"]
    rec = on["series"]
    if rec is not None:
        rec["tenant"] = "dfon"
    reason = ""
    defaced = False
    if rec is not None and rec.get("defacing"):
        defaced = bool(rec["defacing"].get("defaced"))
        reason = rec["defacing"].get("reason", "")
        res["voxels_changed_reported"] = int(rec["defacing"].get("voxelsChanged", 0))
        res["head_overlap"] = round(rec["defacing"].get("headOverlap", 0), 3)
    elif rec is not None:
        reason = "no_record"
    res["defaced"] = defaced
    res["gate_reason"] = "" if defaced else reason

    # The gate.
    if defaced:
        if req["series"] is None:
            fail("defaced under on but held under required")
        elif not (req["series"].get("defacing") or {}).get("defaced"):
            fail("defaced under on but not under required")
    else:
        if req["series"] is not None and (req["series"].get("defacing") or {}).get("defaced") is not True:
            fail("refused (%s) under on, but archived under required" % reason)
        causes = sorted({(h.get("details") or {}).get("cause", "") for h in req["held"]})
        res["held_cause"] = ",".join(c for c in causes if c)
        if req["series"] is None:
            if not res["held_cause"]:
                fail("refused under required, but its held files name no cause")
            if any(h.get("reason") != "QUARANTINE_REASON_DEFACE_FAILED" for h in req["held"]):
                fail("refused under required, but held for a reason other than deface_failed")
            if res["held_cause"] != reason:
                fail("refused as %s under on but held as %s under required" % (reason, res["held_cause"]))
    if rec is None:
        fail("the series was held under on")
        return res

    on_files = archived_files(server, dict(rec, tenant="dfon"))
    arch, missing = kit.stack_by_positions(on_files, vol.positions)
    if arch is None:
        fail("%d slices of the archived series match no original position" % missing)
        return res
    changed = arch != vol.voxels
    res["voxels_changed"] = int(changed.sum())
    if not defaced and res["voxels_changed"]:
        fail("not defaced, yet %d voxels differ from what was sent" % res["voxels_changed"])
    if defaced and req["series"] is not None:
        rfiles = archived_files(server, dict(req["series"], tenant="dfreq"))
        rarch, rmissing = kit.stack_by_positions(rfiles, vol.positions)
        same = rarch is not None and bool(np.array_equal(rarch, arch))
        res["on_equals_required"] = same
        if not same:
            fail("the series archived under on and under required differ")
    if not defaced:
        return res

    # The outside tools, on the original volume.
    work = os.path.join(out_dir, case["name"])
    os.makedirs(work, exist_ok=True)
    orig_nii = os.path.join(work, "original.nii.gz")
    data = vol.to_nifti(orig_nii)
    # In (column, row, slice) order, as the NIfTI files are; the arrays above
    # are (slice, row, column).
    to_vox = (2, 1, 0)

    brain = _brain(vol, data, work, args, res)
    if brain is not None:
        inside = int((changed & np.transpose(brain, to_vox)).sum())
        res["brain_voxels"] = int(brain.sum())
        res["brain_changed"] = inside
        if inside:
            fail("%d voxels changed inside the brain mask" % inside)
    pyd = _pydeface(orig_nii, work, args, res)
    if pyd is not None:
        removed, view = (np.transpose(a, to_vox) for a in pyd)
        within = view & kit.tissue(vol.voxels, vol.modality)
        res["pydeface_voxels"] = int((removed & within).sum())
        res["dice"], res["pydeface_covered"], res["beyond_pydeface"] = (
            round(x, 3) for x in kit.compare_removed(changed, removed, within))
    _faces(vol, arch, orig_nii, work, args, res, ct=vol.modality == "CT")
    return res


def _brain(vol, data, work, args, res):
    """The brain mask, in (column, row, slice) order, or None."""
    try:
        if vol.modality == "CT":
            res["brain_mask"] = "soft tissue 5 mm from any other tissue and grown back (a stand-in; HD-BET takes MR only)"
            return np.transpose(kit.ct_brain_mask(vol.voxels, vol.spacing[::-1]), (2, 1, 0))
        res["brain_mask"] = "HD-BET on " + args.hdbet_device
        cached = os.path.join(work, "brain-mask.npy")
        if os.path.exists(cached):
            return np.load(cached)
        t = time.time()
        mask = kit.run_hdbet(os.path.join(work, "original.nii.gz"), os.path.join(work, "hdbet"), args.tools,
                              args.hdbet_device)
        res["hdbet_seconds"] = round(time.time() - t)
        np.save(cached, mask)
        return mask
    except (RuntimeError, OSError, subprocess.SubprocessError) as e:
        res["notes"].append("no brain mask: %s" % e)
        return None


def _pydeface(nifti, work, args, res):
    """pydeface's face mask on the original volume and the field of view of
    its template, in (column, row, slice) order, or None with the reason in
    the notes."""
    cached = os.path.join(work, "pydeface-mask.npy")
    if os.path.exists(cached):
        return np.load(cached)
    try:
        t = time.time()
        out = np.stack(kit.pydeface_mask(nifti, work, args.fsl, args.tools))
        res["pydeface_seconds"] = round(time.time() - t)
        np.save(cached, out)
        return out
    except (RuntimeError, OSError, subprocess.SubprocessError) as e:
        res["notes"].append("no pydeface result: %s" % e)
        return None


def _faces(vol, arch, orig_nii, work, args, res, ct):
    """Renders the skin before and after, from the front and from each side,
    and asks deepface about each."""
    from PIL import Image

    try:
        defaced_nii = os.path.join(work, "defaced.nii.gz")
        vol.to_nifti(defaced_nii, voxels=arch)
        views = {}
        th = CT_SKIN if ct else None
        for view in ("front", "right", "left"):
            before, th = kit.render_view(orig_nii, view, threshold=th)
            after, _ = kit.render_view(defaced_nii, view, threshold=th)
            Image.fromarray(before).save(os.path.join(work, "%s-before.png" % view))
            Image.fromarray(after).save(os.path.join(work, "%s-after.png" % view))
            views[view] = (before, after)
        before, after = views["front"]
        res["face_before"] = round(kit.detect_face(before)[0], 3)
        res["face_after"] = round(kit.detect_face(after)[0], 3)
        res["profile_before"] = round(max(kit.detect_face(views[v][0])[0] for v in ("right", "left")), 3)
        res["profile_after"] = round(max(kit.detect_face(views[v][1])[0] for v in ("right", "left")), 3)
        for key, view in (("face_after", "the front"), ("profile_after", "a side")):
            if res[key] > 0:
                res["failures"].append("a face found after defacing in the view from %s (%.3f)" % (view, res[key]))
        dist, thr, verified, forced = kit.face_distance(before, after)
        res["distance"], res["threshold"], res["same_person"], res["distance_forced"] = round(dist, 3), round(thr, 3), verified, forced
    except Exception as e:  # deepface and tensorflow raise their own kinds
        res["notes"].append("no face result: %s: %s" % (type(e).__name__, str(e)[:200]))


# ---- the table ----

COLUMNS = (("series", "name"), ("source", "source"), ("modality", "modality"), ("slices", "slices"),
           ("gate", "gate_reason"), ("head overlap", "head_overlap"), ("defaced", "defaced"), ("dice", "dice"), ("pydeface covered", "pydeface_covered"),
           ("beyond pydeface", "beyond_pydeface"), ("brain changed", "brain_changed"),
           ("face before", "face_before"), ("face after", "face_after"), ("profile before", "profile_before"),
           ("profile after", "profile_after"), ("distance", "distance"),
           ("deface s", "deface_seconds"), ("peak MiB", "peak"))


def table(results):
    rows = []
    for r in results:
        r = dict(r, peak=r.get("memory_mib", {}).get("dfon", ""))
        rows.append([("-" if r.get(k) in (None, "") else str(r.get(k))) for _, k in COLUMNS])
    heads = [h for h, _ in COLUMNS]
    width = [max(len(h), *(len(row[i]) for row in rows)) if rows else len(h) for i, h in enumerate(heads)]
    lines = ["  ".join(h.ljust(width[i]) for i, h in enumerate(heads))]
    lines += ["  ".join(c.ljust(width[i]) for i, c in enumerate(row)) for row in rows]
    return "\n".join(lines)


def hardware():
    mem = ""
    try:
        mem = "%d GiB" % (int(subprocess.run(["sysctl", "-n", "hw.memsize"], capture_output=True, text=True).stdout) // 2**30)
    except ValueError:
        pass
    cpu = subprocess.run(["sysctl", "-n", "machdep.cpu.brand_string"], capture_output=True, text=True).stdout.strip()
    return "%s, %s, %s, %s cores" % (platform.platform(), cpu or platform.machine(), mem, os.cpu_count())


def main(argv):
    args = parser().parse_args(argv)
    results_dir = os.path.join(args.cache, "results")
    os.makedirs(results_dir, exist_ok=True)
    cases = []
    if not args.table_only:
        for need in ("server", "nopacs", "tools", "fsl"):
            if not getattr(args, need):
                raise Failure("deface.py: --%s is needed" % need)
        cases = find_cases(args)
        if not cases:
            raise Failure("deface.py: no series found; give --ixi, --cq500 or --openneuro")
        server = Server(args)
        try:
            server.start()
            for case in cases:
                print("== %s" % case["name"], flush=True)
                try:
                    res = judge(case, server, args, os.path.join(args.cache, "work"))
                except Failure as f:
                    res = {"name": case["name"], "source": case["source"], "modality": case["modality"], "slices": 0,
                           "failures": [f.message], "notes": []}
                with open(os.path.join(results_dir, case["name"] + ".json"), "w") as f:
                    json.dump(res, f, indent=1, sort_keys=True)
                print(table([res]).splitlines()[-1], flush=True)
                for line in res["failures"]:
                    print("FAIL %s: %s" % (case["name"], line), flush=True)
        finally:
            server.stop()
    results = []
    for path in sorted(glob.glob(os.path.join(results_dir, "*.json"))):
        with open(path) as f:
            results.append(json.load(f))
    print()
    print(table(results))
    print()
    print("hardware: " + hardware())
    bad = [r for r in results if r["failures"]]
    for r in bad:
        for line in r["failures"]:
            print("FAIL %s: %s" % (r["name"], line))
    print("%d series, %d defaced, %d failed" % (len(results), sum(1 for r in results if r.get("defaced")), len(bad)))
    return 1 if bad else 0
