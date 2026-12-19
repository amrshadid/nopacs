# SPDX-License-Identifier: Apache-2.0
"""Check NoPACs' dataset snapshots with tools that are not NoPACs: curl,
shasum, tar, bagit.py and dcmtk's dcmdump.

Input: the path of a JSON file
  {"base": <the server's URL, http://host:port>,
   "tenant": <the tenant's name>,
   "key": <a key with the admin role on the tenant, which edits and deletes>,
   "originals": [<path of each file the tenant was sent>, ...],
   "dcmdump": <path of dcmtk's dcmdump>}

The check

  * makes a snapshot of the whole tenant by the SOP Instance UIDs dcmdump
    reads from the files that were sent, and finds exactly those UIDs in it;
  * writes the members as the lines the API's documentation gives and finds
    the snapshot's digest with hashlib and with shasum;
  * finds each member's SHA-256 and size equal to those of the bytes curl
    reads from the tenant at that moment, through a package of it;
  * edits one instance and deletes another, then finds the snapshot
    unchanged, the one superseded, the other withdrawn and the rest current;
  * exports the snapshot as a BagIt bag, which bagit.py --validate accepts;
    the bag holds exactly the current members, each with the snapshot's
    SHA-256, the same list of members, and names the two it lacks with why;
  * deletes the snapshot: it is gone, and every file is still served.

Exit status 0 when everything agrees; the differences are printed otherwise.
"""

import hashlib
import json
import os
import shutil
import sys
import tempfile

from nopacs_scripts.checks.download_package import api, fetch, run, sha_file


def members_of(cfg, snapshot):
    """Every member of a snapshot, page after page of three."""
    out, token = [], ""
    while True:
        page = api(cfg, "DatasetService/ListDatasetMembers", {"tenant": cfg["tenant"], "id": snapshot, "pageSize": 3, "pageToken": token})
        out += page.get("members", [])
        token = page.get("nextPageToken", "")
        if not token:
            return out


def resolved(cfg, snapshot):
    """What became of every member: state and answer by SOP Instance UID."""
    out, token = {}, ""
    while True:
        page = api(cfg, "DatasetService/ResolveDataset", {"tenant": cfg["tenant"], "id": snapshot, "pageSize": 3, "pageToken": token})
        for m in page.get("members", []):
            out[m["member"]["sopInstanceUid"]] = m
        token = page.get("nextPageToken", "")
        if not token:
            return out


def lines_of(members):
    """The members as the lines the digest is of."""
    rows = []
    for m in sorted(members, key=lambda m: m["sopInstanceUid"].encode()):
        rows.append("\t".join([m["sha256"], str(m["size"]), m["sopInstanceUid"], str(m["revision"]), m["seriesUid"],
                               m["studyUid"], m["patientId"], m.get("profile") or "-"]) + "\n")
    return "".join(rows).encode()


def uid_of(cfg, path):
    """The SOP Instance UID dcmdump reads from a file."""
    code, out = run([cfg["dcmdump"], "+P", "SOPInstanceUID", path])
    if code != 0 or "[" not in out:
        raise RuntimeError("dcmdump of %s: %s" % (path, out[:120]))
    return out.split("[", 1)[1].split("]", 1)[0]


def export(cfg, work, name, snapshot):
    """Export the snapshot as a bag, fetch and extract it, and return its
    package, its folder and its instances' paths by SOP Instance UID."""
    made = api(cfg, "DownloadService/CreatePackage", {"tenant": cfg["tenant"], "dataset": snapshot, "layout": "PACKAGE_LAYOUT_BAGIT"})
    status, _, tar = fetch(cfg, work, name + ".tar", made["parts"][0]["url"])
    if status != 200 or len(made["parts"]) != 1:
        raise RuntimeError("the export's link answered %d, %d parts" % (status, len(made["parts"])))
    dest = os.path.join(work, name)
    os.makedirs(dest)
    code, out = run(["tar", "-xf", tar, "-C", dest])
    if code != 0:
        raise RuntimeError("tar: " + out)
    root = os.path.join(dest, made["package"]["id"])
    files = {}
    for base, _, names in os.walk(os.path.join(root, "data")):
        for n in names:
            if n.endswith(".dcm"):
                files[uid_of(cfg, os.path.join(base, n))] = os.path.join(base, n)
    return made["package"], root, files


def one_named(root, name):
    """The content of the one file of that name under root."""
    found = [os.path.join(base, name) for base, _, names in os.walk(root) if name in names]
    if len(found) != 1:
        raise RuntimeError("the bag holds %d files named %s" % (len(found), name))
    with open(found[0], "rb") as f:
        return f.read()


def correct(cfg, what, target, **more):
    """Preview a correction and make it with the preview's token."""
    body = {"tenant": cfg["tenant"], "target": target, "reason": "the check of snapshots", **more}
    token = api(cfg, "CorrectionService/" + what, {**body, "validateOnly": True})["preview"]["confirm"]
    return api(cfg, "CorrectionService/" + what, {**body, "confirm": token})["correction"]


def check(cfg, work, expect):
    """The steps the module's text lists."""
    tenant = cfg["tenant"]
    want = sorted(uid_of(cfg, p) for p in cfg["originals"])
    snap = api(cfg, "DatasetService/CreateDataset", {"tenant": tenant, "uids": want, "description": "the check's set"})["dataset"]
    members = members_of(cfg, snap["id"])
    expect("the snapshot holds the %d instances sent" % len(want), [m["sopInstanceUid"] for m in members] == want)

    lines = lines_of(members)
    expect("hashlib's SHA-256 of the members' lines is the digest", hashlib.sha256(lines).hexdigest() == snap["digest"])
    listed = os.path.join(work, "dataset-members.txt")
    with open(listed, "wb") as f:
        f.write(lines)
    code, out = run(["shasum", "-a", "256", listed])
    expect("shasum of the members' lines is the digest: %s" % out, code == 0 and out.split()[0] == snap["digest"])

    _, root, files = export(cfg, work, "before", snap["id"])
    sums = {m["sopInstanceUid"]: (m["sha256"], int(m["size"])) for m in members}
    expect("before any change the export holds every member with the snapshot's bytes",
           {u: (sha_file(p), os.path.getsize(p)) for u, p in files.items()} == sums)

    # One correction at a time holds a series, so the two are of different ones.
    edited = want[0]
    series = {m["sopInstanceUid"]: m["seriesUid"] for m in members}
    deleted = next(u for u in want if series[u] != series[edited])
    rest = [u for u in want if u not in (edited, deleted)]
    refs = [{"instanceId": m["sopInstanceUid"], "revision": m["revision"]} for m in members]
    where = {m["member"]["instanceId"]: m for m in api(cfg, "CorrectionService/ResolveInstances", {
        "tenant": tenant, "members": refs})["instances"]}
    for uid, what, more in [(edited, "Edit", {"changes": [{"attribute": "ImageComments", "value": "edited after the snapshot"}]}),
                            (deleted, "Delete", {})]:
        w = where[uid]
        target = {"patientLabel": w["patientLabel"], "studyLabel": w["studyLabel"], "seriesLabel": w["seriesLabel"], "instanceId": uid}
        correct(cfg, what, target, **more)

    again = api(cfg, "DatasetService/GetDataset", {"tenant": tenant, "id": snap["id"]})["dataset"]
    expect("the snapshot is unchanged after an edit and a delete", again == snap and members_of(cfg, snap["id"]) == members)
    now = resolved(cfg, snap["id"])
    states = {u: m["state"].rsplit("_", 1)[1] for u, m in now.items()}
    expect("the edited member is superseded, the deleted one withdrawn, the rest current: %r" % states,
           states == {u: {edited: "SUPERSEDED", deleted: "WITHDRAWN"}.get(u, "CURRENT") for u in want})
    expect("the superseded member names the revision served now", now[edited].get("currentRevision", 0) > now[edited]["member"]["revision"])

    package, root, files = export(cfg, work, "after", snap["id"])
    code, out = run([sys.executable, "-m", "bagit", "--validate", root])
    expect("bagit.py --validate: %s" % out, code == 0)
    expect("the bag's %d files are the current members with the snapshot's SHA-256" % len(files),
           {u: sha_file(p) for u, p in files.items()} == {u: sums[u][0] for u in rest})
    expect("the bag holds the whole snapshot's list", one_named(root, "dataset-members.txt") == lines)
    left = package.get("leftOut", [])
    expect("the package counts what it lacks for each reason: %r" % left, len(left) == 2 and all(x["reason"].startswith("1 instance(s): ") for x in left))
    said = one_named(root, "left-out.txt").decode()
    expect("the bag names what it lacks and why: %r" % said, all(any(uid in line and why in line for line in said.splitlines()) for uid, why in ((edited, "replaced since"), (deleted, "deleted since"))))

    api(cfg, "DatasetService/DeleteDataset", {"tenant": tenant, "id": snap["id"]})
    listing = api(cfg, "DatasetService/ListDatasets", {"tenant": tenant}).get("datasets", [])
    expect("the deleted snapshot is gone", snap["id"] not in [d["id"] for d in listing])
    kept = api(cfg, "CorrectionService/ResolveInstances", {"tenant": tenant, "members": [r for r in refs if r["instanceId"] in rest]})["instances"]
    expect("its instances are still served", all(k["sha256"] == sums[k["member"]["instanceId"]][0] for k in kept))


def main(argv):
    with open(argv[0], encoding="utf-8") as f:
        cfg = json.load(f)
    problems, made = [], []

    def expect(what, cond):
        made.append(what)
        if not cond:
            problems.append(what)

    work = tempfile.mkdtemp(prefix="nopacs-snapshot-")
    try:
        check(cfg, work, expect)
    finally:
        shutil.rmtree(work, ignore_errors=True)
    for p in problems:
        print("not so: " + p)
    print("dataset snapshots checked with curl, shasum, tar, bagit.py and dcmdump: %d checks, %d differences" % (len(made), len(problems)))
    return 1 if problems else 0
