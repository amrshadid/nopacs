# SPDX-License-Identifier: Apache-2.0
"""The groups of the proof of keeping the archive whole that drive two
rewrites through the real binary, judged by pydicom and curl: a move of a
study under another patient with its identity rewritten (and one without),
and a pixel template filling the burned-in text of one device's images, with
an image of an unknown device held and released once its template exists.
whole.py runs them."""

import hashlib
import json
import os
import time

import numpy as np
from pydicom import dcmread
from pydicom.uid import generate_uid

from nopacs_scripts.dicom import sop_uids
from nopacs_scripts.net import free_port
from nopacs_scripts.report import Failure
from nopacs_scripts.sections.whole import instance_route, row_of, scene, wait_quarantine
from nopacs_scripts.whole import make_study
from nopacs_scripts.wholemore import dcmtk, receiver


def archived_file(p, root, uid):
    """(row, data set) of the held instance with the UID, read by pydicom
    from its object on the storage; (None, None) when it is not held."""
    r = row_of(p, uid)
    return (r, dcmread(os.path.join(root, r["storage_key"]))) if r else (None, None)


def wait_identity(p, root, uids, patient_id, timeout=120):
    """Waits until every instance's archived file holds the Patient ID;
    returns the ones that do not, after the deadline."""
    deadline = time.time() + timeout
    while True:
        bad = [u for u in uids if (archived_file(p, root, u)[1] or {}).get("PatientID") != patient_id]
        if not bad or time.time() > deadline:
            return bad
        time.sleep(0.5)


def wait_move(p, deadline_s=120):
    """Waits for every move to be committed; returns the corrections of kind
    move as the API lists them."""
    deadline = time.time() + deadline_s
    while True:
        moves = [c for c in p.mj("correction", "list", "lab")["corrections"] if c["kind"].endswith("_MOVE")]
        if moves and all(c["state"] == "CORRECTION_STATE_COMMITTED" for c in moves):
            return moves
        if time.time() > deadline:
            raise Failure("a move did not commit in %d s: %s" % (deadline_s, [(c["id"][-8:], c["state"]) for c in moves]))
        time.sleep(0.5)


def group_moves(p):
    """A study moved under another patient: the bytes keep their pixels and
    UIDs; with --rewrite-identity each file takes the other patient's
    Patient ID, without it the file keeps its own."""
    p.setup()
    s = scene(p, deid=False)
    root = p.storage_root()
    first = row_of(p, s.uids["al2"][0])
    dest = row_of(p, s.uids["be1"][0])
    before = {u: dcmread(f) for u, f in zip(s.uids["al2"], s.files["al2"])}
    out = p.m("correction", "move", "lab", "%s/%s" % (first["patient"], first["study"]), "--to", dest["patient"], "--reason",
              "study filed under the wrong patient", "--rewrite-identity", "--preview")
    p.result("14 the preview of a move changes nothing", all(row_of(p, u)["patient"] == first["patient"] for u in s.uids["al2"]),
             "preview: %s" % " | ".join(out.strip().splitlines()[:3])[:200])
    p.m("correction", "move", "lab", "%s/%s" % (first["patient"], first["study"]), "--to", dest["patient"], "--reason",
        "study filed under the wrong patient", "--rewrite-identity")
    wait_move(p)
    bad = wait_identity(p, root, s.uids["al2"], "BE-2")
    rows = {u: archived_file(p, root, u) for u in s.uids["al2"]}
    filed = all(r and r["patient"] == dest["patient"] and r["study"] == first["study"] for r, _ in rows.values())
    p.result("14 a move with --rewrite-identity files the study under the other patient and every file holds that patient's ID (pydicom)",
             filed and not bad and len(p.held()) == 6, "%d of %d instances filed under %s, %d without the ID BE-2; %d held in all"
             % (sum(1 for r, _ in rows.values() if r and r["patient"] == dest["patient"]), len(rows), dest["patient"], len(bad), len(p.held())))
    same = all(ds.SOPInstanceUID == u and ds.StudyInstanceUID == before[u].StudyInstanceUID and ds.SeriesInstanceUID == before[u].SeriesInstanceUID
               and bytes(ds.PixelData) == bytes(before[u].PixelData) and "IssuerOfPatientID" not in ds for u, (_, ds) in rows.items() if ds)
    p.result("14 the moved files keep their UIDs and pixel data and hold no issuer (the other patient has none)", same and len(rows) == 2,
             "%d files compared with the files sent" % len(rows))
    code, _, body, _ = p.curl(instance_route(rows[s.uids["al2"][0]][0]))
    row = rows[s.uids["al2"][0]][0]
    p.result("14 the moved instance is served under the new patient, the bytes its row's SHA-256 names (curl, hashlib)",
             code == 200 and hashlib.sha256(body).hexdigest() == row["sha256"], "HTTP %d, %d bytes" % (code, len(body)))
    left = {r["uid"] for r in p.held() if r["patient"] == first["patient"]}
    p.result("14 the first patient keeps its other study", left == set(s.uids["al1"]), "%d instances of %s remain" % (len(left), first["patient"]))
    # Without the flag the file keeps the identity it had. Two patients the
    # first move did not touch: a correction on a patient is not purged
    # until its grace period ends, and a move on it is refused until then.
    corpus, sd = p.args.pydicom_corpus, os.path.join(p.work, "studies")
    moved = make_study(corpus, sd, "Gamma^Three", "GA-3", ["CT_small.dcm", "MR_small.dcm"])
    kept = make_study(corpus, sd, "Gamma^Three", "GA-3", ["CT_small.dcm", "MR_small.dcm"])
    other = make_study(corpus, sd, "Epsilon^Five", "EP-5", ["CT_small.dcm", "MR_small.dcm"])
    n, _ = p.storescu(p.raw_port, moved + kept + other)
    if n != 6 or p.wait_held(12) != 12:
        raise Failure("the extra studies: %d of 6 answered success, %d of 12 held" % (n, len(p.held())))
    p.wait_receptions_ended()
    uids = sop_uids(moved)
    r0, r1 = row_of(p, uids[0]), row_of(p, sop_uids(other)[0])
    p.m("correction", "move", "lab", "%s/%s" % (r0["patient"], r0["study"]), "--to", r1["patient"], "--reason", "study filed under the wrong patient")
    wait_move(p)
    after = {u: archived_file(p, root, u) for u in uids}
    p.result("14 a move without --rewrite-identity files the study under the other patient and leaves each file's own Patient ID",
             all(r and r["patient"] == r1["patient"] for r, _ in after.values()) and all(ds.PatientID == "GA-3" for _, ds in after.values()),
             "%d instances now under %s; Patient IDs in the files: %s" % (len(after), r1["patient"], sorted({ds.PatientID for _, ds in after.values()})))


# ---- group: templates ----

DEVICE = {"manufacturer": "ACME Imaging", "model": "Scan One"}
SIZE = (64, 64)  # rows, columns of the corpus image
# The template's rectangles: a band across the top, and a corner stamp
# measured from the right and bottom edges.
RECTS = ["0,0,64,10", "0,0,16,8,from-right,from-bottom"]


def burned(corpus, out_dir, model, pid):
    """A copy of the corpus MR image that says its pixels carry text, made
    by the device (ACME Imaging, model), with a nonzero value in every pixel
    the template will fill; returns (path, the pixels as sent)."""
    ds = dcmread(os.path.join(corpus, "MR_small.dcm"))
    a = ds.pixel_array.copy()
    a[a == 0] = 7
    a[:10, :] = 1111
    a[-8:, -16:] = 1111
    ds.PixelData = a.tobytes()
    ds.Manufacturer, ds.ManufacturerModelName = DEVICE["manufacturer"], model
    ds.BurnedInAnnotation = "YES"
    ds.StudyInstanceUID, ds.SeriesInstanceUID = generate_uid(), generate_uid()
    ds.SOPInstanceUID = ds.file_meta.MediaStorageSOPInstanceUID = generate_uid()
    ds.PatientName, ds.PatientID = "Delta^Four", pid
    path = os.path.join(out_dir, "burned-%s.dcm" % model.replace(" ", "-"))
    os.makedirs(out_dir, exist_ok=True)
    ds.save_as(path, write_like_original=False)
    return path, a


def filled(archived, sent):
    """(inside both rectangles all black, outside them equal to the pixels
    sent, which rectangles hold anything but black). Black in a MONOCHROME2
    image is the lowest value its pixel representation holds: 0 unsigned,
    the most negative value signed."""
    b = archived.pixel_array
    black = int(np.iinfo(b.dtype).min)
    mask = np.ones(SIZE, dtype=bool)
    mask[:10, :] = False
    mask[-8:, -16:] = False
    return bool((b[~mask] == black).all()), bool((b[mask] == sent[mask]).all()), {"top": int((b[:10, :] != black).sum()), "corner": int((b[-8:, -16:] != black).sum())}


def template_args(model):
    return ["--manufacturer", DEVICE["manufacturer"], "--model", model, "--rows", str(SIZE[0]), "--columns", str(SIZE[1]),
            *[x for r in RECTS for x in ("--rect", r)]]


def group_templates(p):
    """A pixel rule that fills by template: an image of the device with a
    template has its rectangles filled; one of a device with none is held
    as no_pixel_template, never archived, and is filled once the template
    is added and the file released."""
    p.setup()
    doc = os.path.join(p.work, "template-profile.json")
    with open(doc, "w") as f:
        f.write(json.dumps({"bases": ["annex-e/basic:2026d"], "pixelRules": [{"name": "by-device", "redactByTemplate": {}}]}))
    p.m("profile", "create", "lab", "by-template", "--document", doc, "--note", "fills by the device's template")
    port = free_port()
    receiver(p, "lab", "tpl", "main", port, "--profile", "by-template@1")
    p.wait_receivers(("tpl",))
    sd = os.path.join(p.work, "studies")
    known, sent_known = burned(p.args.pydicom_corpus, sd, "Scan One", "DE-4")
    unknown, sent_unknown = burned(p.args.pydicom_corpus, sd, "Scan Two", "DE-5")
    p.m("deid", "template", "create", "lab", *template_args("Scan One"))
    listed = p.mj("deid", "template", "list", "lab")
    p.result("15 a template made from flags is listed with its two rectangles", json.dumps(listed).count("Scan One") >= 1
             and len(json.dumps(listed).split('"width"')) - 1 >= 2, json.dumps(listed)[:200])
    n, _ = p.storescu(port, [known])
    if n != 1 or p.wait_held(1) != 1:
        raise Failure("the image of the known device: %d of 1 answered success, %d held" % (n, len(p.held())))
    root = p.storage_root()
    r = p.held()[0]
    ds = dcmread(os.path.join(root, r["storage_key"]))
    inside, outside, where = filled(ds, sent_known)
    dump = os.popen("%s +P BurnedInAnnotation %s" % (dcmtk(p, "dcmdump"), os.path.join(root, r["storage_key"]))).read()
    p.result("15 the image of a device with a template is archived with both rectangles filled and the rest unchanged (pydicom), Burned In Annotation NO (dcmdump)",
             inside and outside and "[NO]" in dump, "inside the rectangles all black: %s; outside equal to the image sent: %s; dcmdump: %s"
             % (inside, outside, dump.strip()), [str(where)])
    n, _ = p.storescu(port, [unknown])
    held = wait_quarantine(p, 1, "deid-failed")
    causes = [f.get("details", {}).get("cause") for f in held]
    p.result("15 the image of a device with no template is held as no_pixel_template and not archived", len(held) == 1
             and causes == ["no_pixel_template"] and len(p.held()) == 1, "%d held files, causes %s; %d instances archived" % (len(held), causes, len(p.held())))
    p.m("deid", "template", "create", "lab", *template_args("Scan Two"))
    p.m("quarantine", "release", "lab", "--all", "--cause", "no_pixel_template", "--yes")
    if p.wait_held(2) != 2:
        raise Failure("the released image was not archived: %d held" % len(p.held()))
    # The receiver de-identifies, so the UID is not the one sent: the row is the one that is not the first image's.
    row = [x for x in p.held() if x["uid"] != r["uid"]][0]
    ds = dcmread(os.path.join(root, row["storage_key"]))
    inside, outside, where = filled(ds, sent_unknown)
    p.result("15 after its template is added and the file released, the image is archived filled", inside and outside and ds.BurnedInAnnotation == "NO",
             "inside the rectangles all black: %s; outside equal: %s; Burned In Annotation %s" % (inside, outside, ds.BurnedInAnnotation))


GROUPS = {"moves": group_moves, "templates": group_templates}
