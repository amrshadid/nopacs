# SPDX-License-Identifier: Apache-2.0
"""The checks of the download-packages proof: each makes packages with the API
and holds what curl fetched to tools that are not nopacs."""

import json
import os
import shutil
import subprocess
import time
import zipfile

from pydicom import dcmread

from nopacs_scripts.sections.downloads_host import sha256_of

EXPIRY_SECONDS = 60  # the shortest lifetime a package may have


def run(cmd, cwd=None):
    """Runs a tool and returns (exit status, its output)."""
    out = subprocess.run(cmd, capture_output=True, text=True, cwd=cwd, timeout=300)
    return out.returncode, (out.stdout + out.stderr).strip()


def tar_readers():
    """The tar programs found, one for each implementation: [(label, path)], and the label of the one missing, if any.

    The label is the first line of the program's --version, so the system's
    tar and a second copy of the same bsdtar are one reader."""
    found, seen = [], set()
    for name in ("tar", "bsdtar", "gtar"):
        path = shutil.which(name)
        if not path:
            continue
        code, out = run([path, "--version"])
        line = out.splitlines()[0] if out else name
        kind = "GNU tar" if "GNU tar" in line else "bsdtar" if "bsdtar" in line else line
        if code == 0 and kind not in seen:
            seen.add(kind)
            found.append((line, path))
    return found, [k for k in ("GNU tar", "bsdtar") if not any(k in label for label, _ in found)]


def sum_check(folder):
    """sha256sum -c (or shasum -a 256 -c) on a package's manifest: (ok, output)."""
    tool = [shutil.which("sha256sum")] if shutil.which("sha256sum") else ["shasum", "-a", "256"]
    code, out = run([*tool, "-c", "manifest-sha256.txt"], cwd=folder)
    return code == 0 and "FAILED" not in out, out


def members_of(folder):
    """The (SOP Instance UID, Modality) of every .dcm under a folder, read by pydicom."""
    found = []
    for base, _, names in os.walk(folder):
        for n in sorted(names):
            if n.endswith(".dcm"):
                ds = dcmread(os.path.join(base, n), stop_before_pixels=True)
                found.append((str(ds.SOPInstanceUID), str(ds.Modality)))
    return sorted(found)


def package(p, name, body, key=None):
    """Makes a package; returns (the answer, the link of its first part)."""
    made = p.make(dict(body, description=name), key)
    return made, made["parts"][0]["url"]


def whole_and_resumed(p, name, url, made):
    """Fetches a link whole, then cut half-way and resumed with curl -C -; returns the whole file's path.

    Checks the headers (status, planned length, a strong ETag, attachment,
    private no-store) and that the resumed file has the whole one's SHA-256."""
    status, h, whole = p.fetch(url, name)
    size = os.path.getsize(whole)
    planned = int(made["parts"][0]["archiveBytes"])
    ok = status == 200 and size == planned and h.get("content-length") == str(planned) and h.get("etag", "").startswith('"') \
        and h.get("content-disposition", "").startswith("attachment") and h.get("cache-control") == "private, no-store"
    p.result("%s: one link, no key, whole: 200 with the planned %d bytes, a strong ETag, attachment, private no-store" % (name, planned), ok,
             "status %d, %d bytes, etag %s" % (status, size, h.get("etag")), [str(h)])
    cut = os.path.join(os.path.dirname(whole), os.path.basename(whole) + ".cut")
    with open(whole, "rb") as src, open(cut, "wb") as dst:
        dst.write(src.read(size // 2 + 1))
    code, out = run(["curl", "-sS", "-C", "-", "-o", cut, p.base + url])
    p.result("%s: cut at %d bytes and resumed with curl -C -, the SHA-256 equals the whole's" % (name, size // 2 + 1),
             code == 0 and sha256_of(cut) == sha256_of(whole), "curl exit %d; %s" % (code, sha256_of(cut)[:16]), [out])
    return whole


def extract_and_check(p, name, whole, made, want, layout="plain", fmt="tar"):
    """Extracts with every reader found, checks the manifest and the members; returns the folder of the last extraction."""
    pkg = made["package"]["id"]
    folder = None
    readers = tar_readers()[0] if fmt == "tar" else [("unzip", shutil.which("unzip"))]
    for label, tool in readers:
        dest = p.empty_dir("%s-%s" % (name, label.split()[0].lower()))
        code, out = run([tool, "-xf", whole, "-C", dest]) if fmt == "tar" else run([tool, "-q", whole, "-d", dest])
        folder = os.path.join(dest, pkg)
        ok = code == 0 and os.listdir(dest) == [pkg]
        if layout == "bagit" and ok:
            code, out = run([p.args.python, "-I", "-m", "bagit", "--validate", folder])
            what = "bagit.py --validate (never --fast)"
            ok = code == 0
            payload = os.path.join(folder, "data")
        elif ok:
            ok, out = sum_check(folder)
            what = "sha256sum -c manifest-sha256.txt"
            payload = folder
        found = members_of(payload) if ok else []
        good = ok and (found == want if isinstance(want, list) else (len(found) == want[0] and all(m == want[1] for _, m in found)))
        p.result("%s: read by %s, %s, and the members are what was asked for" % (name, label, what), good,
                 "%d members read by pydicom" % len(found), [out, str(found)])
    return folder


def cases(p):
    """A series, a study and a search result, each by one link, in both layouts."""
    uid = {k: v for k, v in p.originals.items()}
    mr = sorted(k for k, v in uid.items() if v[1] == "MR")
    runs = [
        ("series", {"references": ["stuA/stuA/a-ct"]}, sorted([uid["a-ct"]])),
        ("study", {"references": ["stuB/stuB"]}, sorted(uid[k] for k in ("b-mr1", "b-mr2", "b-ot"))),
        ("search", {"search": 'Modality == "MR"'}, (len(mr), "MR")),
    ]
    for name, body, want in runs:
        for layout in ("plain", "bagit"):
            label = "%s %s" % (name, layout)
            made, url = package(p, label, dict(body, tenant="lab", layout="PACKAGE_LAYOUT_" + layout.upper()))
            whole = whole_and_resumed(p, label, url, made)
            extract_and_check(p, label, whole, made, want, layout)
            if layout == "plain":
                p.kept[name] = (url, sha256_of(whole))
    # The same package: the bytes on a second request, then after the server was stopped and started again.
    for name, (url, digest) in p.kept.items():
        again = p.fetch(url, name + "-again")[2]
        p.result("%s: the same bytes on a second request" % name, sha256_of(again) == digest, sha256_of(again)[:16])
    p.restart()
    for name, (url, digest) in p.kept.items():
        status, _, after = p.fetch(url, name + "-restarted")
        p.result("%s: the same bytes, and the same link, after the server was stopped and started again" % name,
                 status == 200 and sha256_of(after) == digest, "status %d, %s" % (status, sha256_of(after)[:16]))


def zip_case(p):
    """A ZIP of stored files, read by unzip, Python's zipfile and 7-Zip when installed."""
    want = sorted(p.originals[k] for k in ("a-ct", "a-mr"))
    made, url = package(p, "zip", {"tenant": "lab", "references": ["stuA/stuA"], "format": "PACKAGE_FORMAT_ZIP"})
    whole = whole_and_resumed(p, "zip", url, made)
    code, out = run(["unzip", "-tq", whole])
    p.result("zip: unzip -t checks every CRC-32", code == 0 and "No errors detected" in out, out.splitlines()[-1] if out else "")
    extract_and_check(p, "zip", whole, made, want, "plain", "zip")
    with zipfile.ZipFile(whole) as z:
        bad, names = z.testzip(), z.namelist()
        stored = all(i.compress_type == zipfile.ZIP_STORED for i in z.infolist())
    pkg = made["package"]["id"]
    p.result("zip: Python's zipfile tests every member, all stored, one folder named for the package",
             bad is None and stored and all(n.startswith(pkg + "/") for n in names), "%d entries, first bad: %s" % (len(names), bad))
    seven = shutil.which("7zz") or shutil.which("7z")
    if seven:
        code, out = run([seven, "t", whole])
        p.result("zip: 7-Zip tests the archive", code == 0 and "Everything is Ok" in out, out.splitlines()[-1] if out else "")
    else:
        p.skip("zip: read by 7-Zip", "no 7zz or 7z on this machine")


def refusals(p):
    """A revoked package, an expired one, and a purged member."""
    made, url = package(p, "revoked", {"tenant": "lab", "references": ["stuA/stuA/a-mr"]})
    status = p.fetch(url, "before-revoke", "-H", "Range: bytes=0-9")[0]
    code, doc = p.api("DownloadService/RevokePackage", {"tenant": "lab", "id": made["package"]["id"]})
    s2, _, body = p.fetch(url, "after-revoke", "-H", "Range: bytes=0-9")
    text = open(body, encoding="utf-8", errors="replace").read().strip()
    p.result("revoked: a range answers 206 before and 410 after, the body saying why", status == 206 and code == 200 and s2 == 410 and "revoked" in text,
             "%d, revoke %d, then %d %r" % (status, code, s2, text[:70]))

    # The earlier package, made a minute ago for a minute, has ended by now.
    left = p.expiring_at - time.time()
    if left > 0:
        p.note("waiting %.0f s for the package made for one minute to end" % left)
        time.sleep(left + 1)
    s3, _, body = p.fetch(p.expiring_url, "after-expiry", "-H", "Range: bytes=0-9")
    text = open(body, encoding="utf-8", errors="replace").read().strip()
    p.result("expired: a package made for one minute answers 410 once it ended", s3 == 410, "%d %r" % (s3, text[:70]))

    # A member deleted and purged: the package made before answers 410, one made after holds what is left.
    before, url_before = package(p, "before-purge", {"tenant": "lab", "references": ["stuB/stuB"]})
    out = p.mj("correction", "delete", "lab", "stuB/stuB/b-ot", "--reason", "proof of a purge", "--yes")
    cid = out["correction"]["id"]
    p.m("correction", "purge", "lab", cid, "--wait", "--yes")
    s4, _, body = p.fetch(url_before, "after-purge", "-H", "Range: bytes=0-9")
    text = open(body, encoding="utf-8", errors="replace").read().strip()
    p.result("purged: a package one of whose members was deleted and purged answers 410", s4 == 410 and "SOP" not in text, "%d %r" % (s4, text[:70]))
    after, url_after = package(p, "after-purge", {"tenant": "lab", "references": ["stuB/stuB"]})
    whole = p.fetch(url_after, "after-purge-whole")[2]
    want = sorted(p.originals[k] for k in ("b-mr1", "b-mr2"))
    dest = p.empty_dir("after-purge")
    code, out = run(["tar", "-xf", whole, "-C", dest])
    folder = os.path.join(dest, after["package"]["id"])
    ok, _ = sum_check(folder) if code == 0 else (False, out)
    p.result("purged: a package made after holds what is left, no more, and its manifest names only those",
             int(after["package"]["files"]) == 2 and ok and members_of(folder) == want,
             "%s files, manifest lines %d" % (after["package"]["files"], len(open(os.path.join(folder, "manifest-sha256.txt")).read().splitlines())))
    status, doc = p.api("DownloadService/CreatePackage", {"tenant": "lab", "references": ["stuB/stuB/b-ot"]})
    p.result("purged: asking for the purged series by name is refused as not found, not made empty", status == 404, "%s %s" % (status, str(doc)[:90]))


def masked(p):
    """A masked key's package leaves out what was archived as received; a template naming an identifying attribute is refused."""
    anon = p.anon_refs["lab"][0].rsplit("/", 1)[0]
    refs = ["stuA", anon.split("/")[0]]
    # The de-identified study's CT and MR images name no body part, so they may
    # be slices of a head never defaced, whose pixels show the face: a masked
    # key is refused them until the installation's admin allows such images on
    # the tenant. The checks after it are of what was archived as received.
    status, doc = p.api("DownloadService/CreatePackage", {"tenant": "lab", "references": [anon.split("/")[0]]}, p.masked)
    p.result("masked: a de-identified study of CT and MR images that name no body part, never defaced, is refused for the face they can show",
             status == 403 and "can show the face" in str(doc), "%s %s" % (status, str(doc)[:110]))
    p.m("setting", "set", "deface.masked-pictures", "true", "--tenant", "lab")
    made, url = package(p, "masked", {"tenant": "lab", "references": refs}, p.masked)
    pk = made["package"]
    left = pk.get("leftOut", [])
    text = json.dumps(left)
    uids = [u for u, _ in p.originals.values()]
    p.result("masked: the package holds the de-identified study only (2 files) and names what was left out, without an identifier",
             int(pk["files"]) == 2 and len(left) >= 1 and not any(u in text for u in uids) and "as received" in text,
             "%s files; left out %s" % (pk["files"], text[:110]))
    whole = p.fetch(url, "masked-whole")[2]
    dest = p.empty_dir("masked")
    code, out = run(["tar", "-xf", whole, "-C", dest])
    folder = os.path.join(dest, pk["id"])
    ok, _ = sum_check(folder) if code == 0 else (False, out)
    p.result("masked: its archive is checked by sha256sum -c and holds 2 files, none of the as-received study", ok and len(members_of(folder)) == 2,
             "%d members" % len(members_of(folder)) if ok else out)
    status, doc = p.api("DownloadService/CreatePackage", {"tenant": "lab", "references": ["stuA"]}, p.masked)
    p.result("masked: a set that is all archived as received is refused, not made empty", status in (400, 404), "%s %s" % (status, str(doc)[:90]))

    tpl = "{PatientName}/{PatientID}/{instance}.dcm"
    for what, tenant, key, refs in (("a masked key", "lab", p.masked, [anon]), ("a de-identified tenant", "anon", p.reader, [p.anon_refs["anon"][0]]),
                                    ("an unmasked key on a tenant with as-received data", "lab", p.reader, ["stuA"])):
        status, doc = p.api("DownloadService/CreatePackage", {"tenant": tenant, "references": refs, "pathTemplate": tpl}, key)
        code = doc.get("code") if isinstance(doc, dict) else ""
        p.result("template: {PatientName} in a path template is refused for %s" % what, status == 400 and code == "invalid_argument",
                 "%s %s" % (status, str(doc)[:100]))
    status, doc = p.api("DownloadService/CreatePackage", {"tenant": "anon", "references": [p.anon_refs["anon"][0]], "pathTemplate": "{modality}/{series}/{instance}.dcm"})
    p.result("template: a template of archive values only is accepted on the same tenant", status == 200, "%s" % status)


def check(p):
    """Runs every check, in the order the packages must be made."""
    made, url = package(p, "expires", {"tenant": "lab", "references": ["stuA/stuA/a-ct"], "lifetime": "%ds" % EXPIRY_SECONDS})
    p.expiring_url, p.expiring_at = url, time.time() + EXPIRY_SECONDS
    readers, missing = tar_readers()
    p.note("tar readers that ran: %s" % ("; ".join(label.split(" - ")[0] for label, _ in readers) or "none"))
    for kind in missing:
        p.skip("tar read by %s" % kind, "%s is not installed on this machine; the Linux runner has GNU tar and bsdtar" % kind)
    cases(p)
    zip_case(p)
    masked(p)
    p.skip("a member over 4 GiB", "not made on this machine (no heavy tests); internal/pack's tests build ZIP64 and tar members over 4 GiB "
           "as sparse files and unzip and Python's zipfile read them (TestOutsideReadersZip64), and its size arithmetic is tested directly")
    refusals(p)
