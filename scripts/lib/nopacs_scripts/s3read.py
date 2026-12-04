# SPDX-License-Identifier: Apache-2.0
"""Reading a bucket from outside: the few S3 calls the reading proof needs.

Each call is signed here with Signature Version 4 (AWS's published
algorithm, https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_sigv.html)
by hand, so what the proof compares with the server's answers is what the
bucket holds, read by a client that is not the one the server wrote it with.
A bucket is described by the address the repository's S3 tests take,
http://<access key>:<secret>@host:port/<bucket>.
"""

import datetime
import hashlib
import hmac
import http.client
import os
import urllib.parse
import xml.etree.ElementTree as ET

REGION = "us-east-1"
LIST_NS = "{http://s3.amazonaws.com/doc/2006-03-01/}"


def parse(url):
    """The parts of a bucket's address: endpoint, host, port, key, secret and
    bucket name."""
    u = urllib.parse.urlsplit(url)
    return {"endpoint": "%s://%s:%d" % (u.scheme, u.hostname, u.port), "host": u.hostname, "port": u.port,
            "key": urllib.parse.unquote(u.username), "secret": urllib.parse.unquote(u.password), "bucket": u.path.strip("/")}


def request(b, method, key="", query=None):
    """One signed request on the bucket (or an object of it) with an empty
    body; returns (status, body)."""
    path = "/" + b["bucket"] + ("/" + urllib.parse.quote(key, safe="/~") if key else "")
    canon_query = "&".join("%s=%s" % (urllib.parse.quote(k, safe="~"), urllib.parse.quote(v, safe="~")) for k, v in sorted((query or {}).items()))
    now = datetime.datetime.now(datetime.timezone.utc)
    amz, day = now.strftime("%Y%m%dT%H%M%SZ"), now.strftime("%Y%m%d")
    empty = hashlib.sha256(b"").hexdigest()
    headers = {"host": "%s:%d" % (b["host"], b["port"]), "x-amz-content-sha256": empty, "x-amz-date": amz}
    signed = ";".join(sorted(headers))
    canonical = "\n".join([method, path, canon_query, "".join("%s:%s\n" % (k, headers[k]) for k in sorted(headers)), signed, empty])
    scope = "%s/%s/s3/aws4_request" % (day, REGION)
    to_sign = "\n".join(["AWS4-HMAC-SHA256", amz, scope, hashlib.sha256(canonical.encode()).hexdigest()])
    k = ("AWS4" + b["secret"]).encode()
    for part in (day, REGION, "s3", "aws4_request"):
        k = hmac.new(k, part.encode(), hashlib.sha256).digest()
    sig = hmac.new(k, to_sign.encode(), hashlib.sha256).hexdigest()
    headers["Authorization"] = "AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s" % (b["key"], scope, signed, sig)
    c = http.client.HTTPConnection(b["host"], b["port"], timeout=60)
    try:
        c.request(method, path + ("?" + canon_query if canon_query else ""), headers=headers)
        r = c.getresponse()
        return r.status, r.read()
    finally:
        c.close()


def make_bucket(b):
    """Makes the bucket; one that is already there is fine."""
    status, body = request(b, "PUT")
    if status not in (200, 409):
        raise RuntimeError("S3: making bucket %s: HTTP %d %s" % (b["bucket"], status, body[:200]))


def listing(b, prefix):
    """Every object under prefix, ListObjectsV2 page after page: {key: size}."""
    out, token = {}, ""
    while True:
        q = {"list-type": "2", "prefix": prefix}
        if token:
            q["continuation-token"] = token
        status, body = request(b, "GET", query=q)
        if status != 200:
            raise RuntimeError("S3: listing %s: HTTP %d %s" % (prefix, status, body[:200]))
        root = ET.fromstring(body)
        for c in root.findall(LIST_NS + "Contents"):
            out[c.find(LIST_NS + "Key").text] = int(c.find(LIST_NS + "Size").text)
        if root.findtext(LIST_NS + "IsTruncated") != "true":
            return out
        token = root.findtext(LIST_NS + "NextContinuationToken")


def get(b, key):
    """An object's bytes."""
    status, body = request(b, "GET", key)
    if status != 200:
        raise RuntimeError("S3 GET %s: HTTP %d" % (key, status))
    return body


def mirror(b, prefix, dest):
    """Makes dest hold exactly the objects under prefix, each at its key
    without the prefix, so a check that reads files on a disk reads what the
    bucket holds. An object already there at its size is not fetched again
    (an archived object is written once, under a key of its own); one the
    bucket no longer holds is removed. Returns the number of objects."""
    held = listing(b, prefix)
    want = {k[len(prefix):]: k for k in held}
    for rel, key in want.items():
        path = os.path.join(dest, *rel.split("/"))
        if os.path.exists(path) and os.path.getsize(path) == held[key]:
            continue
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path + ".tmp", "wb") as f:
            f.write(get(b, key))
        os.replace(path + ".tmp", path)
    for dirpath, _, names in os.walk(dest):
        for n in names:
            rel = os.path.relpath(os.path.join(dirpath, n), dest).replace(os.sep, "/")
            if rel not in want:
                os.remove(os.path.join(dirpath, n))
    return len(want)
