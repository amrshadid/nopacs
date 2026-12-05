# SPDX-License-Identifier: Apache-2.0
"""Add a rule that keeps StudyDescription to the profile basic in the rules editor, store it as version 2 after its comparison and a note, put it in force on the receiver deid, and try it on a file: pydicom reads what a file sent before kept (nothing) and what a file sent after keeps (the description), and the trial's "before" values are pydicom's."""

import json
import os
import re
import warnings

from pydicom import dcmread

from nopacs_scripts.whole import make_study

TAB, ENTER, RIGHT, ESC, END = "\t", "\r", "\x1b[C", "\x1b", "\x1b[F"
# The description shares no word with the patient's name: the check after
# de-identification holds a file in which a removed name is found again.
DESCRIPTION = "Head scan for research"


def sample(scene, pid):
    """One public corpus file of a new study of patient pid, its StudyDescription set; returns its path."""
    out = os.path.join(scene.work, "corpus-profile")
    path = make_study(scene.args.pydicom_corpus, out, "Tui^Profile", pid, ["MR_small.dcm"])[0]
    ds = dcmread(path)
    ds.StudyDescription = DESCRIPTION
    ds.save_as(path, write_like_original=False)
    return path


def send_and_fetch(scene, path, tag):
    """Sends path to the receiver deid with storescu, waits until it is archived, and downloads the receiver's files; returns the file new since the last fetch, read by pydicom."""
    held = len(scene.held())
    sent, output = scene.storescu(scene.deid_port, [path])
    scene.require(sent == 1, "storescu sent the %s file to deid (%s)" % (tag, output[-200:]))
    scene.require(scene.wait_held(held + 1) == held + 1, "the catalog holds the %s file" % tag)
    got = os.path.join(scene.work, "downloaded-profile-" + tag)
    scene.m("dataset", "download", "lab", "--receiver", "deid", "--out", got, "--quiet")
    seen = getattr(scene, "profile_seen", set())
    new = []
    for d, _, names in os.walk(got):
        for n in names:
            if n.endswith(".dcm"):
                with warnings.catch_warnings():
                    warnings.simplefilter("ignore")
                    ds = dcmread(os.path.join(d, n), stop_before_pixels=True)
                uid = str(ds.SOPInstanceUID)
                if uid not in seen:
                    new.append(ds)
                seen.add(uid)
    scene.profile_seen = seen
    scene.require(len(new) == 1, "one new file is downloaded for deid after the %s send (got %d)" % (tag, len(new)))
    return new[0]


def focus(s, scene, label):
    """Moves a form's focus (the field marked "> ") to the field with label, by tab."""
    for _ in range(24):
        s.read(0.2)
        here = next((r for r in s.screen.text().split("\n") if r.startswith("> ")), "")
        if here[2:].startswith(label):
            return
        s.press(TAB)
    scene.require(False, "the form has a field %r" % label, s)


def to_profiles(s, scene):
    """From the home screen to the profiles of lab."""
    scene.expect(s, "Audit log", "the home screen is drawn")
    s.press(ENTER)
    scene.expect(s, "lab", "the tenant list is drawn")
    s.press(ENTER)
    scene.expect(s, "NoPACs › Tenants › lab", "the tenant is open")
    scene.choose(s, "profiles")
    scene.expect(s, "Profiles of lab", "choosing profiles opens the tenant's profiles")


def run(scene):
    """basic@1 removes StudyDescription; the rules editor makes basic@2, which keeps it; put in force on deid, a file sent after keeps the value pydicom wrote."""
    before_path = sample(scene, "TUI-P1")
    first = send_and_fetch(scene, before_path, "first")
    scene.require("StudyDescription" not in first, "pydicom: the file received under basic@1 has no StudyDescription")

    s = scene.program(cols=200, rows=50)
    to_profiles(s, scene)
    scene.select_row(s, r"\bbasic\b", "the profile basic")

    # The rules editor: a rule that keeps StudyDescription, the element picked from the dictionary.
    s.press("e")
    scene.expect(s, "New version of basic from basic@1", "e opens the rules editor on the latest version")
    scene.expect(s, "the server takes it", "the server checks the working copy")
    s.press("a")
    scene.expect(s, "Add a rule to basic", "a opens the rule form")
    focus(s, scene, "Element")
    s.press(ENTER)
    scene.expect(s, "Pick an element", "enter on Element opens the dictionary")
    s.press("StudyDescription")
    scene.expect(s, "00081030", "the dictionary narrows to the element, with its tag")
    s.press(ENTER)
    scene.expect(s, "StudyDescription  (00081030", "the element is picked")
    focus(s, scene, "Reason")
    s.press("the study's description names no one here")
    s.press(ENTER)
    scene.expect(s, "keyword StudyDescription -> keep", "the rule is in the working copy")
    scene.expect(s, "the server takes it", "the server takes the rule")

    # Stored only after the comparison and a note.
    scene.choose(s, "store", tab=True)
    scene.expect(s, "Store basic as its next version", "choosing store shows the comparison")
    scene.expect(s, "StudyDescription", "the comparison names the rule added")
    versions = json.loads(scene.m("profile", "versions", "lab", "basic", "--json") or "{}").get("versions", [])
    scene.require(len(versions) == 1, "nopacs profile versions: still one version while the comparison is shown")
    scene.choose(s, "store it with a note")
    scene.expect(s, "Note for basic@2", "choosing store it with a note asks for the note")
    s.press("keep the study description" + ENTER)
    scene.expect(s, "Profile basic version 2", "the version is stored")
    got = json.loads(scene.m("profile", "get", "lab", "basic@2", "--json") or "{}")
    doc = got.get("version", got).get("document", {})
    rules = doc.get("rules", [])
    scene.require(len(rules) == 1 and rules[0].get("selector", {}).get("keyword") == "StudyDescription" and "keep" in rules[0].get("action", {}),
                  "nopacs profile get basic@2: one rule, keep StudyDescription")

    # Put in force on deid: the receiver's own change, tested before it is saved.
    scene.choose(s, "put it in force")
    scene.expect(s, "Put basic@2 in force", "choosing put it in force asks for the receiver")
    s.press(ENTER)  # the picker of the one receiver that de-identifies, deid, picked already
    scene.expect(s, "deid  runs basic@1", "the picker offers deid, which runs basic@1")
    s.press(ENTER)
    s.read(0.3)
    s.press(ENTER)
    scene.expect(s, "Change receiver deid", "the receiver's change opens")
    focus(s, scene, "De-identify")
    s.press(ENTER)
    scene.expect(s, "Pick a profile version", "enter on De-identify opens its versions")
    s.press("basic@2")
    s.press(ENTER)
    scene.expect(s, "basic@2  (", "basic@2 is picked")
    focus(s, scene, "Force reason")
    s.press("put in force from the program's check")
    focus(s, scene, "Callers")
    s.press(ENTER)
    scene.expect(s, "Every step passed; nothing is saved yet.", "the change is tested first")
    s.press(ENTER)
    scene.expect(s, "Receiver deid", "the change is saved")
    shown = json.loads(scene.m("receiver", "show", "lab", "deid", "--json") or "{}")
    ref = shown.get("receiver", shown).get("profile", {})
    scene.require(ref.get("name") == "basic" and int(ref.get("version", 0)) == 2, "nopacs receiver show: deid runs basic@2 (got %r)" % ref)

    # The trial on the file to send: the values before are pydicom's.
    after_path = sample(scene, "TUI-P2")
    for _ in range(8):
        s.read(0.3)
        if "Profiles of lab" in s.screen.text().split("\n")[1]:
            break
        s.press(ESC)
    scene.expect(s, "Profiles of lab", "esc goes back to the profiles")
    s.press("t")
    scene.expect(s, "Try a profile of lab", "t opens the trial")
    focus(s, scene, "File")
    s.press(after_path)
    focus(s, scene, "Show values")
    s.press(RIGHT)
    focus(s, scene, "Compare with")
    s.press(ENTER)
    scene.expect(s, "Trial of basic@2", "the trial ran")
    scene.expect(s, "passed: it would be archived", "the file would be archived under basic@2")
    s.read(0.5)
    text = s.screen.text()
    sent = dcmread(after_path, stop_before_pixels=True)
    for keyword in ("PatientID", "PatientName"):
        m = re.search(r"\b%s\s+[^\n]*?before ([^,\n]+)," % keyword, text)
        scene.require(m is not None and m.group(1) == str(sent.get(keyword)),
                      "the trial's value before of %s is pydicom's (%r, shown %r)" % (keyword, str(sent.get(keyword)), m.group(1) if m else None), s)
    s.press(END)
    scene.expect(s, "Against the version before", "the version before was tried on the same file")
    s.read(0.5)
    scene.require(re.search(r"StudyDescription\s+was remove[^\n]*now keep", s.screen.text()) is not None,
                  "the comparison with basic@1 says StudyDescription was removed and is now kept", s)
    scene.quit(s)

    # A file sent now keeps its description, as pydicom wrote it.
    scene.wait_receivers(receivers=("deid",))
    second = send_and_fetch(scene, after_path, "second")
    scene.require(str(second.get("StudyDescription", "")) == DESCRIPTION, "pydicom: the file received under basic@2 keeps StudyDescription %r" % DESCRIPTION)
    scene.require(str(second.PatientID) != str(sent.PatientID), "pydicom: the rest is still de-identified (PatientID replaced)")
