# SPDX-License-Identifier: Apache-2.0
"""Add a DICOM peer as a node and as a sender by arrows, each tried before it is saved; a pynetdicom peer records what it was asked and sent, and pydicom reads what it received."""

import json
import os
import re
import warnings

from pydicom import dcmread

from nopacs_scripts.dicom import sop_uids
from nopacs_scripts.net import free_port
from nopacs_scripts.peer import Peer, study_match

JSON = ("-X", "POST", "-H", "Content-Type: application/json", "-H", "Connect-Protocol-Version: 1")
LIST_NODES = "/nopacs.v1.NodeService/ListNodes"
LIST_SENDERS = "/nopacs.v1.SenderService/ListSenders"
RIGHT, ESC, TAB, ENTER = "\x1b[C", "\x1b", "\t", "\r"

# The fields of a DICOM node's form after the name, host, port and AE titles:
# the model, the method, the receiver, the store AE title, three limits and the
# five TLS fields.
NODE_FIELDS_AFTER_TITLES = 12
# The fields of a DICOM sender's form after the peer's AE title: ours, the
# transcoding, the five TLS fields and the switch.
SENDER_FIELDS_AFTER_TITLES = 8

# What a one-study search must never carry: the person's name, identifier or
# birth date, which the test asks for nothing of.
IDENTIFYING = ("PatientName", "PatientID", "PatientBirthDate")


def names(scene, procedure, key):
    """The names lab holds of what a List method answers, asked by curl (an outside client of the API)."""
    code, _, body, rc = scene.curl(procedure, *JSON, "-d", '{"tenant": "lab"}')
    scene.require(rc == 0 and code == 200, "curl %s answers 200 (got %d, curl status %d)" % (procedure.rsplit("/", 1)[1], code, rc))
    return [x.get("name") for x in json.loads(body or b"{}").get(key, [])]


def to_nodes(s, scene):
    """From the home screen to the tenant lab's nodes list."""
    scene.expect(s, "Audit log", "the home screen is drawn")
    s.press(ENTER)
    scene.expect(s, "lab", "the tenant list is drawn")
    s.press(ENTER)
    scene.expect(s, "nopacs › Tenants › lab", "the tenant is open")
    scene.choose(s, "nodes")
    scene.expect(s, "DICOM nodes of lab", "choosing nodes opens the tenant's nodes")


def fill_node(s, scene, name, port):
    """Opens the add flow, picks a node, and fills a DICOM node by arrows, then tests it: type (a DICOM peer), name, host, port, the peer's AE title and ours; enter on the last field tests."""
    s.press("a")
    scene.expect(s, "Add a DICOM node to lab", "a opens the add step")
    s.press(RIGHT * 2)
    scene.expect(s, "$ nopacs node create lab NAME", "the kind chosen is a node: the command line says so")
    s.press(ENTER)
    scene.expect(s, "Add a node to lab", "the node's own flow opens")
    scene.expect(s, "[DICOM peer]", "the first field is the type, a DICOM peer")
    for text in (name, "127.0.0.1", str(port), "PEERQ"):
        s.press(TAB)
        s.press(text)
    # Our AE title is a picker of the receivers' titles; this one is none of
    # them, so it is typed into the picker and accepted as typed, which moves
    # on to the next field.
    s.press(TAB)
    s.press(ENTER)
    scene.expect(s, "Pick an AE title", "enter opens the list of AE titles")
    s.press("NOPACS")
    scene.expect(s, "use this as typed", "a title that is none of the receivers' is offered as typed")
    s.press(ENTER)
    scene.expect(s, "[move]", "the node is pulled by move, the first method")
    for _ in range(NODE_FIELDS_AFTER_TITLES - 1):
        s.press(TAB)
    s.press(ENTER)


def shows_no_identity(peer, scene):
    """The one C-FIND the peer was asked asked for the level and nothing identifying."""
    scene.require(len(peer.finds) == 1, "the peer received exactly one C-FIND (got %d)" % len(peer.finds))
    keys = peer.finds[0]["keys"]
    scene.require(keys.get("QueryRetrieveLevel") == "STUDY", "the C-FIND is at the study level (%r)" % keys)
    scene.require(all(k not in keys for k in IDENTIFYING), "the C-FIND identifier names no patient name, id or birth date (%r)" % keys)
    scene.require(set(keys) <= {"QueryRetrieveLevel", "StudyInstanceUID"}, "the C-FIND identifier holds only the level and a study UID (%r)" % keys)
    uid = keys.get("StudyInstanceUID", "")
    scene.require(uid.startswith("2.25.") and uid not in {r["study_uid"] for r in scene.held()},
                  "the study UID is a fresh random one that names none of the archive's studies (%r)" % uid)


def fill_sender(s, scene, name, port):
    """Opens the add flow, picks a sender, and fills a DICOM sender by arrows, switches it on and tests it."""
    s.press("a")
    scene.expect(s, "Add a DICOM node to lab", "a opens the add step")
    s.press(RIGHT)
    scene.expect(s, "$ nopacs sender create lab NAME", "the kind chosen is a sender: the command line says so")
    s.press(ENTER)
    scene.expect(s, "Add a sender to lab", "the sender's own flow opens")
    scene.expect(s, "[DICOM peer]", "the first field is the type, a DICOM peer")
    for text in (name, "127.0.0.1", str(port), "PEERQ"):
        s.press(TAB)
        s.press(text)
    scene.expect(s, "Our AE title", "our AE title is a field, with one offered")
    scene.expect(s, "ARCHIVE", "the title offered is a receiver's")
    for _ in range(SENDER_FIELDS_AFTER_TITLES):
        s.press(TAB)
    s.press(RIGHT)
    scene.expect(s, "[yes]", "the sender is switched on as it is added")
    s.press(ENTER)


def run(scene):
    """A peer is added as a node (tried first: one C-ECHO, one C-FIND asking for nothing that names a patient; nothing saved until Add; a panel says what the peer must set), tried again with the peer stopped (the echo step fails), then added as a sender (its test passes) and sent a series of the selection, which pydicom finds whole at the peer."""
    peer_port = free_port()
    store = os.path.join(scene.work, "peer-store")
    peer = Peer(peer_port, aet="PEERQ", store_dir=store, matches=[study_match(study_uid="1.2.3.4")])
    scene.peers.append(peer)
    peer.start()
    scene.m("setting", "set", "sender.destinations", "127.0.0.1 ports=%d" % peer_port)

    s = scene.program(cols=140, rows=50)
    to_nodes(s, scene)
    scene.require(names(scene, LIST_NODES, "nodes") == [], "lab holds no node before")

    # A node added by arrows, tried first: the peer answers one C-ECHO and one C-FIND, and nothing is saved.
    fill_node(s, scene, "peerq", peer_port)
    scene.expect(s, "Every step passed; nothing is saved yet.", "the test passed, every step, and nothing is saved yet")
    for step in ("echo", "find"):
        scene.expect(s, step, "the step %s is shown" % step)
    scene.expect(s, "> Add", "Add is the choice offered")
    scene.require(len(peer.echoes) == 1 and peer.echoes[0] == "NOPACS", "the peer received exactly one C-ECHO, from our AE title (%r)" % peer.echoes)
    shows_no_identity(peer, scene)
    scene.require(names(scene, LIST_NODES, "nodes") == [], "curl ListNodes shows no node at the test step")
    s.press(ENTER)
    scene.expect(s, "What the other side must set so node peerq and this archive reach each other", "the panel says what the peer must set")
    panel = s.screen.text()
    ae = re.search(r"AE title: (\S+)\s+\(receiver (\S+)\)", panel)
    port = re.search(r"Port: (\d+)", panel)
    scene.require(ae is not None and port is not None and "Host: " in panel and "Accept associations from AE title NOPACS" in panel,
                  "the panel gives the receiver's AE title and port, a host, and the title it is called with", s)
    scene.require(ae.group(1) == "ARCHIVE" and int(port.group(1)) in (scene.raw_port, scene.deid_port),
                  "the AE title and port are the chosen receiver's (%s %s, %s)" % (ae.group(1), ae.group(2), port.group(1)))
    scene.require(names(scene, LIST_NODES, "nodes") == ["peerq"], "curl ListNodes shows the node after Add")
    s.press(ENTER)
    scene.expect(s, "Node peerq", "enter goes on to the node's screen")
    s.press(ESC)
    scene.expect(s, "DICOM nodes of lab", "esc returns to the nodes list")

    # The peer stopped: the echo step fails with the server's own phrase, and Add anyway is its own choice.
    peer.stop()
    fill_node(s, scene, "peerq2", peer_port)
    scene.expect(s, "The step echo failed; nothing is saved.", "the screen names the echo step as the one that failed")
    scene.expect(s, "Add anyway", "Add anyway is its own choice")
    scene.expect(s, "the peer refused the connection", "the echo step says it in the server's own words: the peer refused the connection")
    scene.expect(s, "not tried", "the find step is shown as not tried")
    scene.require(names(scene, LIST_NODES, "nodes") == ["peerq"], "nothing was saved for the peer that does not answer")
    s.press("\x1b[B" * 2)
    s.press(ENTER)
    scene.expect(s, "DICOM nodes of lab", "Cancel leaves the flow")
    scene.require(names(scene, LIST_NODES, "nodes") == ["peerq"], "curl ListNodes still shows only the first node")

    # The peer back, and the same peer added as a sender: tested, then added switched on.
    peer = Peer(peer_port, aet="PEERQ", store_dir=store, matches=[])
    scene.peers.append(peer)
    peer.start()
    fill_sender(s, scene, "peers", peer_port)
    scene.expect(s, "Every step passed; nothing is saved yet.", "the sender's test passed, every step")
    scene.expect(s, "associate", "the step associate is shown")
    scene.require(len(peer.echoes) == 1, "the peer received one C-ECHO for the sender's test (got %d)" % len(peer.echoes))
    scene.require(names(scene, LIST_SENDERS, "senders") == [], "curl ListSenders shows no sender at the test step")
    s.press(ENTER)
    scene.expect(s, "What the peer must allow so sender peers can send to it", "the panel says what the peer must allow")
    scene.require(names(scene, LIST_SENDERS, "senders") == ["peers"], "curl ListSenders shows the sender after Add")
    s.press(ENTER)
    scene.expect(s, "Sender peers", "enter goes on to the sender's screen")
    scene.m("sender", "update", "lab", "peers", "--allow-identified")  # the files in this scene are archived as received
    scene.expect(s, "Allow identified", "the sender's screen is drawn")
    s.read(1.0)  # a read of the screen may be under way, which an esc would cancel rather than leave
    s.press(ESC)
    scene.expect(s, "DICOM nodes of lab", "esc returns to the nodes list")
    s.press(ESC)
    scene.expect(s, "nopacs › Tenants › lab", "esc returns to the tenant")

    # A series of the catalog, marked and sent to the sender: the peer holds every file of it.
    scene.choose(s, "catalog")
    scene.expect(s, "Patients of lab", "the catalog is open")
    scene.select_row(s, r"pat-\S+\s+1\s+3\s", "the patient with the three-file series")
    s.press(ENTER)
    scene.expect(s, "Studies of pat-", "its studies")
    s.press(ENTER)
    scene.expect(s, "Series of pat-", "its series")
    s.press(" ")
    scene.expect(s, "(1 marked)", "space marks the series")
    scene.choose(s, "view the selection", tab=True)
    scene.expect(s, "Selection of lab", "choosing view the selection opens it")
    scene.choose(s, "send the selection", tab=True)
    scene.expect(s, "Send the selection of lab", "choosing send the selection opens the send of the selection")
    scene.expect(s, "What will be sent", "the form says what will be sent first")
    for what in ("opens the list of senders", "takes the one sender", "sends"):
        s.press(ENTER)  # one at a time: keys written together are read as one
        s.read(0.5)
        print("ok    enter " + what, flush=True)
    scene.expect(s, "To sender  peers", "the send opens its job, live")
    got = []
    for _ in range(300):
        s.read(0.2)
        got = sorted(os.listdir(store)) if os.path.isdir(store) else []
        if len(got) >= len(scene.sent["TUI-A"]):
            break
    scene.require(len(got) == len(scene.sent["TUI-A"]), "the peer received %d files, want the series' %d" % (len(got), len(scene.sent["TUI-A"])), s)
    sent = set(sop_uids(scene.sent["TUI-A"]))
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        back = {str(dcmread(os.path.join(store, n)).SOPInstanceUID) for n in got}
    scene.require(back == sent, "pydicom reads the files the peer received: the series' SOP Instance UIDs, whole")
    scene.quit(s)
