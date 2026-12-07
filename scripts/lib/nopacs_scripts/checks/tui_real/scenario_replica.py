# SPDX-License-Identifier: Apache-2.0
"""Move a tenant's files to a second directory by the program's guided steps (attach, backfill, switch after its preview), check the files under the new root by hashlib, route a dcmtk-sent MR file to it, and undo it all."""

import json
import os
import shutil
import time

from nopacs_scripts.dicom import sop_uids
from nopacs_scripts.digest import sha256_file
from nopacs_scripts.report import Failure
from nopacs_scripts.whole import listing, make_study

RIGHT, ESC, TAB, ENTER = "\x1b[C", "\x1b", "\t", "\r"
NEW = "second"


def place(scene, name):
    """The root and path the directory storage name sits at, as `storage show --json` says."""
    doc = json.loads(scene.m("storage", "show", "lab", name, "--json"))
    d = doc.get("storage", doc).get("directory", {})
    return d.get("root", ""), d.get("path", "")


def payload(files):
    """A listing without the server's own bookkeeping files (a lock and an owner marker, whose names begin with a dot), which a storage gains when it serves as a primary."""
    return {k: v for k, v in files.items() if not any(part.startswith(".") for part in k.split(os.sep))}


def replicas(scene):
    """The replicas of lab as `replica list --json` answers them."""
    return json.loads(scene.m("replica", "list", "lab", "--json")).get("replicas", [])


def wait_in_step(scene, series, timeout=150):
    """Waits until the replica holds every series in step and none is waiting or being copied; returns whether it does."""
    deadline = time.time() + timeout
    while time.time() < deadline:
        r = replicas(scene)
        if r and int(r[0].get("seriesInStep", 0)) == series and not int(r[0].get("seriesPending", 0)) and not int(r[0].get("seriesCopying", 0)):
            return True
        time.sleep(0.5)
    return False


def clean_checks(scene, storage, timeout=150):
    """Makes the two checks a switch asks for, a scrub of the storage and a rebuild compare from it, and waits for each; a scrub the server started by itself is waited out first."""
    deadline = time.time() + timeout
    for args in (("job", "scrub", "lab", "--storage", storage, "--wait"),
                 ("job", "rebuild", "lab", "--mode", "compare", "--from-storage", storage, "--wait")):
        while True:
            p = scene.run(*args)
            if p.returncode == 0:
                break
            if time.time() > deadline:
                raise Failure("nopacs %s: exit %d: %s" % (" ".join(args), p.returncode, p.stderr.strip()))
            time.sleep(1)


def to_storage(s, scene):
    """From the home screen to the screen of the storage main."""
    scene.expect(s, "Audit log", "the home screen is drawn")
    s.press(ENTER)
    scene.expect(s, "lab", "the tenant list is drawn")
    s.press(ENTER)
    scene.expect(s, "NoPACs › Tenants › lab", "the tenant is open")
    scene.choose(s, "storages")
    scene.expect(s, "Storages of lab", "choosing storages opens the tenant's storages")
    scene.select_row(s, r"\bmain\b", "the storages list")
    s.press(ENTER)
    scene.expect(s, "Storage main", "enter opens the storage main")
    scene.expect(s, "Next: step 1 of 5, attach an empty storage as a replica", "the storage's screen names the first step of a move")


def open_move(s, scene):
    """Opens the move off main from the storage's screen, which reads where the move stands afresh."""
    scene.choose(s, "move to another storage")
    scene.expect(s, "Move main to another storage", "choosing move to another storage opens the move")
    scene.expect(s, "The move, step by step", "the five steps are listed")


def leave_move(s, scene):
    """esc from the move back to the storage's screen."""
    s.press(ESC)
    scene.expect(s, "Storage main", "esc returns to the storage")


def run(scene):
    """The move main to second: attach (summary first), backfill, switch (preview first, then confirm) by arrows; hashlib finds the files under the new root equal the originals; an MR rule routes a dcmtk-sent file to it; then the rule is emptied, the switch made back, the replica detached and the storage deleted."""
    scene.m("storage", "create", "lab", NEW, "--type", "dir", "--root", "fast", "--path", NEW)
    old_root, new_root = scene.storage_root("lab", "main"), scene.storage_root("lab", NEW)
    originals = payload(listing(old_root))
    scene.require(len(originals) > 0 and payload(listing(new_root)) == {}, "main holds %d files and the new root none" % len(originals))
    held = scene.held()
    series = len({(r["patient"], r["study"], r["series"]) for r in held})
    s = scene.program(cols=140, rows=50)
    to_storage(s, scene)
    open_move(s, scene)

    # Step 1: pick the empty storage; the summary counts what will be copied before anything is attached.
    scene.expect(s, "now    1. Attach an empty storage as a replica", "the move stands at step 1")
    s.press(ENTER)
    scene.expect(s, "Attach a replica to lab", "enter opens the attach form")
    scene.expect(s, "second  (directory fast/second, online)", "the form offers the empty storage second, already picked")
    scene.expect(s, "main  (directory fast/main, online)", "the primary is main, preset")
    for _ in range(4):
        s.press(TAB)
    s.press(ENTER)
    scene.expect(s, "Attach second as a replica of main", "the summary of the attach opens")
    scene.expect(s, "What will be copied", "the summary says what will be copied")
    text = s.screen.text()
    scene.require("Instances in the tenant  %d" % len(held) in text and "Series in the tenant     %d" % series in text,
                  "the summary counts %d instances in %d series, as sqlite3 does" % (len(held), series), s)
    scene.require(replicas(scene) == [], "nothing is attached while the summary is shown (replica list)")
    scene.choose(s, "attach the replica")
    scene.expect(s, "now    2. Copy what the replica lacks", "the attach is made and the move stands at step 2")
    r = replicas(scene)
    scene.require(len(r) == 1 and r[0].get("replica") == NEW and r[0].get("primary") == "main", "replica list shows second as a replica of main (%r)" % r)

    # Step 2: the backfill, asked for and started.
    s.press(ENTER)
    scene.expect(s, "Backfill replica second", "enter opens the backfill form")
    s.press(RIGHT)
    scene.expect(s, "[yes]", "the copy is switched to yes")
    s.press(ENTER)
    scene.expect(s, "queued", "the copy job is queued, as the screen says")
    scene.require(wait_in_step(scene, series), "the replica holds all %d series in step by the API's own count" % series)

    # The move reads where it stands each time it is opened.
    leave_move(s, scene)
    open_move(s, scene)
    scene.expect(s, "now    4. Preview the switch", "the copy is in step: the move stands at the preview")
    copied = payload(listing(new_root))
    scene.require(copied == originals, "hashlib: the %d files under the new root have the same keys, sizes and SHA-256 as main's (%d files)" % (len(copied), len(originals)))

    # Step 4: the preview changes nothing; the two checks it asks for are made, and it is read again.
    scene.choose(s, "preview the switch")
    scene.expect(s, "Switch main to second", "the preview opens")
    scene.expect(s, "Confirm token", "the preview gives the token")
    scene.require(place(scene, "main") == ("fast", "main") and place(scene, NEW) == ("fast", NEW), "the preview changed nothing: main is at fast/main, second at fast/second")
    s.press(ESC)
    scene.expect(s, "Move main to another storage", "esc returns to the move")
    clean_checks(scene, NEW)
    scene.choose(s, "preview the switch")
    scene.expect(s, "Ready  yes", "after a clean scrub and an empty compare the preview says it is ready")
    scene.choose(s, "confirm")
    scene.expect(s, "Type to confirm", "confirm asks for the token or the primary's name typed")
    scene.expect(s, "To undo: switch again once second is in step", "the confirmation says how to undo")
    s.press("main")
    for _ in range(2):
        s.press(TAB)
    s.press(ENTER)
    scene.expect(s, "Result", "the switch screen is drawn")
    scene.expect(s, "made", "the switch is made")
    scene.require(place(scene, "main") == ("fast", NEW), "storage show: main is now read and written at fast/second (%r)" % (place(scene, "main"),))
    scene.require(place(scene, NEW) == ("fast", "main"), "storage show: second holds main's old place, fast/main (%r)" % (place(scene, NEW),))
    after = payload(listing(new_root))
    scene.require(after == originals, "hashlib: the files under the new root still equal the originals after the switch (only there: %s; missing: %s; differ: %s)" % (
        sorted(set(after) - set(originals))[:5], sorted(set(originals) - set(after))[:5], sorted(k for k in after if k in originals and after[k] != originals[k])[:5]))

    # An MR rule of the receiver raw archives to main, which is at the new root now; dcmtk sends a file to it.
    rules = os.path.join(scene.work, "replica-rules.json")
    with open(rules, "w") as f:
        f.write('{"archiveRules":[{"name":"mr","when":"Modality == \\"MR\\"","storage":"main"}]}')
    scene.m("route", "create", "lab", "raw", rules, "--activate")
    files = make_study(scene.args.pydicom_corpus, os.path.join(scene.work, "corpus-replica"), "Tui^Replica", "TUI-R", ["MR_small.dcm"])
    sent, output = scene.storescu(scene.raw_port, files)
    scene.require(sent == len(files), "storescu sent %d of %d files to raw%s" % (sent, len(files), "" if sent == len(files) else ":\n" + output[-400:]))
    scene.require(scene.wait_held(len(held) + len(files)) == len(held) + len(files), "the catalog holds the file the MR rule archived")
    uid = sop_uids(files)[0]
    row = next(r for r in scene.held() if r["uid"] == uid)
    landed = os.path.join(new_root, row["storage_key"])
    scene.require(os.path.isfile(landed), "the file is an object under the new root (%s)" % row["storage_key"])
    scene.require(sha256_file(landed) == row["sha256"], "hashlib: its SHA-256 is the catalog's (%s)" % row["sha256"][:16])
    hits = scene.m("route", "hits", "lab", "raw")
    scene.require("mr" in hits, "route hits names the rule mr (%r)" % hits.strip()[:120])
    leave_move(s, scene)

    # Undo: the rule emptied, the places swapped back once the replica is in step again, the replica detached, the storage deleted.
    empty = os.path.join(scene.work, "replica-empty.json")
    with open(empty, "w") as f:
        f.write("{}")
    scene.m("route", "create", "lab", "raw", empty, "--activate")
    scene.require(wait_in_step(scene, series + 1), "the replica holds the new series in step too")
    clean_checks(scene, NEW)
    token = json.loads(scene.m("replica", "switch", "lab", "main", NEW, "--validate", "--json"))["confirm"]
    scene.m("replica", "switch", "lab", "main", NEW, "--confirm", token, "--wait")
    scene.require(place(scene, "main") == ("fast", "main"), "the switch back puts main at fast/main again")
    scene.m("replica", "detach", "lab", NEW, "--yes")
    scene.m("storage", "delete", "lab", NEW, "--yes")
    shutil.rmtree(new_root, ignore_errors=True)
    scene.require(replicas(scene) == [], "no replica is left")
    scene.quit(s, "\x03")
