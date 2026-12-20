# SPDX-License-Identifier: Apache-2.0
"""Add a directory storage and a receiver by arrows, each tested before it is saved; dcmtk's echoscu and storescu then reach the receiver by what the screen says, and pydicom reads the archived file back."""

import json
import os
import re
import stat
import subprocess
import warnings

from pydicom import dcmread

from nopacs_scripts.net import free_ports
from nopacs_scripts.whole import make_study

JSON = ("-X", "POST", "-H", "Content-Type: application/json", "-H", "Connect-Protocol-Version: 1")
LIST_STORAGES = "/nopacs.v1.StorageService/ListStorages"
LIST_RECEIVERS = "/nopacs.v1.ReceiverService/ListReceivers"
RIGHT, ESC, TAB, ENTER = "\x1b[C", "\x1b", "\t", "\r"


def names(scene, procedure, key):
    """The names lab holds of what a List method answers, asked by curl (an outside client of the API)."""
    code, _, body, rc = scene.curl(procedure, *JSON, "-d", '{"tenant": "lab"}')
    scene.require(rc == 0 and code == 200, "curl %s answers 200 (got %d, curl status %d)" % (procedure.rsplit("/", 1)[1], code, rc))
    return [x.get("name") for x in json.loads(body or b"{}").get(key, [])]


def left_on_disk(scene):
    """Every file and folder under the directory root, as ls -R would list them, relative to the root."""
    out = subprocess.run(["ls", "-R", scene.roots], capture_output=True, text=True, timeout=30)
    return out.stdout


def to_storages(s, scene):
    """From the home screen to the tenant lab's storages list."""
    scene.expect(s, "Audit log", "the home screen is drawn")
    s.press(ENTER)
    scene.expect(s, "lab", "the tenant list is drawn")
    s.press(ENTER)
    scene.expect(s, "nopacs › Tenants › lab", "the tenant is open")
    scene.choose(s, "storages")
    scene.expect(s, "Storages of lab", "choosing storages opens the tenant's storages")


def fill_storage(s, scene, name, path):
    """Opens the add flow and fills a directory storage by arrows: type, name, the root (the only one is picked), path; enter tests."""
    s.press("a")
    scene.expect(s, "Add a storage to lab", "a opens the add flow")
    scene.expect(s, "[directory]", "the first field is the type, a directory")
    s.press(TAB)
    s.press(name)
    s.press(TAB)
    scene.expect(s, "fast", "the root is a choice of the installation's roots, already picked")
    s.press(TAB)
    s.press(path)
    scene.expect(s, "$ nopacs storage create lab %s --type dir --root fast --path %s --test-only" % (name, path), "the command line shows the test: --test-only")
    s.press(TAB)
    s.press(ENTER)


def run(scene):
    """A storage is tested (nothing left on disk, nothing in the list), added and listed; a root that cannot be written shows the write step failed; a receiver is added, and dcmtk reaches it by the AE title and port read from the screen."""
    s = scene.program(cols=140, rows=45)
    to_storages(s, scene)
    scene.require(names(scene, LIST_STORAGES, "storages") == ["main"], "lab holds the one storage main before")
    before = left_on_disk(scene)

    # A storage added by arrows, tested first: the test leaves nothing behind and saves nothing.
    fill_storage(s, scene, "tui-store", "tuipath")
    scene.expect(s, "Every step passed; nothing is saved yet.", "the test passed, every step, and nothing is saved yet")
    for step in ("write", "read", "compare", "remove"):
        scene.expect(s, step, "the step %s is shown" % step)
    scene.expect(s, "$ nopacs storage create lab tui-store --type dir --root fast --path tuipath", "the command at the save has no --test-only")
    scene.require("--test-only" not in s.screen.text().split("$ nopacs storage create")[-1].split("\n")[0], "the command at the save does not carry --test-only", s)
    scene.require(left_on_disk(scene) == before, "ls of the root shows nothing left behind by the test")
    scene.require(names(scene, LIST_STORAGES, "storages") == ["main"], "curl ListStorages shows no new storage at the test step")
    s.press(ENTER)
    scene.expect(s, "Storage tui-store", "Add saves the storage and opens its screen")
    scene.require(names(scene, LIST_STORAGES, "storages") == ["main", "tui-store"], "curl ListStorages shows the storage after Add")

    # A root that cannot be written: the write step is named as failed, and Cancel saves nothing.
    ro = os.path.join(scene.roots, "lab", "tui-ro")
    os.makedirs(ro, exist_ok=True)
    os.chmod(ro, stat.S_IRUSR | stat.S_IXUSR)
    try:
        s.press(ESC)
        scene.expect(s, "Storages of lab", "esc returns to the list")
        fill_storage(s, scene, "tui-ro", "tui-ro")
        scene.expect(s, "The step write failed; nothing is saved.", "the screen names the step that failed")
        scene.expect(s, "Add anyway", "Add anyway is its own choice")
        s.press("\x1b[B" * 2)
        s.press(ENTER)
        scene.expect(s, "Storages of lab", "Cancel leaves the flow")
        scene.require(names(scene, LIST_STORAGES, "storages") == ["main", "tui-store"], "nothing was saved for the root that cannot be written")
    finally:
        os.chmod(ro, stat.S_IRWXU)

    # A receiver: its panel says what the sender must set, and dcmtk uses exactly that.
    port = free_ports(1)[0]
    scene.m("setting", "set", "receiver.ports", "%d,%d,%d" % (scene.raw_port, scene.deid_port, port), "--tenant", "lab")
    s.press(ESC)
    scene.expect(s, "nopacs › Tenants › lab", "esc returns to the tenant")
    scene.choose(s, "receivers")
    scene.expect(s, "Receivers of lab", "choosing receivers opens the tenant's receivers")
    scene.require(names(scene, LIST_RECEIVERS, "receivers") == ["deid", "raw"], "lab holds the receivers raw and deid before")
    s.press("a")
    scene.expect(s, "Add a receiver to lab", "a opens the add flow")
    scene.expect(s, "[DICOM]", "the first field is the type, DICOM")
    s.press(TAB)
    s.press("tui-rx")
    s.press(TAB)
    s.press(RIGHT)  # the storage: main, the first by name
    s.press(TAB)
    s.press(RIGHT)  # the de-identification: the tenant's one profile is picked first, then as received
    scene.expect(s, "as received (no de-identification)", "the tenant allows archiving as received, which is picked")
    s.press(TAB)  # the naming rule: the default preset is kept
    s.press(TAB)
    s.press("ARCHIVE")
    s.press(TAB)  # the port: the only allotted port still free is already picked
    s.press(TAB)
    s.press(TAB)
    s.press("STORESCU")
    scene.expect(s, "--aet ARCHIVE --port %d --allow-aet STORESCU" % port, "the command line shows the AE title, the port and the caller")
    for _ in range(3):  # the faces, the sample file and the switch are kept
        s.press(TAB)
    s.press(ENTER)
    scene.expect(s, "Every step passed; nothing is saved yet.", "the receiver's test passed")
    scene.expect(s, "can be bound", "the port step says the port can be bound")
    scene.require(names(scene, LIST_RECEIVERS, "receivers") == ["deid", "raw"], "curl ListReceivers shows no new receiver at the test step")
    s.press(ENTER)
    scene.expect(s, "What the sender must set to reach receiver tui-rx", "the panel says what the sender must set")
    text = s.screen.text()
    ae = re.search(r"Called AE title: (\S+)", text)
    shown = re.search(r"Port: (\d+)", text)
    scene.require(ae is not None and shown is not None and "Host:" in text, "the panel gives the AE title, the port and the host", s)
    scene.require(names(scene, LIST_RECEIVERS, "receivers") == ["deid", "raw", "tui-rx"], "curl ListReceivers shows the receiver after Add")
    s.press(ENTER)
    scene.expect(s, "Receiver tui-rx", "enter goes on to the receiver's screen")
    scene.quit(s)
    scene.wait_receivers(receivers=("tui-rx",))

    # dcmtk uses what the panel said, and nothing else.
    exe = os.path.join(scene.args.dcmtk, "echoscu") if scene.args.dcmtk else "echoscu"
    echo = subprocess.run([exe, "-v", "-aet", "STORESCU", "-aec", ae.group(1), "127.0.0.1", shown.group(1)], capture_output=True, text=True, timeout=60)
    scene.require(echo.returncode == 0 and "Received Echo Response (Success)" in echo.stdout + echo.stderr,
                  "dcmtk echoscu to %s:%s succeeds (status %d)" % (ae.group(1), shown.group(1), echo.returncode))
    out = os.path.join(scene.work, "corpus-storage")
    files = make_study(scene.args.pydicom_corpus, out, "Tui^Storage", "TUI-S", ["MR_small.dcm"])
    held = len(scene.held())
    sent, output = scene.storescu(int(shown.group(1)), files)
    scene.require(sent == len(files), "storescu sent %d of %d files to the new receiver (%s)" % (sent, len(files), output[-200:]))
    scene.require(scene.wait_held(held + len(files)) == held + len(files), "the catalog holds the file the new receiver archived")
    got = os.path.join(scene.work, "downloaded-storage")
    scene.m("dataset", "download", "lab", "--receiver", "tui-rx", "--out", got, "--quiet")
    found = [os.path.join(d, n) for d, _, ns in os.walk(got) for n in ns if n.endswith(".dcm")]
    scene.require(len(found) == len(files), "%d file downloaded for the receiver tui-rx, want %d" % (len(found), len(files)))
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        sent_uid = str(dcmread(files[0], stop_before_pixels=True).SOPInstanceUID)
        back = dcmread(found[0])
        scene.require(str(back.SOPInstanceUID) == sent_uid and back.pixel_array.size > 0, "pydicom reads the file back, as received, with its pixels")
