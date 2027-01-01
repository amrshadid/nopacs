# SPDX-License-Identifier: Apache-2.0
"""The share of good public head scans that defacing refuses.

The scans are IXI's adult T1 (or T2) heads, CC BY-SA 3.0. The archive is read
as a stream and never stored whole: a run is split into parts, and each part
keeps every n-th scan of the archive's own order. Each scan becomes a DICOM MR
series and is sent with dcmtk's storescu to a real server built from this tree,
to a receiver whose face removal is required. A scan counts as refused when the
archive ends without its face removed: held as deface_failed, or archived as it
came with the reason recorded (a head judged to be no head or no volume). A
refused scan is sent once more to a receiver with face removal on, whose series
record holds the measures of the fit; the two reasons must agree.

A scan with no result, a download that is short and a part that is missing are
failures, never a smaller count. What is written holds numbers and the public
IXI names only, no image.

Usage:
  face-rate.py part --server PATH --nopacs PATH --dcmtk DIR --work DIR
                    --part I --parts N --out FILE [--contrast T1|T2]
                    [--url URL --size BYTES] [--stagger SECONDS]
  face-rate.py report --parts N --out FILE [--summary FILE] DIR
  face-rate.py self-test

"part" exits 0 when every scan it keeps has a result. "report" exits 0 when
every part is whole and at most MOST of the scans were refused.
"""

import argparse
import contextlib
import glob
import http.client
import io
import json
import math
import os
import platform
import re
import shutil
import tarfile
import tempfile
import time
import types
import urllib.request

from nopacs_scripts.report import Failure

BASE = "https://biomedic.doc.ic.ac.uk/brain-development/downloads/IXI/"
# The archives' lengths as the server states them; the files have not changed
# since 2014. A transfer that ends elsewhere is not the archive.
ARCHIVES = {"T1": (BASE + "IXI-T1.tar", 4840816640), "T2": (BASE + "IXI-T2.tar", 3853445120)}
SITES = ("Guys", "HH", "IOP")
# 29 of IXI's 581 T1 heads, 5.0%, were refused when this was first run, with a
# 95% interval up to 7.1%. More than this is a change that refuses more heads.
MOST = 0.07
NAME = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]*\.nii\.gz$")
MEASURES = (("headOverlap", "head_overlap"), ("maskInView", "mask_in_view"), ("voxelsChanged", "voxels_changed"))


def parser():
    ap = argparse.ArgumentParser(description="the share of public head scans defacing refuses")
    sub = ap.add_subparsers(dest="command", required=True)
    p = sub.add_parser("part", help="run one part of the archive")
    p.add_argument("--server", required=True, help="the nopacs-server binary")
    p.add_argument("--nopacs", required=True, help="the nopacs binary")
    p.add_argument("--dcmtk", default="", help="the directory of dcmtk's programs")
    p.add_argument("--work", required=True, help="a directory for the scans and the server, removed afterwards (a short path)")
    p.add_argument("--part", type=int, required=True)
    p.add_argument("--parts", type=int, required=True)
    p.add_argument("--out", required=True, help="the part's results, a JSON file")
    p.add_argument("--contrast", default="T1", choices=tuple(ARCHIVES))
    p.add_argument("--url", help="another archive than IXI's, for trying the path")
    p.add_argument("--size", type=int, help="the length in bytes of --url")
    p.add_argument("--stagger", type=float, default=0, help="wait this many seconds times the part's number first")
    r = sub.add_parser("report", help="merge the parts and judge the share")
    r.add_argument("--parts", type=int, required=True)
    r.add_argument("--out", required=True, help="the merged numbers, a JSON file")
    r.add_argument("--summary", help="a file the table is appended to, such as a run's summary")
    r.add_argument("dir", help="the directory holding the parts' JSON files")
    sub.add_parser("self-test", help="check the counting and the reading on made input")
    return ap


# ---- reading the archive ----

class Resumed(io.RawIOBase):
    """A URL read from its start to its size as one stream: a transfer that
    breaks or ends early is asked for again from where it stopped (RFC 9110
    14.2), and gives up after tries failures with no byte between them."""

    def __init__(self, url, size, tries=10, opener=urllib.request.urlopen, sleep=time.sleep):
        super().__init__()
        self.url, self.size, self.tries, self.opener, self.sleep = url, size, tries, opener, sleep
        self.offset, self.failed, self.stream = 0, 0, None

    def readable(self):
        return True

    def _open(self):
        headers = {"Range": "bytes=%d-" % self.offset} if self.offset else {}
        stream = self.opener(urllib.request.Request(self.url, headers=headers), timeout=120)
        if self.offset:
            got = stream.headers.get("Content-Range") or ""
            if getattr(stream, "status", None) != 206 or not got.startswith("bytes %d-" % self.offset):
                stream.close()
                raise OSError("the server did not continue at byte %d (%r)" % (self.offset, got))
        else:
            length = stream.headers.get("Content-Length")
            if length is not None and int(length) != self.size:
                stream.close()
                raise Failure("%s is %s bytes, not %d" % (self.url, length, self.size))
        return stream

    def read(self, n=-1):
        if n is None or n < 0:
            n = 1 << 20
        n = min(n, self.size - self.offset)
        if n == 0:
            return b""
        while True:
            try:
                if self.stream is None:
                    self.stream = self._open()
                data = self.stream.read(n)
                if not data:
                    raise OSError("the transfer ended")
                self.offset += len(data)
                self.failed = 0
                return data
            except (OSError, http.client.HTTPException) as e:
                self.drop()
                self.failed += 1
                print("download: %s at byte %d of %d (try %d of %d)" % (e, self.offset, self.size, self.failed, self.tries), flush=True)
                if self.failed >= self.tries:
                    raise Failure("%s: gave up at byte %d of %d: %s" % (self.url, self.offset, self.size, e))
                self.sleep(min(10 * self.failed, 120))

    def drop(self):
        if self.stream is not None:
            with contextlib.suppress(OSError):
                self.stream.close()
            self.stream = None


def keep_part(source, part, parts, out_dir):
    """Reads the tar stream source to its last byte and writes into out_dir
    every parts-th scan, counted in the archive's order, so the parts of one
    run share the scans out with none left and none twice. Returns the names of
    every scan in the archive and the paths of those kept."""
    names, kept = [], []
    with tarfile.open(fileobj=source, mode="r|") as tar:
        for member in tar:
            base = os.path.basename(member.name)
            if not member.isfile() or base.startswith(".") or not base.endswith(".nii.gz"):
                continue
            if not NAME.match(base) or base[:-len(".nii.gz")] in names:
                raise Failure("the archive holds a scan under an odd or a second name: %r" % member.name)
            if len(names) % parts == part:
                path = os.path.join(out_dir, base)
                with tar.extractfile(member) as src, open(path, "wb") as dst:
                    shutil.copyfileobj(src, dst)
                if os.path.getsize(path) != member.size:
                    raise Failure("%s: %d bytes written of %d" % (base, os.path.getsize(path), member.size))
                kept.append(path)
            names.append(base[:-len(".nii.gz")])
    # What follows the end of the archive is counted too: the whole length
    # must have arrived.
    while source.read(1 << 20):
        pass
    return names, kept


# ---- one scan ----

def measures(record):
    """The measures of a series' defacing record, as numbers; one the answer
    leaves out is zero (the JSON form of the API omits zero values)."""
    return {key: (int if key == "voxels_changed" else float)(record.get(field, 0)) for field, key in MEASURES}


def outcome(received):
    """What face removal did to a scan, from what the receiver that requires
    it answered: (defaced, reason, measures). Raises Failure when the answer
    is not a verdict on face removal, which is then no result."""
    series, held = received["series"], received["held"]
    if series is not None:
        record = series.get("defacing")
        if not record:
            raise Failure("the series was archived with no record of face removal")
        if record.get("defaced"):
            return True, "", measures(record)
        if not record.get("reason"):
            raise Failure("the series was archived with its face and no reason")
        return False, record["reason"], measures(record)
    why = sorted({(h.get("reason", ""), (h.get("details") or {}).get("cause", "")) for h in held})
    if len(why) != 1 or why[0][0] != "QUARANTINE_REASON_DEFACE_FAILED" or not why[0][1]:
        raise Failure("the series was held, but not as one face removal refusal: %s" % why)
    return False, why[0][1], {}


def judge(path, server, work):
    """Runs one scan through the server; returns its result."""
    from nopacs_scripts import defacekit as kit
    from nopacs_scripts.checks.deface import receive

    name = os.path.basename(path)[:-len(".nii.gz")]
    out = os.path.join(work, "dicom")
    try:
        files = kit.mr_series_from_nifti(path, out, name.replace("-", "")[:14], description="head")
        got = receive(server, "dfreq", files)
        defaced, reason, measured = outcome(got)
        res = {"name": name, "result": "defaced" if defaced else "refused", "reason": reason, "slices": len(files),
               "seconds": round(got["seconds"], 1), **measured}
        if not defaced and got["series"] is None:
            # A held series has no record; the receiver with face removal on
            # archives it and records the measures.
            on = receive(server, "dfon", files)
            if on["series"] is None:
                raise Failure("refused, and held too where face removal is only on")
            _, again, measured = outcome(on)
            if again != reason:
                raise Failure("refused as %s where required and as %r where on" % (reason, again))
            res.update(measured)
        return res
    finally:
        shutil.rmtree(out, ignore_errors=True)


def run_part(args):
    from nopacs_scripts.checks.deface import Server

    if bool(args.url) != bool(args.size):
        raise Failure("face-rate.py: --url and --size go together")
    if not 0 <= args.part < args.parts:
        raise Failure("face-rate.py: --part is from 0 to --parts less one")
    url, size = (args.url, args.size) if args.url else ARCHIVES[args.contrast]
    os.makedirs(args.work, exist_ok=True)
    top = tempfile.mkdtemp(prefix="f", dir=args.work)
    doc = {"contrast": args.contrast, "part": args.part, "parts": args.parts, "complete": False,
           "processor": processor(), "archive_names": [], "results": []}

    def write():
        with open(args.out, "w") as f:
            json.dump(doc, f, indent=1, sort_keys=True)

    write()
    server = None
    try:
        time.sleep(args.stagger * args.part)
        scans = os.path.join(top, "scans")
        os.makedirs(scans)
        t = time.time()
        source = Resumed(url, size)
        doc["archive_names"], kept = keep_part(source, args.part, args.parts, scans)
        print("read %d bytes in %.0f s; %d scans, %d kept" % (source.offset, time.time() - t, len(doc["archive_names"]), len(kept)),
              flush=True)
        if not kept:
            raise Failure("the archive gave this part no scan")
        server = Server(types.SimpleNamespace(server=args.server, nopacs=args.nopacs, dcmtk=args.dcmtk,
                                              work=os.path.join(top, "s")), tenants=(("dfreq", "required"), ("dfon", "on")))
        server.start()
        for i, path in enumerate(kept):
            try:
                res = judge(path, server, top)
            except (Failure, Exception) as e:  # whatever stopped this scan, it has no result
                message = e.message if isinstance(e, Failure) else "%s: %s" % (type(e).__name__, e)
                res = {"name": os.path.basename(path)[:-len(".nii.gz")], "result": "error", "error": message[:500]}
            os.remove(path)
            doc["results"].append(res)
            write()
            print("%d/%d %s %s %s %s" % (i + 1, len(kept), res["name"], res["result"],
                                         res.get("reason") or res.get("error", ""), res.get("seconds", "")), flush=True)
            if res["result"] == "error":
                # A late arrival of this scan must not be taken for the next
                # one's, and a server that ended must be seen: begin again.
                print(log_tail(server), flush=True)
                server.stop()
                server.start()
            elif server.proc.poll() is not None:
                raise Failure("the server ended with status %s" % server.proc.returncode)
        doc["complete"] = True
        write()
    finally:
        if server is not None:
            server.stop()
        shutil.rmtree(top, ignore_errors=True)
    errors = sum(1 for r in doc["results"] if r["result"] == "error")
    if errors:
        print("%d scans have no result" % errors)
    return 1 if errors else 0


def log_tail(server):
    try:
        with open(os.path.join(server.work, "serve.log"), errors="replace") as f:
            return "".join(f.readlines()[-30:])
    except OSError as e:
        return "no server log: %s" % e


def processor():
    """The processor's name and core count, since seconds mean nothing
    without them."""
    name = platform.machine()
    with contextlib.suppress(OSError):
        with open("/proc/cpuinfo") as f:
            for line in f:
                if line.startswith("model name"):
                    name = line.split(":", 1)[1].strip()
                    break
    return "%s, %s cores" % (name, os.cpu_count())


# ---- the report ----

def merge(docs, parts):
    """The results of the parts' documents, in name order, and what keeps them
    from being one whole run (empty when nothing does)."""
    problems = []
    by_part = {d["part"]: d for d in docs}
    if len(docs) != parts or sorted(by_part) != list(range(parts)) or any(d["parts"] != parts for d in docs):
        problems.append("%d results of parts %s; want one of each of %d parts" % (len(docs), sorted(by_part), parts))
    if len({d["contrast"] for d in docs}) > 1:
        problems.append("the parts ran different archives")
    listed = next((d["archive_names"] for d in docs if d["archive_names"]), [])
    results = []
    for i, d in sorted(by_part.items()):
        if not d["complete"]:
            problems.append("part %d did not finish" % i)
        if d["archive_names"] != listed:
            problems.append("part %d saw another list of scans" % i)
        want = [n for k, n in enumerate(listed) if k % parts == i]
        got = [r["name"] for r in d["results"]]
        if got != want:
            problems.append("part %d has %d results for its %d scans" % (i, len(got), len(want)))
        results += d["results"]
    errors = [r["name"] for r in results if r["result"] == "error"]
    if errors:
        problems.append("%d scans with no result: %s" % (len(errors), ", ".join(errors[:20])))
    if not listed:
        problems.append("no scan at all")
    return sorted(results, key=lambda r: r["name"]), problems


def wilson(k, n, z=1.959964):
    """The 95% Wilson score interval of k out of n, which holds for a share
    near zero, where the plain normal interval does not."""
    if n == 0:
        return 0.0, 1.0
    p = k / n
    d = 1 + z * z / n
    mid = (p + z * z / (2 * n)) / d
    half = z * math.sqrt(p * (1 - p) / n + z * z / (4 * n * n)) / d
    return max(0.0, mid - half), min(1.0, mid + half)


def site(name):
    return next((s for s in SITES if "-%s-" % s in name), "other")


def numbers(results):
    """Counts per reason and per site, and the share refused with its
    interval."""
    refused = [r for r in results if r["result"] == "refused"]
    n, k = len(results), len(refused)
    sites = [s for s in SITES + ("other",) if any(site(r["name"]) == s for r in results)]
    return {
        "scans": n, "defaced": n - k, "refused": k, "share": k / n if n else 0.0, "interval95": list(wilson(k, n)),
        "most": MOST,
        "sites": {s: {"scans": sum(1 for r in results if site(r["name"]) == s),
                      "refused": sum(1 for r in refused if site(r["name"]) == s)} for s in sites},
        "reasons": {why: {s: sum(1 for r in refused if r["reason"] == why and site(r["name"]) == s) for s in sites}
                    for why in sorted({r["reason"] for r in refused})},
    }


def table(found, results, contrast, processors):
    """The run's summary in Markdown."""
    sites = list(found["sites"])
    low, high = found["interval95"]
    lines = ["### Face removal on IXI %s heads (CC BY-SA 3.0)" % contrast, "",
             "**%d of %d refused: %.2f%%** (95%% interval %.2f%% to %.2f%%; at most %.0f%% expected)"
             % (found["refused"], found["scans"], 100 * found["share"], 100 * low, 100 * high, 100 * MOST), "",
             "| Reason | %s | All |" % " | ".join(sites), "|---" * (len(sites) + 2) + "|"]
    for why, per in found["reasons"].items():
        lines.append("| `%s` | %s | %d |" % (why, " | ".join(str(per[s]) for s in sites), sum(per.values())))
    lines.append("| Refused | %s | %d |" % (" | ".join(str(found["sites"][s]["refused"]) for s in sites), found["refused"]))
    lines.append("| Scans | %s | %d |" % (" | ".join(str(found["sites"][s]["scans"]) for s in sites), found["scans"]))
    refused = [r for r in results if r["result"] == "refused"]
    if refused:
        lines += ["", "| Scan | Reason | Head overlap | Mask in view | Seconds |", "|---|---|---|---|---|"]
        lines += ["| %s | `%s` | %s | %s | %s |" % (r["name"], r["reason"], fmt(r.get("head_overlap")),
                                                    fmt(r.get("mask_in_view")), r.get("seconds", "-")) for r in refused]
    seconds = sorted(r["seconds"] for r in results if "seconds" in r)
    if seconds:
        lines += ["", "Seconds from the end of the send to the outcome, the 5 s quiet period included: median %s, most %s. "
                  "Processors: %s." % (seconds[len(seconds) // 2], seconds[-1], "; ".join(processors))]
    return "\n".join(lines) + "\n"


def fmt(x):
    return "-" if x is None else "%.3f" % x


def run_report(args):
    docs = []
    for path in sorted(glob.glob(os.path.join(args.dir, "**", "*.json"), recursive=True)):
        with open(path) as f:
            docs.append(json.load(f))
    results, problems = merge(docs, args.parts)
    contrast = docs[0]["contrast"] if docs else "?"
    if problems:
        # No share is given for a run that is not whole.
        text = "### Face removal: the run is not whole, so no share is given\n\n" + "".join("- %s\n" % p for p in problems)
        found = None
    else:
        found = numbers(results)
        text = table(found, results, contrast, sorted({d["processor"] for d in docs}))
    with open(args.out, "w") as f:
        json.dump({"contrast": contrast, "problems": problems, "numbers": found, "results": results}, f, indent=1, sort_keys=True)
    if args.summary:
        with open(args.summary, "a") as f:
            f.write(text)
    print(text)
    if found is None:
        return 1
    if found["share"] > MOST:
        print("FAIL: more than %.0f%% of the scans were refused" % (100 * MOST))
        return 1
    return 0


def main(argv):
    args = parser().parse_args(argv)
    if args.command == "part":
        return run_part(args)
    if args.command == "report":
        return run_report(args)
    from nopacs_scripts.checks.face_rate_test import self_test

    return self_test()
