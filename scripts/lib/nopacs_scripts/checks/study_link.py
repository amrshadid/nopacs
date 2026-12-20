# SPDX-License-Identifier: Apache-2.0
"""Check nopacs' study links with tools that are not nopacs: curl,
dicomweb-client and pydicom.

Input: the path of a JSON file
  {"base": <the server's URL, http://host:port>,
   "tenant": <the tenant's name>,
   "key": <a key with the reader role on the tenant>,
   "origin": <a web origin the server lists in api.cors-origins>,
   "study": <the Study Instance UID the links open>,
   "originals": [<path of each file of that study, as it was sent>, ...],
   "other": <the Study Instance UID of another study of the tenant>,
   "other_file": <path of that study's one file>}

It makes links with the API (curl, JSON) and uses each one in its two forms:
the DICOMweb root whose path holds the token, with no header, and the
tenant's own root with the token as Authorization: Bearer (RFC 6750 2.1).
For each form it checks

  * dicomweb-client reads the study: searches at the three levels, the
    metadata (PS3.18 10.4.1.1.2), every instance, a frame and a rendered
    picture; pydicom finds in each instance the pixels that were sent;
  * every BulkDataURI and Retrieve URL of an answer stays under the root that
    was asked, and the bulk data each names is served there;
  * the list of studies holds the one study, whatever the query asks;
  * every read of the other study answers exactly, status and body, as the
    same read of a study that does not exist;
  * STOW-RS and the API's methods are refused;
  * a page of the listed origin is allowed, and its preflight (OPTIONS)
    answered; a page of another origin is not;
  * a forged token, an expired one and a revoked one are refused with the
    same status and body.

Exit status 0 when everything agrees; the differences are printed otherwise.
"""
import io
import json
import os
import subprocess
import time

import pydicom
from dicomweb_client.api import DICOMwebClient

CURL = os.environ.get("CURL", "curl")
MISSING = "2.25.329800735698586629295641978511506172918"


class Check:
    """What was compared and what differed."""

    def __init__(self):
        self.made, self.problems = 0, []

    def expect(self, what, cond):
        self.made += 1
        if not cond:
            self.problems.append(what)
        return bool(cond)


def curl(url, *args):
    """One request with curl; returns (status, headers by lower-case name,
    body). The request id, which differs between any two answers, is taken
    out of both."""
    out = subprocess.run([CURL, "-sS", "-i", "--path-as-is", "--max-time", "60", *args, url], capture_output=True, check=False)
    if out.returncode != 0:
        raise RuntimeError("curl: exit %d: %s" % (out.returncode, out.stderr.decode("utf-8", "replace").strip()))
    head, _, body = out.stdout.partition(b"\r\n\r\n")
    lines = head.decode("latin-1").split("\r\n")
    headers = {k.strip().lower(): v.strip() for k, _, v in (line.partition(":") for line in lines[1:])}
    request_id = headers.pop("nopacs-request-id", "")
    headers.pop("date", None)
    if request_id:
        body = body.replace(request_id.encode(), b"<id>")
    return int(lines[0].split()[1]), headers, body


def api(cfg, procedure, body):
    """Call a procedure of the API with the key and return the decoded JSON."""
    status, _, text = curl(cfg["base"] + "/nopacs.v1." + procedure, "-X", "POST", "-H", "Content-Type: application/json",
                           "-H", "Authorization: Bearer " + cfg["key"], "-d", json.dumps(body))
    if status != 200:
        raise RuntimeError("%s: %d %s" % (procedure, status, text))
    return json.loads(text)


def make(cfg, lifetime="3600s"):
    return api(cfg, "StudyLinkService/CreateStudyLink", {"tenant": cfg["tenant"], "studyUid": cfg["study"], "lifetime": lifetime})


def forms(cfg, made):
    """The two ways to use a link: (name, root, headers)."""
    return [("the link's own root", cfg["base"] + made["linkPath"], {}),
            ("the tenant's root with the token", cfg["base"] + made["tenantPath"], {"Authorization": "Bearer " + made["token"]})]


def header_args(headers):
    return [a for k, v in headers.items() for a in ("-H", "%s: %s" % (k, v))]


def uris(node):
    """Every BulkDataURI and Retrieve URL (0008,1190) of a DICOM JSON answer."""
    if isinstance(node, dict):
        for k, v in node.items():
            if k == "BulkDataURI":
                yield v
            elif k == "00081190":
                yield from v.get("Value", [])
            else:
                yield from uris(v)
    elif isinstance(node, list):
        for v in node:
            yield from uris(v)


def check_reads(cfg, c, name, root, headers, sent):
    """dicomweb-client reads the study under one form, pydicom its pixels."""
    client = DICOMwebClient(root, headers=headers or None)
    study = cfg["study"]
    for what, filters in [("no filter", None), ("a patient's name", {"PatientName": "*"}), ("the other study asked", {"StudyInstanceUID": cfg["other"]})]:
        got = [s["0020000D"]["Value"][0] for s in client.search_for_studies(search_filters=filters)]
        want = [] if filters and "StudyInstanceUID" in filters else [study]
        c.expect("%s: studies with %s: %s" % (name, what, got), got == want)
    series = client.search_for_series()
    c.expect("%s: series of another study are listed" % name, series and all(s["0020000D"]["Value"] == [study] for s in series))
    found = client.search_for_instances()
    c.expect("%s: %d instances are listed, %d were sent" % (name, len(found), len(sent)), {i["00080018"]["Value"][0] for i in found} == set(sent))

    meta = client.retrieve_study_metadata(study)
    c.expect("%s: the metadata has %d instances" % (name, len(meta)), {m["00080018"]["Value"][0] for m in meta} == set(sent))
    # By curl: dicomweb-client sends a Host header without the port, against
    # RFC 9110 7.2, and a server builds its absolute URLs from that header.
    told = []
    for path in ("/studies/" + study + "/metadata", "/studies", "/series", "/instances"):
        status, _, raw = curl(root + path, "-H", "Accept: application/dicom+json", *header_args(headers))
        c.expect("%s: %s by curl: %d" % (name, path, status), status == 200)
        told += uris(json.loads(raw))
    c.expect("%s: the answers name no URL; nothing was compared" % name, told)
    outside = [u for u in told if not u.startswith(root + "/")]
    c.expect("%s: %d of %d URLs leave the root asked, such as %s" % (name, len(outside), len(told), outside[:1]), not outside)
    bulk = [u for u in told if "/bulkdata" in u or "/frames" in u][:3]
    c.expect("%s: the metadata names no bulk data" % name, bulk)
    for u in bulk:
        status, _, body = curl(u, *header_args(headers))
        c.expect("%s: bulk data: %d, %d bytes" % (name, status, len(body)), status == 200 and body)

    whole = {str(ds.SOPInstanceUID): ds for ds in client.retrieve_study(study)}
    c.expect("%s: the whole study has %d instances" % (name, len(whole)), set(whole) == set(sent))
    for uid, ds in whole.items():
        c.expect("%s: the pixels of an instance are not those sent" % name, ds.PixelData == sent[uid].PixelData)
    one = found[0]
    at = (study, one["0020000E"]["Value"][0], one["00080018"]["Value"][0])
    ds = client.retrieve_instance(*at)
    c.expect("%s: one instance's pixels" % name, ds.PixelData == sent[at[2]].PixelData)
    frame = client.retrieve_instance_frames(*at, frame_numbers=[1])
    c.expect("%s: a frame is not the pixels sent" % name, frame[0] == sent[at[2]].PixelData)
    picture = client.retrieve_instance_rendered(*at, media_types=("image/png",))
    c.expect("%s: the rendered picture is no PNG" % name, picture.startswith(b"\x89PNG"))
    return len(told), len(bulk)


def check_other(cfg, c, name, root, headers, other):
    """Each read of the other study is answered as one of a study not held."""
    tail = "/series/%s/instances/%s" % (other.SeriesInstanceUID, other.SOPInstanceUID)
    series = "/series/%s" % other.SeriesInstanceUID
    for path in ["/studies/%s", "/studies/%s/metadata", "/studies/%s/series", "/studies/%s/instances", "/studies/%s/rendered",
                 "/studies/%s/thumbnail", "/studies/%s" + series, "/studies/%s" + series + "/metadata", "/studies/%s" + series + "/instances",
                 "/studies/%s" + tail, "/studies/%s" + tail + "/metadata", "/studies/%s" + tail + "/frames/1",
                 "/studies/%s" + tail + "/rendered", "/studies?StudyInstanceUID=%s", "/series?StudyInstanceUID=%s", "/instances?StudyInstanceUID=%s"]:
        there, absent = [curl(root + path % uid, *header_args(headers)) for uid in (cfg["other"], MISSING)]
        there, absent = [(s, h, b.replace(uid.encode(), b"<study>")) for (s, h, b), uid in ((there, cfg["other"]), (absent, MISSING))]
        c.expect("%s: %s of the other study: %d %r, of one not held: %d %r" % (name, path, there[0], there[2][:120], absent[0], absent[2][:120]),
                 there == absent and (there[0] == 404 or (there[0] == 200 and there[2].strip() == b"[]")))
    # The study named is the link's own, the instance is the other's.
    status, _, _ = curl(root + "/studies/" + cfg["study"] + tail, *header_args(headers))
    c.expect("%s: the other study's instance under the link's study: %d" % (name, status), status == 404)


def check_refused(cfg, c, name, root, headers, part):
    """No store and no method of the API."""
    for under in ("/studies", "/studies/" + cfg["study"]):
        status, _, _ = curl(root + under, "-X", "POST", "-H", 'Content-Type: multipart/related; type="application/dicom"; boundary=b',
                            "--data-binary", "@-" if part is None else "@" + part, *header_args(headers))
        c.expect("%s: a store is answered %d" % (name, status), 400 <= status < 500)


def check_origins(cfg, c, name, root, headers):
    """Fetch's CORS protocol: only the listed origin, with its preflight."""
    url = root + "/studies"
    for origin, listed in ((cfg["origin"], True), ("https://elsewhere.example", False)):
        _, h, _ = curl(url, "-H", "Origin: " + origin, *header_args(headers))
        c.expect("%s: a page of %s: allowed origin %r" % (name, origin, h.get("access-control-allow-origin")),
                 (h.get("access-control-allow-origin") == origin) == listed)
        # A preflight carries no Authorization (Fetch, CORS-preflight fetch).
        status, h, _ = curl(url, "-X", "OPTIONS", "-H", "Origin: " + origin, "-H", "Access-Control-Request-Method: GET",
                            "-H", "Access-Control-Request-Headers: authorization")
        c.expect("%s: a preflight of %s: %d, allowed origin %r" % (name, origin, status, h.get("access-control-allow-origin")),
                 (status in (200, 204) and h.get("access-control-allow-origin") == origin) == listed)


def wait_expired(cfg, made):
    """Waits until the API says the link has expired."""
    deadline = time.time() + 120
    while time.time() < deadline:
        link = api(cfg, "StudyLinkService/GetStudyLink", {"tenant": cfg["tenant"], "id": made["link"]["id"]})["link"]
        if link["state"] == "STUDY_LINK_STATE_EXPIRED":
            return
        time.sleep(1)
    raise RuntimeError("the link of one minute did not expire within two")


def check_ended(cfg, c, short, revoked):
    """Forged, expired and revoked are one answer, in each form."""
    forged = dict(revoked, token="nopacslink_" + "A" * 43)
    forged["linkPath"] = revoked["linkPath"].replace(revoked["token"], forged["token"])
    for path in ("/studies", "/studies/" + cfg["study"] + "/metadata"):
        for i in range(2):
            answers = []
            for made in (forged, short, revoked):
                name, root, headers = forms(cfg, made)[i]
                answers.append(curl(root + path, *header_args(headers)))
            c.expect("%s: forged, expired and revoked are answered %s" % (name, [(a[0], a[2][:100]) for a in answers]),
                     answers[0][0] == 401 and answers[0] == answers[1] == answers[2])


def main(argv):
    with open(argv[0], encoding="utf-8") as f:
        cfg = json.load(f)
    sent = {str(ds.SOPInstanceUID): ds for ds in map(pydicom.dcmread, cfg["originals"])}
    other = pydicom.dcmread(cfg["other_file"])
    part = os.path.join(os.path.dirname(argv[0]), "store.body")
    with open(part, "wb") as f, io.BytesIO() as b:
        pydicom.dcmwrite(b, other)
        f.write(b"--b\r\nContent-Type: application/dicom\r\n\r\n" + b.getvalue() + b"\r\n--b--\r\n")

    c = Check()
    live, short, revoked = make(cfg), make(cfg, "60s"), make(cfg)
    api(cfg, "StudyLinkService/RevokeStudyLink", {"tenant": cfg["tenant"], "id": revoked["link"]["id"]})
    for name, root, headers in forms(cfg, live):
        urls, bulk = check_reads(cfg, c, name, root, headers, sent)
        check_other(cfg, c, name, root, headers, other)
        check_refused(cfg, c, name, root, headers, part)
        check_origins(cfg, c, name, root, headers)
        print("%s: %d instances read by dicomweb-client with the pixels sent; %d URLs under the root, %d bulk data read" % (name, len(sent), urls, bulk))
    for procedure in ("CatalogService/ListStudies", "StudyLinkService/CreateStudyLink", "DownloadService/CreatePackage"):
        status, _, _ = curl(cfg["base"] + "/nopacs.v1." + procedure, "-X", "POST", "-H", "Content-Type: application/json",
                            "-H", "Authorization: Bearer " + live["token"], "-d", json.dumps({"tenant": cfg["tenant"]}))
        c.expect("%s with a link's token: %d" % (procedure, status), status == 401)
    wait_expired(cfg, short)
    check_ended(cfg, c, short, revoked)
    for p in c.problems:
        print(p)
    print("study links checked with curl, dicomweb-client and pydicom: %d comparisons, %d differences" % (c.made, len(c.problems)))
    return 1 if c.problems else 0
