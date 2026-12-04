# SPDX-License-Identifier: Apache-2.0
"""The program opens on the real server, shows what it holds and a receiver that answers."""

import os
import subprocess

from nopacs_scripts.db import query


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
