# SPDX-License-Identifier: Apache-2.0
"""The program opens on the real server, shows what it holds and a receiver that answers."""

import os
import re
import subprocess

from nopacs_scripts.db import query


# The places the home menu offers the local operator, in order.
MENU = ["Tenants", "Keys", "Settings", "Audit log", "Retention", "Contexts", "Installation events", "Back up the installation", "Webhooks"]

# The terminal sizes the home screen is drawn whole at.
SIZES = [(80, 24), (100, 30), (120, 40), (200, 50)]


def home_whole(scene, cols, rows):
    """Opens the program on a terminal of cols by rows and requires the home screen whole: the title and the status line in place, the summary above the menu, every menu row on a line of its own and in order, and the key bar on the last line."""
    s = scene.program(cols=cols, rows=rows)
    where = "%dx%d" % (cols, rows)
    scene.expect(s, "What the archive holds", "%s: the summary is drawn" % where)
    scene.expect(s, "q quit", "%s: the key bar is drawn" % where)
    s.read(0.3)
    lines = s.screen.text().split("\n")
    scene.require(len(lines) == rows, "%s: the screen has %d lines (got %d)" % (where, rows, len(lines)), s)
    scene.require(lines[0].startswith("NoPACs") and lines[1].startswith("Home"), "%s: the title lines are in place" % where, s)
    scene.require("q quit" in lines[-1], "%s: the key bar is the last line" % where, s)
    top = next((i for i, l in enumerate(lines) if "What the archive holds" in l), -1)
    scene.require(top >= 0 and any("TENANT" in l for l in lines[top:top + 3]), "%s: the summary keeps its heading and its column heads" % where, s)
    at = top
    for i, label in enumerate(MENU, 1):
        found = next((j for j in range(at + 1, len(lines)) if re.match(r"^[> ] ?%d  %s\b" % (i, re.escape(label)), lines[j])), -1)
        scene.require(found > at, "%s: the menu row %d %s is whole and below the summary" % (where, i, label), s)
        at = found
    scene.quit(s)


def run(scene):
    """Home shows the caller and the tenant's counts, which are the catalog's; the receiver the screen calls up answers dcmtk's echoscu."""
    s = scene.program()
    scene.expect(s, "Signed in  local operator", "the home screen says who is connected")
    scene.expect(s, "Audit log", "the menu is drawn")
    scene.expect(s, "What the archive holds", "the installation summary is drawn")
    scene.expect(s, "2 up", "the tenant's receivers are said to be up")

    # SQLite reads the tenant's catalog file: the summary row is its counts.
    catalog = scene.catalog()
    counts = query(catalog, "SELECT (SELECT count(DISTINCT patient_label) FROM series) AS patients, "
                            "(SELECT count(DISTINCT study_uid) FROM series) AS studies, "
                            "(SELECT count(*) FROM series) AS series, (SELECT count(*) FROM instances) AS instances")[0]
    row = [w for w in s.screen.text().split("\n") if w.startswith("lab ") or w.startswith("  lab ")]
    scene.require(len(row) == 1, "the summary has one row for lab", s)
    words = row[0].split()
    shown = [int(words[1]), int(words[2]), int(words[3]), int(words[4])]
    want = [counts["patients"], counts["studies"], counts["series"], counts["instances"]]
    scene.require(shown == want, "the summary's patients, studies, series and instances %s are the catalog's %s" % (shown, want), s)

    # The receiver the tenant screen shows is listening: dcmtk's echoscu is answered.
    s.press("1")
    scene.expect(s, "NoPACs › Tenants", "the tenant list is drawn")
    scene.expect(s, "lab", "the tenant lab is listed")
    s.press("\r")
    scene.expect(s, "AE ARCHIVE, port %d" % scene.raw_port, "the tenant screen shows the raw receiver's AE title and port")
    exe = os.path.join(scene.args.dcmtk, "echoscu") if scene.args.dcmtk else "echoscu"
    p = subprocess.run([exe, "-v", "-aet", "STORESCU", "-aec", "ARCHIVE", "127.0.0.1", str(scene.raw_port)], capture_output=True, text=True, timeout=60)
    scene.require("Received Echo Response (Success)" in p.stdout + p.stderr, "echoscu to the port on the screen is answered with success")
    scene.quit(s)

    # Several tenants are what squeeze the summary: it must give up lines, never
    # the menu's. The names sort after lab, so the tenant list still opens on it.
    for name in ("zeta1", "zeta2", "zeta3", "zeta4"):
        scene.m("tenant", "create", name)
    for cols, rows in SIZES:
        home_whole(scene, cols, rows)
