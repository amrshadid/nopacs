# SPDX-License-Identifier: Apache-2.0
"""Check NoPACs' download packages with tools that are not NoPACs: curl, tar,
unzip, shasum, bagit.py and dcmtk's dcmdump (and pydicom's FileSet when it is installed).

Input: the path of a JSON file
  {"base": <the server's URL, http://host:port>,
   "tenant": <the tenant's name>,
   "key": <a key with the reader role on the tenant>,
   "originals": [<path of each file the tenant was sent>, ...],
   "dcmdump": <path of dcmtk's dcmdump>}

Each member of a package must be one of the files the tenant was sent, by its
SOP Instance UID. For a tar of the plain
layout, a ZIP of the plain layout and a tar bag, the check

  * makes the package with the API (curl, JSON) and fetches its one part
    with curl, a plain GET with no key: 200, Content-Length the archive's
    planned length, a strong ETag, Content-Disposition attachment and
    Cache-Control private, no-store;
  * fetches it again cut short and resumed by curl itself (curl -C -): the
    file curl completes has the SHA-256 of the whole one;
  * extracts it with tar or unzip (unzip -t first, which checks every CRC-32
    of the ZIP) and verifies the plain layouts with `shasum -a 256 -c
    manifest-sha256.txt` and the bag with `python -m bagit --validate` (never
    --fast, which would not read the payload);
  * for a file-set, reads the DICOMDIR with dcmdump and checks that every
    member has a record with its Referenced File ID and SOP Instance UID,
    and, with the metadata table, that it has a row for each member;
  * finds every original among the extracted members by the SOP Instance UID
    dcmdump reads from it;

then it revokes a package and expects 410 with the reason; expects 404 for a
token that names nothing; and expects 401 for a link that also carries an
Authorization header or a link parameter.

Exit status 0 when everything agrees; the differences are printed otherwise.
"""
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile

CURL = os.environ.get("CURL", "curl")


def sha_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()


def run(cmd, cwd=None):
    out = subprocess.run(cmd, capture_output=True, text=True, check=False, cwd=cwd)
    return out.returncode, (out.stdout + out.stderr).strip()


def api(cfg, procedure, body):
    """Call a procedure of the API with curl and return the decoded JSON."""
    cmd = [CURL, "-sS", "-X", "POST", "-H", "Content-Type: application/json", "-H", "Authorization: Bearer " + cfg["key"],
           "-d", json.dumps(body), "-w", "\n%{http_code}", cfg["base"] + "/nopacs.v1." + procedure]
    out = subprocess.run(cmd, capture_output=True, text=True, check=False)
    text, _, status = out.stdout.rpartition("\n")
    if out.returncode != 0 or status != "200":
        raise RuntimeError("%s: curl exit %d, status %s: %s %s" % (procedure, out.returncode, status, text, out.stderr))
    return json.loads(text)


def fetch(cfg, work, name, path, *args):
    """GET a link with curl, no key; returns (status, headers by lower-case name, file path)."""
    hdr, body = os.path.join(work, name + ".hdr"), os.path.join(work, name)
    cmd = [CURL, "-sS", "-D", hdr, "-o", body, "-w", "%{http_code}", *args, cfg["base"] + path]
    out = subprocess.run(cmd, capture_output=True, text=True, check=False)
    if out.returncode != 0:
        raise RuntimeError("curl %s: exit %d: %s" % (" ".join(args), out.returncode, out.stderr.strip()))
    fields = {}
    with open(hdr, encoding="latin-1") as f:
        for line in f:
            if ":" in line:
                k, v = line.split(":", 1)
                fields[k.strip().lower()] = v.strip()
    return int(out.stdout.strip() or 0), fields, body


def check_shape(cfg, work, problems, label, fmt, layout, template="", metadata=""):
    """Make, fetch, resume, extract and verify one package."""

    def expect(what, cond):
        if not cond:
            problems.append("%s: %s" % (label, what))
        return cond

    made = api(cfg, "DownloadService/CreatePackage", {"tenant": cfg["tenant"], "references": cfg["references"], "format": fmt,
                                                      "layout": layout, "pathTemplate": template, "description": label,
                                                      "metadata": metadata or "PACKAGE_METADATA_NONE"})
    part = made["parts"][0]
    path, planned = part["url"], int(part["archiveBytes"])
    # A package link's token names its kind, then holds 43 characters.
    expect("the token is nopacspkg_ and 43 characters of base64url, not one of %d characters" % len(made["token"]),
           re.fullmatch(r"nopacspkg_[A-Za-z0-9_-]{43}", made["token"]) is not None)

    status, h, whole = fetch(cfg, work, label + ".whole", path)
    size = os.path.getsize(whole)
    expect("whole: status %d" % status, status == 200)
    expect("whole: %d bytes, the plan said %d, Content-Length %s" % (size, planned, h.get("content-length")),
           size == planned and h.get("content-length") == str(planned))
    etag = h.get("etag", "")
    expect("whole: ETag %r is not a strong tag" % etag, etag.startswith('"') and etag.endswith('"'))
    ext = "zip" if fmt == "PACKAGE_FORMAT_ZIP" else "tar"
    expect("whole: Content-Disposition %r" % h.get("content-disposition"),
           h.get("content-disposition", "").startswith('attachment; filename="%s-part-1.%s"' % (made["package"]["id"], ext)))
    expect("whole: Cache-Control %r" % h.get("cache-control"), h.get("cache-control") == "private, no-store")
    expect("whole: Accept-Ranges %r" % h.get("accept-ranges"), h.get("accept-ranges") == "bytes")

    # A download cut short and resumed by curl itself, which asks for the
    # rest with Range and trusts the length it finds (curl -C -).
    cut = os.path.join(work, label + ".cut")
    with open(whole, "rb") as src, open(cut, "wb") as dst:
        dst.write(src.read(size // 2 + 1))
    code, out = run([CURL, "-sS", "-C", "-", "-o", cut, cfg["base"] + path])
    expect("curl -C -: exit %d %s, SHA-256 differs from the whole's" % (code, out), code == 0 and sha_file(cut) == sha_file(whole))

    # A range with another tag is answered whole, never a piece of another file.
    status, h2, body = fetch(cfg, work, label + ".iffail", path, "-H", "Range: bytes=10-99", "-H", 'If-Range: "0000"')
    expect("If-Range with another tag: %d" % status, status == 200 and os.path.getsize(body) == size)
    status, _, body = fetch(cfg, work, label + ".part", path, "-H", "Range: bytes=10-99", "-H", "If-Range: " + etag)
    expect("a range: %d" % status, status == 206 and os.path.getsize(body) == 90)

    dest = os.path.join(work, label + ".out")
    os.makedirs(dest)
    if ext == "zip":
        code, out = run(["unzip", "-tq", whole])
        expect("unzip -t: %s" % out, code == 0 and "No errors" in out)
        code, out = run(["unzip", "-q", whole, "-d", dest])
    else:
        code, out = run(["tar", "-xf", whole, "-C", dest])
    if not expect("extracting: %s" % out, code == 0):
        return made
    roots = os.listdir(dest)
    expect("one folder named for the package: %r" % roots, roots == [made["package"]["id"]])
    root = os.path.join(dest, made["package"]["id"])

    if layout == "PACKAGE_LAYOUT_BAGIT":
        code, out = run([sys.executable, "-m", "bagit", "--validate", root])
        expect("bagit.py --validate: %s" % out, code == 0)
        payload = os.path.join(root, "data")
    else:
        code, out = run(["shasum", "-a", "256", "-c", "manifest-sha256.txt"], cwd=root)
        expect("shasum -c: %s" % out, code == 0 and "FAILED" not in out)
        payload = root

    # The archive keeps what it was sent as a file of its own (its file meta
    # information is rewritten), so the members are matched to the originals
    # by the SOP Instance UID dcmdump reads, not by their bytes: the bytes
    # are held to the manifest, which shasum and bagit.py verified above.
    def uid_of(path):
        code, out = run([cfg["dcmdump"], "+P", "SOPInstanceUID", path])
        if code != 0 or "[" not in out:
            expect("dcmdump of %s: %s" % (os.path.basename(path), out[:120]), False)
            return None
        return out.split("[", 1)[1].split("]", 1)[0]

    found = []
    for base, _, names in os.walk(payload):
        for n in names:
            # A file-set's instances have no extension (PS3.10 8.2).
            if n.endswith(".dcm") or (layout == "PACKAGE_LAYOUT_MEDIA" and os.path.relpath(base, root).startswith("DICOM")):
                found.append(uid_of(os.path.join(base, n)))
    if layout == "PACKAGE_LAYOUT_MEDIA":
        check_dicomdir(cfg, root, expect, uid_of)
    if metadata:
        check_table(root, metadata, len(found), expect)
    want = [uid_of(p) for p in cfg["originals"]]
    expect("the %d members have the SOP Instance UIDs of the %d originals: missing %d, extra %d" % (
        len(found), len(want), len(set(want) - set(found)), len(set(found) - set(want))),
        sorted(found, key=str) == sorted(want, key=str) and None not in found)
    return made


def check_dicomdir(cfg, root, expect, uid_of):
    """Read the DICOMDIR with dcmdump: every member is named by a record with
    its Referenced File ID and its SOP Instance UID (PS3.3 F.5)."""
    code, out = run([cfg["dcmdump"], os.path.join(root, "DICOMDIR")])
    if not expect("dcmdump of the DICOMDIR: %s" % out[:120], code == 0):
        return
    ids, uids = [], []
    for line in out.splitlines():
        if "(0004,1500)" in line and "[" in line:  # Referenced File ID
            ids.append(line.split("[", 1)[1].split("]", 1)[0].replace("\\", "/"))
        if "(0004,1511)" in line and "[" in line:  # Referenced SOP Instance UID in File
            uids.append(line.split("[", 1)[1].split("]", 1)[0])
    members = {}
    for base, _, names in os.walk(os.path.join(root, "DICOM")):
        for n in names:
            path = os.path.join(base, n)
            members[os.path.relpath(path, root).replace(os.sep, "/")] = uid_of(path)
    expect("the DICOMDIR names %d files, the file-set holds %d" % (len(ids), len(members)), sorted(ids) == sorted(members))
    expect("each record's SOP Instance UID is its file's", all(members.get(i) == u for i, u in zip(ids, uids)) and len(ids) == len(uids))
    for i in ids:
        parts = i.split("/")
        expect("File ID %r: 5 components of at most 8 characters of A-Z, 0-9 and _ (PS3.10 8.2)" % i,
               len(parts) == 5 and all(len(c) <= 8 and c.replace("_", "").isalnum() and c == c.upper() for c in parts))
    try:
        import pydicom
        from pydicom.fileset import FileSet
        fs = FileSet(pydicom.dcmread(os.path.join(root, "DICOMDIR")))
        got = sorted(str(inst.SOPInstanceUID) for inst in fs)
        expect("pydicom's FileSet walks %d instances, not the file-set's %d" % (len(got), len(members)),
               got == sorted(u for u in members.values() if u))
    except ImportError:
        pass


def check_table(root, metadata, count, expect):
    """Read the metadata table as the format's own readers do."""
    if metadata == "PACKAGE_METADATA_CSV":
        import csv
        with open(os.path.join(root, "metadata.csv"), newline="", encoding="utf-8") as f:
            rows = list(csv.reader(f))
        expect("metadata.csv: %d rows for %d files" % (len(rows) - 1, count), len(rows) - 1 == count and "path" in rows[0])
    else:
        with open(os.path.join(root, "metadata.jsonl"), encoding="utf-8") as f:
            rows = [json.loads(line) for line in f if line.strip()]
        expect("metadata.jsonl: %d rows for %d files" % (len(rows) - 1, count), len(rows) - 1 == count and rows[-1].get("_end") is True)


def main(argv):
    with open(argv[0], encoding="utf-8") as f:
        cfg = json.load(f)
    problems = []
    work = tempfile.mkdtemp(prefix="nopacs-package-")
    try:
        made = check_shape(cfg, work, problems, "tar-plain", "PACKAGE_FORMAT_TAR", "PACKAGE_LAYOUT_PLAIN")
        check_shape(cfg, work, problems, "zip-plain", "PACKAGE_FORMAT_ZIP", "PACKAGE_LAYOUT_PLAIN", "{series}/{instance}.dcm")
        check_shape(cfg, work, problems, "tar-bagit", "PACKAGE_FORMAT_TAR", "PACKAGE_LAYOUT_BAGIT", metadata="PACKAGE_METADATA_JSONL")
        check_shape(cfg, work, problems, "tar-media", "PACKAGE_FORMAT_TAR", "PACKAGE_LAYOUT_MEDIA", metadata="PACKAGE_METADATA_CSV")
        check_shape(cfg, work, problems, "zip-media", "PACKAGE_FORMAT_ZIP", "PACKAGE_LAYOUT_MEDIA")

        url = made["parts"][0]["url"]
        status, h, _ = fetch(cfg, work, "ended.before", url, "-H", "Range: bytes=0-9")
        if status != 206:
            problems.append("before the revoke a range answers %d" % status)
        api(cfg, "DownloadService/RevokePackage", {"tenant": cfg["tenant"], "id": made["package"]["id"]})
        status, h, body = fetch(cfg, work, "ended.after", url, "-H", "Range: bytes=0-9")
        with open(body, encoding="utf-8", errors="replace") as f:
            text = f.read()
        if status != 410 or "revoked" not in text:
            problems.append("a range after the revoke: %d %r, want 410 saying it was revoked" % (status, text[:80]))
        status, _, _ = fetch(cfg, work, "ended.head", url, "-I")
        if status != 410:
            problems.append("HEAD after the revoke: %d, want 410" % status)

        token = made["token"]
        status, _, _ = fetch(cfg, work, "unknown", "/packages/%s/%s/1" % (cfg["tenant"], "A" * 43))
        if status != 404:
            problems.append("a token that names nothing: %d, want 404" % status)
        live = api(cfg, "DownloadService/CreatePackage", {"tenant": cfg["tenant"], "references": cfg["references"]})
        lp = live["parts"][0]["url"]
        for what, args, path in [("an Authorization header", ["-H", "Authorization: Bearer " + cfg["key"]], lp),
                                 ("a link parameter", [], lp + "?link=x")]:
            status, _, _ = fetch(cfg, work, "refused", path, *args)
            if status != 401:
                problems.append("a package link with %s: %d, want 401" % (what, status))
        del token
    finally:
        shutil.rmtree(work, ignore_errors=True)
    for p in problems:
        print(p)
    print("download packages checked with curl, tar, unzip, shasum, bagit.py and dcmdump: %d differences" % len(problems))
    return 1 if problems else 0
