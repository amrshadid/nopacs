#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Read one study back over DICOMweb with a key and compare it with the file sent.

Used by install-container.sh and install-systemd.sh: lists the studies of a
tenant (QIDO-RS), retrieves the first (WADO-RS), and checks that the one
instance has the rows, columns and pixel data of the file that was sent. The
key is read from the environment variable NOPACS_KEY (never an argument, which
another process could list) and never printed. Exits 0 only when they match.
"""

import argparse
import hashlib
import io
import os
import json
import ssl
import sys
import urllib.request

import pydicom


def get(url, key, context, accept):
    """Return (headers, body) of a GET with the key as a bearer token."""
    request = urllib.request.Request(url, headers={"Authorization": "Bearer " + key, "Accept": accept})
    with urllib.request.urlopen(request, context=context, timeout=60) as response:  # noqa: S310 (a URL the caller names, https)
        return response.headers, response.read()


def one_part(headers, body):
    """Return the payload of the one part of a multipart/related answer."""
    content_type = headers.get("Content-Type", "")
    if "boundary=" not in content_type:
        raise SystemExit("the answer is not multipart: " + content_type)
    boundary = content_type.split("boundary=")[1].split(";")[0].strip().strip('"').encode()
    parts = [p for p in body.split(b"--" + boundary) if b"\r\n\r\n" in p]
    if len(parts) != 1:
        raise SystemExit("expected one instance, got %d" % len(parts))
    return parts[0].split(b"\r\n\r\n", 1)[1].rsplit(b"\r\n", 1)[0]


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--url", required=True, help="the tenant's DICOMweb base URL")
    ap.add_argument("--ca", required=True, help="a PEM file that signs the server's certificate")
    ap.add_argument("--sent", required=True, help="the DICOM file that was sent")
    args = ap.parse_args()
    key = os.environ.get("NOPACS_KEY")
    if not key:
        raise SystemExit("NOPACS_KEY is not set")
    context = ssl.create_default_context(cafile=args.ca)
    _, listing = get(args.url + "/studies", key, context, "application/dicom+json")
    studies = json.loads(listing)
    if not studies:
        raise SystemExit("QIDO-RS listed no study")
    uid = studies[0]["0020000D"]["Value"][0]
    headers, body = get(args.url + "/studies/" + uid, key, context, 'multipart/related; type="application/dicom"')
    back = pydicom.dcmread(io.BytesIO(one_part(headers, body)))
    sent = pydicom.dcmread(args.sent)
    if (back.Rows, back.Columns) != (sent.Rows, sent.Columns):
        raise SystemExit("the shape differs")
    if hashlib.sha256(back.PixelData).digest() != hashlib.sha256(sent.PixelData).digest():
        raise SystemExit("the pixel data differs")
    print("read back: %dx%d pixels identical to the file sent" % (back.Rows, back.Columns))
    return 0


if __name__ == "__main__":
    sys.exit(main())
