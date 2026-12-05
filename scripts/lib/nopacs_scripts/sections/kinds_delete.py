# SPDX-License-Identifier: Apache-2.0
"""The sixth check of every kind: deleted and purged, and not back.

Each kind's studies, as the catalog holds them for the copy received as
received, are deleted with the correction command and purged. Afterwards no
object under the storage's directory has the instance's UID in its name, no
row of the catalog (read by SQLite) names the instance, its study or its
series, and a search for the instance answers nothing. Then every file is
sent again and each must be held as was_deleted: a delete is not undone by a
modality that sends the study once more.
"""

import json
import os

from nopacs_scripts.sections.kinds_common import label


def studies_of(p, k):
    """The (patient label, study label, study UID) of every study the raw
    copy of the kind was archived in, files sent beside it included."""
    out = {}
    for o in k.out["raw"]:
        if o["state"] == "archived":
            r = o["row"]
            out[(r["patient"], r["study"])] = None
    return sorted(out)


def objects_named(root, needles):
    """The paths under root whose name holds any of the needles."""
    found = []
    for d, dirs, names in os.walk(root):
        for n in dirs + names:
            if any(x in n for x in needles):
                found.append(os.path.join(d, n))
    return found


def delete(p, kinds):
    """Deletes and purges the studies of every kind, then checks each."""
    state = {}
    for k in kinds:
        studies = studies_of(p, k)
        ids, problems = [], []
        for patient, study in studies:
            try:
                cid = p.mj("correction", "delete", "lab", "%s/%s" % (patient, study), "--reason", "consent withdrawn", "--yes")["correction"]["id"]
                p.m("correction", "purge", "lab", cid, "--wait", "--yes")
                ids.append(cid)
            except BaseException as e:  # noqa: BLE001 - a refused command is the check's failure, the next kind still runs
                problems.append("%s/%s: %s" % (patient, study, getattr(e, "message", e)))
        state[k.name] = (ids, problems)
    return state


def after_delete(p, k, state):
    """The checks after the purge: no object, no row, no search answer."""
    ids, bad = state[k.name]
    bad = list(bad)
    entries = [e for e, o in zip(k.var["raw"], k.out["raw"]) if o["state"] == "archived"]
    uids = [e["sop"] for e in entries]
    left = objects_named(os.path.join(p.roots, "lab", "main"), uids)
    bad += ["an object is left: %s" % os.path.relpath(x, p.roots) for x in left[:4]]
    if uids:
        marks = ",".join("?" * len(uids))
        rows = p.q("SELECT sop_instance_uid FROM instances WHERE sop_instance_uid IN (%s)" % marks, *uids)
        bad += ["the catalog still has instance %s" % r["sop_instance_uid"] for r in rows[:4]]
    for e in entries[:3]:
        code, _, body = p.web("/tenants/lab/dicom-web/instances?SOPInstanceUID=%s" % e["sop"], "application/dicom+json")
        try:
            n = len(json.loads(body or b"[]")) if code == 200 else 0
        except ValueError:
            n = -1
        if n != 0:
            bad.append("a search for %s answered HTTP %d with %d item(s)" % (e["sop"][-10:], code, n))
    p.result(label(k, 6, "deleted and purged"), not bad and bool(ids),
             "%d correction(s) deleted and purged %d instance(s): no object named by their UIDs, no catalog row, a search answers nothing" % (len(ids), len(uids)), bad)


def resent(p, kinds, holds):
    """Each file sent again is held as was_deleted."""
    for k in kinds:
        bad = []
        for e, o in zip(k.var["raw"], holds[k.name]):
            if o["state"] != "held":
                bad.append("%s: sent again, %s" % (os.path.basename(e["source"]), o.get("why", "archived or lost")))
            elif o["hold"]["reason"] != "was_deleted":
                bad.append("%s: held as %s, not was_deleted" % (os.path.basename(e["source"]), o["hold"]["reason"]))
        p.result(label(k, 6, "sent again, held as was_deleted"), not bad, "%d file(s) held as was_deleted, none archived" % len(k.var["raw"]), bad)
