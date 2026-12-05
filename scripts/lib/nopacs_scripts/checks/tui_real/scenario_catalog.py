# SPDX-License-Identifier: Apache-2.0
"""Walk the catalog from the home screen down to a series' instances, and compare it with the files sent."""

import re

from nopacs_scripts.dicom import sop_uids


def run(scene):
    """The levels list what the catalog holds: the patient with three instances, its study, its series, and the three instances sent."""
    s = scene.program()
    scene.expect(s, "Audit log", "the home screen is drawn")
    s.press("\r")
    scene.expect(s, "NoPACs › Tenants", "enter on Tenants opens the list")
    scene.expect(s, "lab", "the tenant lab is listed")
    s.press("\r")
    scene.expect(s, "NoPACs › Tenants › lab", "enter opens the tenant lab")
    scene.choose(s, "catalog")
    # One patient per patient id sent so far: the seed's two, and any an earlier scenario sent.
    n = len(scene.sent)
    scene.expect(s, "Patients of lab  [%d rows]" % n, "the catalog lists the %d patients sent" % n)
    scene.require(len(re.findall(r"^[> ] pat-", s.screen.text(), re.M)) == n, "%d patient rows" % n, s)
    scene.select_row(s, r"pat-\S+\s+1\s+3\s", "the patient with one study of three instances")
    s.press("\r")
    scene.expect(s, "Studies of pat-", "enter lists the patient's studies")
    scene.expect(s, "[1 row]", "one study")
    s.press("\r")
    scene.expect(s, "Series of pat-", "enter lists the study's series")
    s.press("\r")
    scene.expect(s, "Instances of ser-", "enter lists the series' instances")
    scene.expect(s, "[3 rows]", "three instances")
    path = s.screen.text().split("\n")[0]
    scene.require(re.fullmatch(r"NoPACs › Tenants › lab › catalog › pat-\w+ › stu-\w+ › ser-\w+\s*", path) is not None,
                  "the path line names tenant, patient, study and series (%r)" % path.strip(), s)
    # The UID column is cut, so each row is checked by its prefix against the UIDs pydicom reads from the files sent.
    sent = sop_uids(scene.sent["TUI-A"])
    shown = re.findall(r"^[> ]\s+\d+\s+MR Image Storage\s+.*?\s(1\.2\.826\.\S+?)…?\s*$", s.screen.text(), re.M)
    scene.require(len(shown) == 3 and all(any(u.startswith(p) for u in sent) for p in shown),
                  "the three instance rows are the three files sent, by SOP Instance UID (pydicom's reading)", s)
    scene.quit(s)
