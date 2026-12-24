# SPDX-License-Identifier: Apache-2.0
"""The six checks every kind of imaging gets, and what a kind is.

A kind is a name, the corpus files that stand for it (and the files its
objects refer to, sent beside it), the way each de-identifying receiver is
expected to take it (archived, or held with a reason and a cause), and its
own checks. For each kind and each receiver the run holds the copy sent and
what became of it; the checks below read only that, with pydicom, dcmtk's
dcmdump, hashlib and curl. Each prints one line.

  1 received      as received over DICOM and by STOW-RS: the bytes archived
                  are the bytes sent
  2 de-identified at a de-identifying receiver: archived with no planted or
                  original value left (nested items included), or held with
                  the reason the kind is expected to be held for
  3 cataloged     the DICOMweb search answers agree with pydicom's reading
  4 read          the whole file, the metadata and the frames agree with the
                  file and with pydicom, or the frames are refused, or a
                  video's one stream is served, as the kind's documentation
                  says
  5 sent          what two DICOM peers received is the stored bytes, or the
                  failure the job names
  6 deleted       deleted and purged: no object, no row, a re-send held
"""

import io
import json
import os
import subprocess

from pydicom import dcmread, dcmwrite

from nopacs_scripts import corpus, deid as deidkit, kindsweb as web
from nopacs_scripts.report import Failure
from nopacs_scripts.send import split_part10

ARCHIVED = ("archived",)


def held(reason, cause=None, key="cause"):
    """The expectation that a file is held in quarantine for the reason, and
    when a cause is given, with that value under the record's detail key
    ("cause", or "kind" for a residual value)."""
    return ("held", reason, cause, key)


def resolve(spec):
    """The cached path of a file named "public:ID" (a fetched file) or
    "built:NAME" (a generated one)."""
    kind, _, name = spec.partition(":")
    if kind == "public":
        return corpus.path(name)
    if kind == "built":
        p = corpus.built_path(name)
        if not os.path.exists(p):
            raise Failure("the built corpus file %s is not in %s: run scripts/tools/fetch-corpus.py" % (name, os.path.dirname(p)))
        return p
    raise Failure("bad corpus file name %r" % spec)


class Kind:
    """One kind of imaging: files, expectations and own checks.

    via maps a de-identifying receiver to what it is expected to do with
    this kind (keep_names: the file's own patient name and ID are kept, as
    they are what is tested); "basic" is always there (archived unless said). frames is
    what a frames request is expected to answer: "stored" (the frames as
    stored), "none" (the instance has no pixel data: not found) or
    "refused" (frames are not byte ranges: a named refusal). own is called
    as own(host, kind) after the six checks."""

    def __init__(self, name, files, support=(), via=None, own=None, frames="stored", note="", needs=(), keep_names=False):
        self.name, self.files, self.support = name, list(files), list(support)
        self.via = dict({"basic": ARCHIVED}, **(via or {}))
        self.own, self.frames, self.note, self.needs, self.keep_names = own, frames, note, tuple(needs), keep_names
        self.var, self.out = {}, {}

    @property
    def specs(self):
        return self.files + self.support

    def subjects(self, tag):
        """(entry, outcome) of every file of the kind itself (not the files
        sent beside it) at the receiver or way in named by tag."""
        n = len(self.files)
        return list(zip(self.var[tag][:n], self.out[tag][:n]))

    def receivers(self):
        """The ways in this kind is sent to: raw, STOW-RS, and each de-
        identifying receiver of via."""
        return ["raw", "stow"] + list(self.via)


# ---- helpers ----

def label(k, n, what):
    """The name of a check's line."""
    return "%s %d %s" % (k.name, n, what)


def stored(o):
    """The data set the archive holds for an outcome, read by pydicom."""
    if "ds" not in o:
        o["ds"] = dcmread(o["path"])
    return o["ds"]


def stored_bytes(o):
    with open(o["path"], "rb") as f:
        return f.read()


def comparable(ds):
    """A data set as pydicom reads it, for comparing two encodings of it:
    without group lengths and Data Set Trailing Padding (PS3.5 7.2, PS3.10
    7.2), which a sender may drop or add, as dcmtk's storescu drops it."""
    return {k: v for k, v in ds.to_json_dict(bulk_data_threshold=1 << 40).items() if not k.endswith("0000") and k not in ("FFFCFFFC", "7FE00010")}


def same_dataset(sent_path, archived_path):
    """What differs between the file sent and the file archived, as pydicom
    reads both: the elements, and the pixel data byte for byte. Empty when
    they are the same data set."""
    a, b = dcmread(sent_path, force=True), dcmread(archived_path)
    ca, cb = comparable(a), comparable(b)
    out = ["%s differs" % t for t in sorted(set(ca) | set(cb)) if ca.get(t) != cb.get(t)]
    if ("PixelData" in a) != ("PixelData" in b) or ("PixelData" in a and bytes(a.PixelData) != bytes(b.PixelData)):
        out.append("the pixel data differs")
    return out


def dataset_bytes(path, has_meta):
    """The data set bytes after the file meta group of a file, or the whole
    file when it has none."""
    with open(path, "rb") as f:
        b = f.read()
    return split_part10(b)[1] if has_meta else b


def dcmdump_clean(p, path):
    """The lines dcmdump warned or failed with reading the file; empty when
    it reads cleanly."""
    r = subprocess.run([os.path.join(p.args.dcmtk, "dcmdump") if p.args.dcmtk else "dcmdump", "+E", path], capture_output=True, text=True,
                       errors="replace", timeout=120)
    lines = [x for x in (r.stdout + r.stderr).splitlines() if x.startswith(("W:", "E:"))]
    return ([] if r.returncode == 0 else ["dcmdump exit %d" % r.returncode]) + lines


def where(p, o):
    """The study and series UIDs of an archived instance, from the catalog."""
    row = o["row"]
    r = p.q("SELECT study_uid, series_uid FROM series WHERE label = ?", row["series"])
    return r[0]["study_uid"], r[0]["series_uid"]


def route(study, series, sop, tenant="lab"):
    return "/tenants/%s/dicom-web%s" % (tenant, web.instance_url(study, series, sop))


# ---- 1 received ----

def received(p, k):
    """Each file sent as received over DICOM is archived with the bytes it
    was sent with, and dcmdump reads it; each file sent by STOW-RS is
    archived as the bytes dicomweb-client wrote."""
    for tag in ("raw", "stow"):
        bad = []
        for e, o in k.subjects(tag):
            if o["state"] != "archived":
                bad.append("%s: %s" % (os.path.basename(e["source"]), o.get("why", "not archived")))
                continue
            if tag == "raw":
                # dcmtk re-encodes what it sends (it drops trailing padding
                # and writes sequence lengths its own way), so what is
                # compared is the data set as pydicom reads it, pixel data
                # byte for byte.
                diff = same_dataset(e["path"], o["path"])
                if diff:
                    bad.append("%s: the archived data set is not the one sent: %s" % (os.path.basename(e["source"]), "; ".join(diff[:4])))
            else:
                b = io.BytesIO()
                dcmwrite(b, dcmread(e["path"]))
                want, got = split_part10(b.getvalue())[1], split_part10(stored_bytes(o))[1]
                if got != want:
                    bad.append("%s: the archived data set (%d bytes) is not the bytes sent (%d bytes)" % (os.path.basename(e["source"]), len(got), len(want)))
            known = set(dcmdump_clean(p, e["path"]))  # a warning the file sent already earned is the source's
            for w in dcmdump_clean(p, o["path"]):
                if w not in known:
                    bad.append("%s: %s" % (os.path.basename(e["source"]), w))
        n = len(k.subjects(tag))
        p.result(label(k, 1, "received " + ("over DICOM, as received" if tag == "raw" else "by STOW-RS (dicomweb-client)")), not bad,
                 "%d file(s) archived with the bytes sent, read by dcmdump without a warning" % n, bad)


# ---- 2 de-identified ----

def needles_of(path):
    n = deidkit.Needles()
    n.from_file(path, os.path.basename(path))
    return n


def unwanted(p, e, o):
    """What of the sent file's identifying values (and the planted ones) an
    archived file still holds: names, identifiers, dates and UIDs, in the
    bytes of the file, the whole tree of its items included."""
    data = stored_bytes(o)
    return needles_of(e["path"]).search(data)


def deidentified(p, k):
    """At each de-identifying receiver, a file is archived with none of its
    original values, or held for the reason the kind is expected to be held
    for."""
    for rcv, expect in k.via.items():
        if expect[0] == "custom":
            continue  # the kind's own check judges this receiver
        bad, summary = [], []
        for e, o in k.subjects(rcv):
            name = os.path.basename(e["source"])
            if expect[0] == "archived":
                if o["state"] != "archived":
                    bad.append("%s: expected archived, %s" % (name, o.get("why", "missing")))
                    continue
                left = unwanted(p, e, o)
                bad += ["%s: still holds %s" % (name, x) for x in left[:6]]
                bad += ["%s: %s" % (name, w) for w in dcmdump_clean(p, o["path"])]
                summary.append("%s archived, %d values searched for, none found" % (name, len(needles_of(e["path"]))) if not left else name)
            else:
                _, reason, cause, key = expect
                h = o.get("hold")
                got = (h["reason"], json.loads(h["details"] or "{}").get(key) if h else None) if h else None
                if o["state"] == "archived":
                    bad.append("%s: expected held as %s%s, but archived" % (name, reason, " (%s)" % cause if cause else ""))
                elif not h or h["reason"] != reason or (cause and got[1] != cause):
                    bad.append("%s: expected held as %s%s, got %s" % (name, reason, " (%s)" % cause if cause else "", o.get("why", "missing")))
                else:
                    summary.append("%s held as %s %s" % (name, reason, h["details"]))
        # A failing line names, on the line itself, the first file's outcome:
        # the reason it was held and the field and kind of value its detail
        # names ({"kind": ..., "path": ...}), not only the lines under it.
        p.result(label(k, 2, "de-identified at %s" % rcv), not bad, "; ".join(bad[:1] or summary)[:400], bad)


# ---- 3 cataloged ----

def cataloged(p, k):
    """The DICOMweb search answers for each raw instance agree with
    pydicom: SOP class, modality, study date, frames, rows and columns; the
    study's and the series' answers list the instance's study and series."""
    bad = []
    for e, o in k.subjects("raw"):
        if o["state"] != "archived":
            continue
        name = os.path.basename(e["source"])
        ds = stored(o)
        code, _, body = p.web("/tenants/lab/dicom-web/instances?SOPInstanceUID=%s" % e["sop"], "application/dicom+json")
        try:
            items = json.loads(body or b"[]") if code == 200 else []
        except ValueError:
            items = []
        if code != 200 or len(items) != 1:
            bad.append("%s: QIDO-RS instances answered HTTP %d with %d item(s)" % (name, code, len(items)))
            continue
        item = items[0]
        for tag, key in (("00080016", "SOPClassUID"), ("00080060", "Modality"), ("00080020", "StudyDate"), ("00280010", "Rows"),
                         ("00280011", "Columns"), ("00280008", "NumberOfFrames"), ("00200013", "InstanceNumber")):
            want = ds.get(key)
            got = web.qido_value(item, tag)
            if want in (None, "") and got is None:
                continue
            if key == "NumberOfFrames" and want is None:
                continue
            if str(got) != str(want):
                bad.append("%s: %s is %r in QIDO-RS, pydicom reads %r" % (name, key, got, want))
        study, series = where(p, o)
        for level, path, tag, want in (("studies", "/studies?StudyInstanceUID=%s" % study, "0020000D", study),
                                       ("series", "/studies/%s/series" % study, "0020000E", series)):
            code, _, body = p.web("/tenants/lab/dicom-web" + path, "application/dicom+json")
            try:
                got = [web.qido_value(i, tag) for i in json.loads(body or b"[]")] if code == 200 else []
            except ValueError:
                got = []
            if want not in got:
                bad.append("%s: QIDO-RS %s (HTTP %d) does not list %s" % (name, level, code, want[-12:]))
    p.result(label(k, 3, "cataloged"), not bad, "QIDO-RS instance, study and series answers equal pydicom's for %d file(s)" % len(k.subjects("raw")), bad)


# ---- 4 read ----

def read(p, k):
    """Each raw instance read back: the whole file (WADO-RS instance, any
    transfer syntax) equals the stored file; the metadata equals pydicom's;
    the frames equal the frames pydicom divides the file into, or are
    refused in the words of the kind's documentation."""
    whole, meta, fr = [], [], []
    for e, o in k.subjects("raw"):
        if o["state"] != "archived":
            continue
        name = os.path.basename(e["source"])
        ds = stored(o)
        study, series = where(p, o)
        base = route(study, series, e["sop"])
        code, hd, body = p.web(base, 'multipart/related; type="application/dicom"; transfer-syntax=*')
        parts = web.multipart(body, hd.get("content-type", ""))
        if code != 200 or len(parts) != 1:
            whole.append("%s: WADO-RS instance (any syntax) answered HTTP %d with %d part(s): %s" % (name, code, len(parts), body[:100]))
        elif parts[0][1] != stored_bytes(o):
            whole.append("%s: the %d bytes served are not the %d bytes stored" % (name, len(parts[0][1]), len(stored_bytes(o))))
        code, hd, body = p.web(base + "/metadata", "application/dicom+json")
        try:
            doc = json.loads(body)[0] if code == 200 else None
        except (ValueError, IndexError):
            doc = None
        if doc is None:
            meta.append("%s: metadata answered HTTP %d" % (name, code))
        else:
            meta += ["%s: %s" % (name, d) for d in web.metadata_differences(doc, ds)[:6]]
        fr += frame_problems(p, k, name, ds, base)
    n = len(k.subjects("raw"))
    p.result(label(k, 4, "read: the whole file"), not whole, "the file served by WADO-RS equals the stored one for %d file(s)" % n, whole)
    p.result(label(k, 4, "read: metadata"), not meta, "the metadata served equals pydicom's reading of the stored file (bulk data aside)", meta)
    p.result(label(k, 4, "read: frames (%s)" % k.frames), not fr, "frames %s" % {
        "stored": "as stored equal pydicom's, every frame", "none": "answer not found: the instance has no pixel data",
        "refused": "are refused: they are not byte ranges of the file",
        "stream": "are one stream, served as frame 1; frame 2 and on are not found"}[k.frames], fr)


def frame_problems(p, k, name, ds, base):
    """What is wrong with a frames request for an instance, against what
    the kind says the answer is."""
    n = int(ds.get("NumberOfFrames", 1) or 1) if "PixelData" in ds else 1
    ask = ",".join(str(i) for i in range(1, n + 1))
    code, hd, body = p.web("%s/frames/%s" % (base, ask), "*/*")
    if k.frames == "none":
        return [] if code == 404 and b"no pixel data" in body else ["%s: frames answered HTTP %d %s, not found for no pixel data" % (name, code, body[:100])]
    if k.frames == "refused":
        return [] if code == 406 and b"not byte ranges" in body else ["%s: frames answered HTTP %d %s, not the documented refusal" % (name, code, body[:100])]
    if k.frames == "stream":
        # A video is one stream, served whole as its frame 1 in a video media
        # type (PS3.18 Table 8.7.3-5); any other frame is not found.
        out = []
        if code != 404 or b"ask for frame 1" not in body:
            out.append("%s: frames %s answered HTTP %d %s, not that a video holds frame 1 alone" % (name, ask, code, body[:100]))
        code, hd, body = p.web("%s/frames/1" % base, "*/*")
        kind = hd.get("content-type", "")
        if code != 200 or not body or not ("video/" in kind or "multipart/related" in kind):
            out.append("%s: frame 1 answered HTTP %d (%s, %d bytes), not the stream" % (name, code, kind, len(body)))
        return out
    want = web.stored_frames(ds)
    if want is None:
        return ["%s: pydicom cannot divide the file into frames; the kind's frames expectation is wrong" % name]
    if code != 200:
        return ["%s: frames answered HTTP %d %s" % (name, code, body[:100])]
    parts = web.multipart(body, hd.get("content-type", ""))
    if len(parts) != len(want):
        return ["%s: %d frame part(s) served, pydicom finds %d" % (name, len(parts), len(want))]
    return ["%s: frame %d served (%d bytes) is not pydicom's (%d bytes)" % (name, i + 1, len(a[1]), len(b))
            for i, (a, b) in enumerate(zip(parts, want)) if a[1] != b][:4]
