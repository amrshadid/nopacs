# SPDX-License-Identifier: Apache-2.0
"""What the kinds' own checks share: reading an archived file against the
copy sent, dates and UIDs by pairs of elements, references that must
resolve, planted words that must be gone, and a pixel band that must be
zero. Each reads with pydicom and the catalog; none imports nopacs' code.
"""

import datetime
import json
import os

from pydicom import dcmread

from nopacs_scripts import corpusbuild, kindsfiles as kf, kindsweb as web
from nopacs_scripts.deid import frames_of, registered
from nopacs_scripts.sections.kinds_common import label, stored



def archived_pairs(k, tag):
    """[(entry, data set sent, data set archived)] of every file of the
    kind (not the files sent beside it) that the receiver tag archived."""
    out = []
    for e, o in k.subjects(tag):
        if o["state"] == "archived":
            out.append((e, dcmread(e["path"]), stored(o)))
    return out


def _day(v):
    v = str(v).strip()[:8]
    try:
        return datetime.date(int(v[:4]), int(v[4:6]), int(v[6:8]))
    except (ValueError, IndexError):
        return None


def date_shifts(sent, archived):
    """The day differences between the dates of a file as sent and as
    archived, over every date and date time the archive kept: (top level
    deltas, nested deltas, dates both sides hold that are equal). A date
    one side lacks is not a pair."""
    top, nested, same = [], [], 0
    for path, a, b in kf.pairs(sent, archived):
        if a.VR not in ("DA", "DT"):
            continue
        for va, vb in zip(kf.values_of(a), kf.values_of(b)):
            da, db = _day(va), _day(vb)
            if da is None or db is None:
                continue
            delta = (db - da).days
            (nested if "[" in path else top).append(delta)
            same += delta == 0
    return top, nested, same


def shift_can_meet_a_date(path, details, most=365):
    """Whether a file held for the date at the path its record's details
    name can hold there, once shifted back by 1 to most days (365 when a
    profile gives no other), another date the file was sent with."""
    at = json.loads(details or "{}")
    if at.get("kind") != "date":
        return False
    dates = {where.upper(): {d for d in map(_day, kf.values_of(e)) if d}
             for where, e in kf.walk_paths(dcmread(path, stop_before_pixels=True, force=True)).items() if e.VR in ("DA", "DT")}
    every = set().union(*dates.values()) if dates else set()
    return any(1 <= (d - other).days <= most for d in dates.get(str(at.get("path", "")).upper(), ()) for other in every)


def uid_pairs(sent, archived):
    """{old UID: {new UIDs}} over every UID outside the public registry that
    the archived file holds in place of one of the sent file's, and the
    number of pairs inside items."""
    out, inside = {}, 0
    for path, a, b in kf.pairs(sent, archived):
        if a.VR != "UI":
            continue
        for va, vb in zip(kf.values_of(a), kf.values_of(b)):
            if registered(va.strip()):
                continue
            out.setdefault(va, set()).add(vb)
            inside += "[" in path
    return out, inside


def dates_and_uids(p, k, tag, nested_min=0):
    """The check of a receiver that shifts dates: every date of a file
    moves by one number of days (the same for the top level and for every
    item), not by none; every UID is another UID, one for one across all
    the kind's files."""
    bad, mapping, n_nested, deltas = [], {}, 0, set()
    for e, sent, arch in archived_pairs(k, tag):
        name = os.path.basename(e["source"])
        top, nested, same = date_shifts(sent, arch)
        deltas |= set(top) | set(nested)
        n_nested += len(nested)
        if same:
            bad.append("%s: %d date(s) came back unshifted" % (name, same))
        if not top:
            bad.append("%s: no date at the top level was kept to compare" % name)
        pairs, _ = uid_pairs(sent, arch)
        for old, news in pairs.items():
            mapping.setdefault(old, set()).update(news)
            if old in news:
                bad.append("%s: UID %s was kept" % (name, old[-12:]))
    if len(deltas) > 1:
        bad.append("dates moved by different numbers of days: %s" % sorted(deltas))
    bad += ["UID %s became %d different UIDs" % (o[-12:], len(n)) for o, n in mapping.items() if len(n) > 1][:4]
    if n_nested < nested_min:
        bad.append("only %d date(s) inside items were kept to compare, %d expected" % (n_nested, nested_min))
    p.result(label(k, 7, "dates and UIDs at %s: one shift, one new UID for each" % tag), not bad,
             "every date moved by %s day(s), %d inside items; %d UIDs made new, each old UID one new one" % (sorted(deltas), n_nested, len(mapping)), bad)


def references_resolve(p, k, tag, include_support=True):
    """Every Referenced SOP Instance UID of each file the receiver tag
    archived is the SOP Instance UID of an instance that receiver archived
    too, and the search for it answers one instance."""
    held = {}
    for e, o in zip(k.var[tag], k.out[tag]):
        if o["state"] == "archived" and (include_support or not e["support"]):
            held[o["row"]["uid"]] = o
    bad, n = [], 0
    for e, o in k.subjects(tag):
        if o["state"] != "archived":
            continue
        for el in stored(o).iterall():
            if el.tag == 0x00081155:
                n += 1
                if str(el.value) not in held:
                    bad.append("%s refers to %s, which is not archived beside it" % (os.path.basename(e["source"]), str(el.value)[-14:]))
    for uid in list(held)[:3]:
        code, _, body = p.web("/tenants/lab/dicom-web/instances?SOPInstanceUID=%s" % uid, "application/dicom+json")
        if code != 200 or len(json.loads(body or b"[]")) != 1:
            bad.append("a search for %s answered HTTP %d" % (uid[-14:], code))
    p.result(label(k, 7, "references at %s resolve to archived instances" % tag), not bad and n > 0,
             "%d reference(s), each the new UID of an instance archived by the same receiver" % n, bad[:8] or ([] if n else ["no reference found to check"]))


def word_gone(p, k, tag, words=(corpusbuild.PLANTED_WORD, "Quillfeather", "Planterra")):
    """A planted word is not in any file the receiver archived (held is as
    good: the file is not archived). Returns the files that still hold one."""
    bad = []
    for e, o in k.subjects(tag):
        if o["state"] == "archived":
            data = open(o["path"], "rb").read().lower()
            bad += ["%s still holds %r" % (os.path.basename(e["source"]), w) for w in words if w.lower().encode() in data]
    return bad


def band_is_zero(k, tag, band, tolerance_for_lossy=0):
    """For each file the receiver archived: every sample in the band is 0
    in every frame and every sample outside it equals the file sent,
    decoded by pydicom. Returns problems and the number of frames."""
    bad, n = [], 0
    x, y, w, h = band
    for e, sent, arch in archived_pairs(k, tag):
        name = os.path.basename(e["source"])
        try:
            a, b = frames_of(sent), frames_of(arch)
        except Exception as err:  # noqa: BLE001 - a layout pydicom cannot decode is the finding
            bad.append("%s: pydicom cannot decode the pixels: %r" % (name, err))
            continue
        if a.shape != b.shape:
            bad.append("%s: the archived image is %s, the sent one %s" % (name, b.shape, a.shape))
            continue
        n += a.shape[0]
        if (b[:, y:y + h, x:x + w] != 0).any():
            bad.append("%s: the band holds samples that are not zero" % name)
        outside = a.astype("int64")
        outside[:, y:y + h, x:x + w] = b[:, y:y + h, x:x + w]
        worst = abs(outside - b.astype("int64")).max()
        # A lossy JPEG source decodes a little differently in each decoder.
        lossy = str(sent.file_meta.get("TransferSyntaxUID", "")) in ("1.2.840.10008.1.2.4.50", "1.2.840.10008.1.2.4.51")
        if worst > (tolerance_for_lossy if lossy else 0):
            bad.append("%s: samples outside the band changed, by %d at most (%s to %s)" % (
                name, worst, sent.get("PhotometricInterpretation"), arch.get("PhotometricInterpretation")))
    return bad, n


def qido_frames(p, uid):
    """The Number Of Frames the instance search answers for an instance."""
    code, _, body = p.web("/tenants/lab/dicom-web/instances?SOPInstanceUID=%s" % uid, "application/dicom+json")
    items = json.loads(body or b"[]") if code == 200 else []
    return web.qido_value(items[0], "00280008") if items else None
