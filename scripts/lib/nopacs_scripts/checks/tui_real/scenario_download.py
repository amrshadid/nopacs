# SPDX-License-Identifier: Apache-2.0
"""Build a selection in the catalog (two patients, a study left out, one instance of another series), read its plan, download it, and check the files with pydicom."""

import os
import re
import warnings

from pydicom import dcmread

from nopacs_scripts.whole import make_study

DOWN = "\x1b[B"


def seed_more(scene):
    """Sends two more patients: TUI-C with two studies (an MR and a CT, one file each) and TUI-D with one study of two series (one MR file each).

    Returns the paths sent for each, so the scenario can read their UIDs with pydicom.
    """
    out = os.path.join(scene.work, "corpus-more")
    c_mr = make_study(scene.args.pydicom_corpus, out, "Tui^Gamma", "TUI-C", ["MR_small.dcm"])
    c_ct = make_study(scene.args.pydicom_corpus, out, "Tui^Gamma", "TUI-C", ["CT_small.dcm"])
    d = make_study(scene.args.pydicom_corpus, out, "Tui^Delta", "TUI-D", ["MR_small.dcm"], series_per=2)
    before = len(scene.held())
    for files in (c_mr + c_ct, d):
        sent, output = scene.storescu(scene.raw_port, files)
        scene.require(sent == len(files), "storescu sent %d of %d files" % (sent, len(files)))
    total = before + len(c_mr) + len(c_ct) + len(d)
    scene.require(scene.wait_held(total) == total, "the catalog holds the %d instances sent" % total)
    return c_mr, c_ct, d


def run(scene):
    """Two patients are marked, a study of one is left out, one instance of another series is added by arrows; the plan on the screen counts what pydicom then finds on disk."""
    c_mr, c_ct, d = seed_more(scene)
    s = scene.program()
    scene.expect(s, "Audit log", "the home screen is drawn")
    s.press("\r")
    scene.expect(s, "lab", "the tenant list is drawn")
    s.press("\r")
    scene.expect(s, "NoPACs › Tenants › lab", "the tenant is open")
    scene.choose(s, "catalog")
    scene.expect(s, "Patients of lab", "the catalog is open")

    # Two patients: TUI-C (two studies of one file each) and TUI-A (three files).
    scene.select_row(s, r"pat-\S+\s+2\s+2\s", "the patient with two studies")
    s.press(" ")
    scene.expect(s, "(1 marked)", "space marks the patient")
    scene.select_row(s, r"pat-\S+\s+1\s+3\s", "the patient with three instances")
    s.press(" ")
    scene.expect(s, "(2 marked)", "a second patient is marked")

    # Inside the marked patient, a mark on the CT study leaves it out.
    scene.select_row(s, r"pat-\S+\s+2\s+2\s", "the patient with two studies, again")
    s.press("\r")
    scene.expect(s, "Studies of pat-", "enter lists the marked patient's studies")
    scene.expect(s, "(x)", "its studies are drawn inside the marked patient")
    scene.select_row(s, r"\bCT\b", "the CT study")
    s.press(" ")
    scene.expect(s, "is left out of pat-", "space inside a marked patient leaves the study out of it")
    scene.expect(s, "[-]", "the study is drawn as left out")
    s.press("\x1b")
    scene.expect(s, "Patients of lab", "esc goes back to the patients")

    # One instance of another series, reached and marked by arrows.
    scene.select_row(s, r"pat-\S+\s+1\s+2\s", "the patient with one study of two series")
    s.press("\r")
    scene.expect(s, "Studies of pat-", "its studies")
    s.press("\r")
    scene.expect(s, "Series of pat-", "its series")
    scene.expect(s, "[2 rows]", "two series")
    s.press(DOWN)
    s.press("\r")
    scene.expect(s, "Instances of ser-", "the second series' instances")
    scene.expect(s, "[1 row]", "one instance")
    s.press(" ")
    scene.expect(s, "[x] 1", "the instance is marked")
    for level in ("Series of pat-", "Studies of pat-", "Patients of lab"):
        s.press("\x1b")  # one at a time: escapes sent together read as one key
        scene.expect(s, level, "esc goes back to " + level)

    # The selection screen shows the tree.
    scene.choose(s, "view the selection", tab=True)
    scene.expect(s, "Selection of lab", "choosing view the selection opens it")
    text = s.screen.text()
    scene.require(len(re.findall(r"\[x\] pat-", text)) == 3, "three references are selected", s)
    scene.require(len(re.findall(r"\[-\] pat-\S+/stu-", text)) == 1 and "left out of pat-" in text, "one study is shown left out, under its patient", s)
    scene.require("instance" in text, "the instance is a row of the tree", s)

    # The plan counts what the download will fetch, before anything is fetched.
    scene.choose(s, "download the selection", tab=True)
    scene.expect(s, "Directory", "choosing download opens the download form of the selection")
    out = os.path.join(scene.work, "downloaded")
    s.press("\x15" + out + "\r")  # ctrl+u clears the directory the form offers
    scene.expect(s, "Download plan for lab", "the plan is shown")
    scene.expect(s, "To fetch", "the plan says how many files are to be fetched")
    scene.require(not os.path.exists(out), "nothing is on disk while the plan is shown", s)
    s.read(0.5)  # the frame arrives in pieces: let its last line, the command, be drawn
    plan = s.screen.text()
    files = re.search(r"Files\s+(\d+) files", plan)
    size = re.search(r"Size\s+\S+ \S+ \(([\d,]+) bytes\)", plan)
    scene.require(files is not None and size is not None, "the plan states a file count and a byte count", s)
    n, b = int(files.group(1)), int(size.group(1).replace(",", ""))
    scene.require("Excluded" in plan, "the plan says what the exclusion left out", s)
    scene.require("$ nopacs dataset download lab pat-" in plan, "the command shown is the download command of the references (cut at the screen's edge)", s)
    scene.choose(s, "download")
    scene.expect(s, "%d files fetched" % n, "the run fetched the files the plan counted")
    scene.expect(s, "done", "the download is done")

    # pydicom reads every file written; the count and the size are the plan's, and the excluded study is not there.
    found = []
    for dirpath, _, names in os.walk(out):
        found += [os.path.join(dirpath, name) for name in names if name.endswith(".dcm")]
    scene.require(len(found) == n, "%d files on disk, the plan said %d" % (len(found), n), s)
    total = sum(os.path.getsize(p) for p in found)
    scene.require(total == b, "%d bytes on disk, the plan said %d" % (total, b), s)
    excluded_study = str(dcmread(c_ct[0], stop_before_pixels=True).StudyInstanceUID)
    expected = {str(dcmread(p, stop_before_pixels=True).SOPInstanceUID) for p in scene.sent["TUI-A"] + c_mr}
    d_sops = {str(dcmread(p, stop_before_pixels=True).SOPInstanceUID) for p in d}
    got = {}
    for p in found:
        ds = dcmread(p)
        with warnings.catch_warnings():
            warnings.simplefilter("ignore")  # one corpus file has padding after its pixels, which pydicom says it removes
            pixels = ds.pixel_array.size
        scene.require(pixels > 0, "pydicom reads %s with pixels" % os.path.basename(p))
        scene.require(str(ds.StudyInstanceUID) != excluded_study, "%s is not of the study left out" % os.path.basename(p))
        got[str(ds.SOPInstanceUID)] = p
    scene.require(expected <= set(got), "every file of the marked patients' kept studies was downloaded")
    scene.require(len(set(got) & d_sops) == 1 and len(got) == len(expected) + 1, "exactly one instance of the other patient was downloaded, and nothing else")
    scene.require(n == 5, "the selection is five files: three, one, and one")
    scene.quit(s)
