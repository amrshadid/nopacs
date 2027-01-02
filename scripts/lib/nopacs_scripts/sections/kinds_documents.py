# SPDX-License-Identifier: Apache-2.0
"""The kinds that are documents or notes about images, not pictures:
structured reports, an encapsulated PDF, key object selections and
presentation states. What they refer to is sent beside them, so a reference
that de-identification must remap can be seen to resolve."""

import json
import os
import subprocess

from nopacs_scripts import kindsweb as web, srbuild
from nopacs_scripts.checks import sr_items
from nopacs_scripts.sections.kinds_common import ARCHIVED, Kind, held, label, route, stored, where
from nopacs_scripts.sections.kinds_images import CT2
from nopacs_scripts.sections import kinds_own as own


def content_removed(p, k):
    """At the basic profile the report's Content Sequence (0040,A730) is
    dummied (PS3.15 Table E.1-1, action D): no TEXT value the file came with
    is kept."""
    bad, n = [], 0
    pairs = own.archived_pairs(k, "basic")
    if not pairs:
        p.skip(label(k, 7, "basic dummies the report's content"), "no copy was archived at basic (the hold is the finding of check 2)")
        return
    for e, sent, arch in pairs:
        before = {str(x.value) for x in sent.iterall() if x.keyword == "TextValue"}
        kept = [str(x.value) for x in arch.iterall() if x.keyword == "TextValue" and str(x.value) in before]
        n += len(before)
        bad += ["a TEXT value was kept: %r" % v[:40] for v in kept[:4]]
    p.result(label(k, 7, "basic dummies the report's content: no TEXT value is kept"), not bad and n > 0,
             "%d TEXT value(s) in the file sent, none in the archived file" % n, bad or ([] if n else ["no archived report or no TEXT item"]))


def planted_text(p, k):
    """A planted word in a TEXT item: gone, or the file held, at the
    receiver with the structured content option and a text list; and no
    Content Sequence at basic."""
    content_removed(p, k)
    left = own.word_gone(p, k, "lists")
    held_ = [o["hold"] for _, o in k.subjects("lists") if o["state"] == "held"]
    p.result(label(k, 8, "planted word cut or held with Clean Structured Content and a text list"),
             not left and (all(h["reason"] == "residual_value" for h in held_) if held_ else True),
             "held as %s" % (held_[0]["reason"] + " " + held_[0]["details"] if held_ else "archived without the word"), left)


def _dsrdump(p, path):
    return subprocess.run([os.path.join(p.args.dcmtk, "dsrdump") if p.args.dcmtk else "dsrdump", path], capture_output=True, text=True,
                          errors="replace", timeout=120)


def report_parts(p, k):
    """With the structured content option the patient's name leaves a text
    beside the value an item declares, one in no content item and a table's
    cell, and the rest of the
    text stays; every identifier names the concept it named in the report
    sent, and the one that named a removed comment is gone. pydicom reads the
    reports, and dcmtk's dsrdump each it reads as it was sent."""
    content_removed(p, k)
    bad, kept, named = [], 0, 0
    pairs = own.archived_pairs(k, "lists")
    bad += ["%s: %s" % (os.path.basename(e["source"]), o.get("why", "missing")) for e, o in k.subjects("lists") if o["state"] != "archived"]
    for e, sent, arch in pairs:
        name = os.path.basename(e["source"])
        for _, kw, v in sr_items.besides(arch) + sr_items.loose(arch) + [c for c in sr_items.cells(arch) if c[1] == "SelectorUCValue"]:
            if srbuild.KEPT_WORDS in v:
                kept += 1
            else:
                bad.append("%s: %s is %r, want the words beside the name kept" % (name, kw, v))
        comment = "121106^DCM"
        want = [c for _, _, c in sr_items.references(sent) if c != comment]
        got = [c for _, _, c in sr_items.references(arch)]
        named += len(got)
        if got != want:
            bad.append("%s: the identifiers name %s, want %s" % (name, got, want))
    bad += own.word_gone(p, k, "lists", tuple(srbuild.REPORT_NAME.split("^")))
    read = 0
    for e, o in k.subjects("lists"):
        if o["state"] != "archived" or _dsrdump(p, e["path"]).returncode != 0:
            continue
        r = _dsrdump(p, o["path"])
        read += r.returncode == 0
        if r.returncode != 0:
            bad.append("%s: dsrdump exit %d: %s" % (os.path.basename(e["source"]), r.returncode, r.stderr.strip()[:200]))
    p.result(label(k, 8, "values beside the declared ones, cells and references with Clean Structured Content"), not bad and kept > 0 and named > 0 and read > 0,
             "%d texts kept without the name, %d identifiers name the item they named, %d reports read by dsrdump" % (kept, named, read), bad)


def pdf_bytes(p, k):
    """The PDF served as bulk data of (0042,0011) is the document pydicom
    reads from the file (a trailing pad byte aside); at basic and under a
    profile with text lists the archived document, read by pydicom, is the
    dummy (zero bytes only), not the PDF."""
    bad = []
    for rcv in ("basic", "lists"):
        for e, o in k.subjects(rcv):
            if o["state"] != "archived":
                bad.append("%s: not archived at %s: %s" % (e["source"].rsplit("/", 1)[-1], rcv, o.get("why", "missing")))
                continue
            doc = bytes(stored(o).get("EncapsulatedDocument", b""))
            if doc.strip(b"\x00") or b"%PDF" in doc:
                bad.append("the copy archived at %s keeps the document (%d bytes)" % (rcv, len(doc)))
    for e, o in k.subjects("raw"):
        if o["state"] != "archived":
            continue
        ds = stored(o)
        study, series = where(p, o)
        code, _, body = p.web(route(study, series, e["sop"]) + "/metadata", "application/dicom+json")
        uri = (json.loads(body)[0].get("00420011", {}) if code == 200 else {}).get("BulkDataURI")
        if not uri:
            bad.append("the metadata names no bulk data for (0042,0011): HTTP %d" % code)
            continue
        path = uri.split("/", 3)[3] if uri.startswith("http") else uri
        code, hd, body = p.web("/" + path.lstrip("/"), 'multipart/related; type="application/octet-stream"')
        parts = web.multipart(body, hd.get("content-type", ""))
        if code != 200 or len(parts) != 1:
            bad.append("the bulk data answered HTTP %d with %d part(s)" % (code, len(parts)))
            continue
        want = bytes(ds.EncapsulatedDocument)
        if parts[0][1].rstrip(b"\x00") != want.rstrip(b"\x00") or not parts[0][1].startswith(b"%PDF"):
            bad.append("the bulk data (%d bytes) is not the PDF pydicom reads (%d bytes)" % (len(parts[0][1]), len(want)))
    p.result(label(k, 7, "the PDF served as bulk data equals pydicom's, dummied at basic and lists"), not bad,
             "(0042,0011) served as the file's own %PDF bytes; zero bytes only in the copies archived at basic and lists", bad)


def big_evidence(p, k):
    """A key object note of 3,584 references: archived as received with
    every reference intact, and held at basic because its values are more
    than the check after de-identification searches for (a named hold)."""
    bad, n = [], 0
    for e, sent, arch in own.archived_pairs(k, "raw"):
        a = [str(x.value) for x in sent.iterall() if x.tag == 0x00081155]
        b = [str(x.value) for x in arch.iterall() if x.tag == 0x00081155]
        n = len(a)
        if a != b:
            bad.append("%d references sent, %d archived, or they differ" % (len(a), len(b)))
    p.result(label(k, 7, "a large evidence sequence is kept whole as received"), not bad and n > 3000, "%d references archived as sent" % n,
             bad or ([] if n > 3000 else ["the public file's references were not found"]))


def own_kos(p, k):
    own.references_resolve(p, k, "basic")


def own_gsps_text(p, k):
    own.references_resolve(p, k, "basic")
    left = own.word_gone(p, k, "lists")
    held_ = [o["hold"] for _, o in k.subjects("lists") if o["state"] == "held"]
    p.result(label(k, 8, "the name in a text annotation is cut with Clean Graphics (or the file held)"), not left,
             "held as %s" % (held_[0]["reason"] + " " + held_[0]["details"] if held_ else "archived without the name"), left)


KINDS = [
    Kind("sr", ["public:sr"], frames="none", via={"basic": held("residual_value", "name", key="kind")}, keep_names=True, note="comprehensive report with deep nesting; its patient name Test is a word its own codes repeat"),
    Kind("sr-rider", ["public:sr-rider"], frames="none", own=content_removed, note="19 TEXT items, free text"),
    Kind("sr-text", ["built:sr-planted.dcm"], frames="none", via={"lists": ("custom",)}, own=planted_text, note="a planted word in a TEXT item"),
    Kind("sr-parts", ["built:" + f for f in srbuild.FILES], frames="none", via={"lists": ("custom",)}, own=report_parts, keep_names=True,
         note="a name beside a declared value and in a table's cell, and items by reference"),
    # The basic profile dummies Encapsulated Document (PS3.15 Table E.1-1,
    # D), and the text-list profile is built on it, so no PDF reaches the
    # check there: the copy is archived with the dummy, and the hold of a
    # kept PDF (list_unsearchable) is guarded by the check's own tests.
    Kind("pdf", ["public:pdf"], frames="none", via={"lists": ARCHIVED}, own=pdf_bytes,
         note="the document dummied by the basic profile and under text lists"),
    Kind("kos-manifest", ["public:kos"], frames="none", own=big_evidence, via={"basic": held("deid_failed", "check_too_many_needles")}, note="3,584 references"),
    Kind("kos", ["built:kos-interest.dcm"], support=CT2, frames="none", own=own_kos, note="Of Interest, over a CT series"),
    Kind("gsps", ["public:gsps"], frames="none"),
    Kind("gsps-text", ["built:gsps-text.dcm"], support=CT2, frames="none", via={"lists": ("custom",)}, own=own_gsps_text,
         note="a text annotation holding a planted name"),
]
