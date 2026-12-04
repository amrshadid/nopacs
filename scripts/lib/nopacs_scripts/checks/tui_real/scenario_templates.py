# SPDX-License-Identifier: Apache-2.0
"""A pixel template made from a held file by arrows, previewed, saved and released; pydicom and numpy read the archived image back and find the rectangle blank and every other sample as received."""

import json
import os
import re
import warnings

import numpy as np
from pydicom import dcmread

from nopacs_scripts.checks.deid_pixels import black
from nopacs_scripts.whole import make_study

ENTER, TAB, ESC, DOWN = "\r", "\t", "\x1b", "\x1b[B"
LIST_FILES = "/nopacs.v1.QuarantineService/ListQuarantinedFiles"
MAKER, MODEL, STATION = "Tui Imaging", "Scan T", "ST-TUI"
RECT = (0, 0, 64, 20)  # x, y, width, height of the blanked band


def keys(s, *each):
    """Presses each key on its own, with a pause for the screen to follow: the program takes keys sent together as one paste."""
    for k in each:
        s.press(k)
        s.read(0.15)


def held_without_template(scene):
    """The files lab holds for want of a pixel template, asked of the API by its own filter."""
    status, answer = scene.call(LIST_FILES.lstrip("/"), {"tenant": "lab", "state": "QUARANTINE_STATE_HELD", "cause": "no_pixel_template", "deviceManufacturer": MAKER})
    scene.require(status == 200, "ListQuarantinedFiles answers 200 (got %d)" % status)
    return answer.get("files", [])


def wait_held_for_template(scene, want, timeout=90):
    """Waits until lab holds want files for want of a template."""
    import time
    deadline = time.time() + timeout
    got = []
    while time.time() < deadline:
        got = held_without_template(scene)
        if len(got) >= want:
            return got
        time.sleep(0.5)
    return got


def make_image(scene):
    """One public CT image given a device and a statement that it carries burned-in text, so the profile marks it at risk."""
    out = os.path.join(scene.work, "corpus-templates")
    files = make_study(scene.args.pydicom_corpus, out, "Tui^Template", "TUI-T", ["CT_small.dcm"])
    ds = dcmread(files[0])
    ds.Manufacturer, ds.ManufacturerModelName, ds.StationName = MAKER, MODEL, STATION
    ds.BurnedInAnnotation = "YES"
    ds.save_as(files[0], write_like_original=False)
    return files[0]


def run(scene):
    """The held image is the sample: the device and size are read from it, the rectangle is typed, the preview fits, the template is saved, the release of that device's files is previewed and confirmed, and the archived image is blank inside the rectangle and as received outside it."""
    original = make_image(scene)
    src = dcmread(original)
    rows, cols = int(src.Rows), int(src.Columns)
    scene.require(RECT[0] + RECT[2] <= cols and RECT[1] + RECT[3] <= rows, "the rectangle lies inside the %dx%d image" % (cols, rows))

    doc = os.path.join(scene.work, "by-device.json")
    with open(doc, "w") as f:
        f.write('{"bases": ["annex-e/basic:2026d"], "pixelRules": [{"name": "by-device", "redactByTemplate": {}}]}')
    scene.m("profile", "create", "lab", "bydevice", "--document", doc, "--note", "fills by the template of the device")
    scene.m("receiver", "update", "lab", "deid", "--profile", "bydevice@1", "--force", "--force-reason", "a check of the template flow, on a test tenant")
    try:
        scene.wait_receivers(receivers=("deid",))
        before = len(scene.held())
        sent, output = scene.storescu(scene.deid_port, [original])
        scene.require(sent == 1, "storescu sent the image to the de-identifying receiver (%s)" % output[-200:])
        held = wait_held_for_template(scene, 1)
        scene.require(len(held) == 1, "the image is held for want of a pixel template (cause no_pixel_template), found %d" % len(held))
        scene.require(len(scene.held()) == before, "nothing of it was archived unfilled")

        s = scene.program(cols=150, rows=48)
        scene.expect(s, "Audit log", "the home screen is drawn")
        s.press(ENTER)
        scene.expect(s, "lab", "the tenant list is drawn")
        s.press(ENTER)
        scene.expect(s, "NoPACs › Tenants › lab", "the tenant is open")
        scene.choose(s, "pixel templates")
        scene.expect(s, "Pixel templates of lab", "choosing pixel templates opens the tenant's pixel templates")
        s.press("a")
        scene.expect(s, "Add pixel templates to lab", "a opens the guided add")

        # Start from the held file; the profile is picked by name.
        s.press("\x1b[C")
        scene.expect(s, "[a held file]", "the start is the held file")
        # The only held file and the only profile with a pixel rule are picked already.
        scene.expect(s, "bydevice", "the profile that fills by template is picked")
        keys(s, *([TAB] * 5 + [ENTER] * 3))
        scene.expect(s, "The device and the image size", "the device form follows")
        text = s.screen.text()
        low = text.lower()  # the record holds the device folded to lower case
        scene.require(MAKER.lower() in low and MODEL.lower() in low and STATION.lower() in low and str(rows) in text and str(cols) in text,
                      "the manufacturer, model, station and size are read from the held file, none typed", s)
        keys(s, *([ENTER] * 6))
        scene.expect(s, "Rectangles of", "the rectangle editor opens")
        s.press("a")
        scene.expect(s, "Add a rectangle", "a adds a rectangle")
        for v in RECT:
            s.press(str(v))
            s.press(ENTER)
        s.press(ENTER)
        scene.expect(s, "lie inside the %d by %d image" % (cols, rows), "the live check says the rectangle fits")
        scene.choose(s, "outline", tab=True)
        scene.expect(s, "Outline of", "the outline is drawn")
        keys(s, ESC)
        scene.expect(s, "Rectangles of", "esc returns to the rectangles")
        scene.require(len(scene.mj("deid", "template", "list", "lab").get("templates", [])) == 0, "no template is saved before the preview")

        # Preview on the held file, then save.
        scene.choose(s, "next: preview on samples", tab=True)
        scene.expect(s, "Preview ", "n opens the preview")
        keys(s, *([TAB] * 4 + [ENTER] * 3))
        scene.expect(s, "Every sample fit; nothing is saved yet.", "the preview matched the held file and saved nothing")
        scene.require(len(scene.mj("deid", "template", "list", "lab").get("templates", [])) == 0, "the preview stored no template")
        s.press(ENTER)
        scene.expect(s, "saved", "Save the template stores it")
        listed = scene.mj("deid", "template", "list", "lab").get("templates", [])
        scene.require(len(listed) == 1 and listed[0]["manufacturer"].lower() == MAKER.lower() and listed[0]["station"].lower() == STATION.lower(), "the CLI lists the template saved, with the station of the file")

        # Release only that device's files, previewed first.
        scene.expect(s, "Held files of this device", "the held files of the device follow the save")
        scene.choose(s, "preview releasing them")
        scene.expect(s, "Decide the held files of this device", "p opens the release preview")
        keys(s, ENTER, ENTER)
        scene.expect(s, "release 1 held file", "the server counted the one file")
        s.press("lab")
        s.press(ENTER)
        scene.expect(s, "released 1 of 1", "the release was confirmed")
        scene.quit(s)

        scene.require(scene.wait_held(before + 1) == before + 1, "the catalog holds the released image")
        got = os.path.join(scene.work, "downloaded-templates")
        scene.m("dataset", "download", "lab", "--receiver", "deid", "--out", got, "--quiet")
        # The receiver deid also archived the files an earlier scenario sent to it (it records their SOP
        # Instance UIDs as profile_seen); this scenario's is the one file not among them.
        earlier = getattr(scene, "profile_seen", set())
        found = []
        for d, _, ns in os.walk(got):
            for n in ns:
                if n.endswith(".dcm") and str(dcmread(os.path.join(d, n), stop_before_pixels=True).SOPInstanceUID) not in earlier:
                    found.append(os.path.join(d, n))
        scene.require(len(found) == 1, "one new file downloaded for the receiver deid beside the %d of earlier scenarios, found %d" % (len(earlier), len(found)))
        with warnings.catch_warnings():
            warnings.simplefilter("ignore")
            arch = dcmread(found[0])
            was = src.pixel_array.astype(np.int64)
            now = arch.pixel_array.astype(np.int64)
        scene.require(now.shape == was.shape, "pydicom reads the archived image with the original's shape %s" % (was.shape,))
        x, y, w, h = RECT
        mask = np.zeros(now.shape[:2], dtype=bool)
        mask[y:y + h, x:x + w] = True
        fill = black(arch)[0]
        scene.require(bool(np.all(now[mask] == fill)), "every sample inside the rectangle is black (%d)" % fill)
        scene.require(bool(np.array_equal(now[~mask], was[~mask])), "every sample outside the rectangle equals the original")
        scene.require(not np.array_equal(was[mask], now[mask]), "the original had something in the rectangle to blank")
        scene.require(str(arch.get("BurnedInAnnotation", "")) == "NO", "the archived image says Burned In Annotation NO")
    finally:
        scene.m("receiver", "update", "lab", "deid", "--profile", "basic@1", "--force", "--force-reason", "back to the profile the check started with")
