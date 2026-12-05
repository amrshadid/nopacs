# SPDX-License-Identifier: Apache-2.0
"""Check the MAC of a NoPACs correction record or hold record against
Python's standard library.

A MAC that only the code that made it can check proves nothing about the
format. This script computes it from the description in
internal/core/record/auth.go and internal/secret/doc.go, with HKDF written
out from RFC 5869 over hmac and hashlib, and nothing of NoPACs':

    key     = HKDF-SHA-256(installation key of version mac_key_version,
                           no salt, label)
    label   = "nopacs/hold-record/v1" for a hold record (its "kind" is
              "hold"), "nopacs/correction-record/v1" for a correction
              record
    body    = the record's bytes without the newline after it and without
              `,"mac":"<64 hex digits>"` before the closing brace
    message = len(tenant) || tenant || len(id) || id || body
              (each len 4 bytes, big-endian)
    mac     = HMAC-SHA-256(key, message)

A series' manifest (internal/core/record/manifest.go) is sealed under a
key of its tenant's own, made from the tenant's UID key
(internal/tenantkey), with the id "manifest":

    key     = HKDF-SHA-256(the tenant's UID key, salt "nopacs manifest seal salt",
                           info "nopacs manifest seal v1 hmac-sha256")
    body    = the manifest's bytes with `],"mac_key_version":1,"mac":"<hex>"}`
              at its end given back as `]}`, newline kept
    message = len(tenant) || tenant || len("manifest") || "manifest" || body
              || metadata
    metadata = the SHA-256 of the series' metadata file written with it,
              32 zero bytes for a series with none

The Go tests TestRecordMACInPython (internal/core/record/outside_test.go),
TestHoldRecordMACInPython (internal/core/record/hold_test.go) and
TestManifestMACInPython (internal/core/record/manifest_test.go) run it with
`make check-record-mac`:

    record-mac.py <key file> <tenant id> <record file>
    record-mac.py <UID key file> <tenant id> <manifest file> [<metadata file>]

where a UID key file holds the tenant's UID key in hex on one line.

It prints "mac <hex>" when the MAC it computes is the record's, and checks
that the same record does not verify for another tenant, with a byte of its
body changed, or with its MAC taken out; a manifest, too, that it does not
verify beside another metadata file. Any disagreement exits with status 1
and a reason on standard error.
"""

import hashlib
import hmac
import json
import re
import struct

from nopacs_scripts.keys import KeyFileError, hkdf, read_keys as read_key_file
from nopacs_scripts.report import failing

LABEL = b"nopacs/correction-record/v1"
HOLD_LABEL = b"nopacs/hold-record/v1"
MAC_FIELD = re.compile(rb',"mac":"([0-9a-f]{64})"}\n?$')
MANIFEST_START = b'{"version":1,"files":['
MANIFEST_SEAL = re.compile(rb'\],"mac_key_version":([1-9][0-9]*),"mac":"([0-9a-f]{64})"}\n$')
MANIFEST_ID = b"manifest"
MANIFEST_SALT = b"nopacs manifest seal salt"
MANIFEST_INFO = b"nopacs manifest seal v1 hmac-sha256"
MANIFEST_KEY_VERSION = 1


fail = failing("check-record-mac: ")


def read_keys(path):
    """The key file's keys; a file in another format fails the check."""
    try:
        return read_key_file(path)
    except KeyFileError as e:
        fail(str(e))


def message(tenant, ident, body):
    """The message a MAC is computed over: each length 4 bytes, big-endian."""
    t = tenant.encode()
    return struct.pack(">I", len(t)) + t + struct.pack(">I", len(ident)) + ident + body


def read_uid_key(path):
    """The tenant's UID key, read in hex from its file."""
    with open(path, encoding="ascii") as f:
        try:
            return bytes.fromhex(f.read().strip())
        except ValueError:
            fail("the UID key file does not hold hex")


def manifest_mac_of(uid, tenant, data, metadata):
    """The MAC a sealed manifest should carry for tenant beside the metadata
    file of SHA-256 metadata, and the one it does."""
    m = MANIFEST_SEAL.search(data)
    if m is None:
        return None, None
    body = data[: m.start()] + b"]}\n"
    json.loads(body)
    if int(m.group(1)) != MANIFEST_KEY_VERSION:
        return None, m.group(2).decode()
    key = hkdf(uid, MANIFEST_SALT, MANIFEST_INFO)
    return hmac.new(key, message(tenant, MANIFEST_ID, body + metadata), hashlib.sha256).hexdigest(), m.group(2).decode()


def check_manifest(uid, tenant, data, metadata):
    """The checks of main, for a sealed manifest beside the metadata file of
    SHA-256 metadata."""
    want, got = manifest_mac_of(uid, tenant, data, metadata)
    if want is None or not hmac.compare_digest(want, got):
        fail("the manifest's MAC %s is not the one computed, %s" % (got, want))
    print("mac " + want)

    other, _ = manifest_mac_of(uid, tenant + "x", data, metadata)
    if other == got:
        fail("the manifest verifies for another tenant")
    print("refused for another tenant")

    changed = data.replace(b'"length":', b'"length":1', 1)
    w, g = manifest_mac_of(uid, tenant, changed, metadata)
    if w == g:
        fail("the manifest verifies with a byte of its body changed")
    print("refused with its body changed")

    w, g = manifest_mac_of(uid, tenant, data, hashlib.sha256(metadata).digest())
    if w == g:
        fail("the manifest verifies beside another metadata file")
    print("refused beside another metadata file")

    if MANIFEST_SEAL.search(MANIFEST_SEAL.sub(b"]}\n", data)) is not None:
        fail("the seal is still there once taken out")
    print("refused with its MAC taken out")


def mac_of(keys, tenant, data):
    """The MAC the record data should carry for tenant, and the one it does."""
    m = MAC_FIELD.search(data)
    if m is None:
        return None, None
    body = data[: m.start()] + b"}"
    record = json.loads(body)
    version, op = record["mac_key_version"], record["id"]
    if version not in keys:
        return None, m.group(1).decode()
    label = HOLD_LABEL if record.get("kind") == "hold" else LABEL
    key = hkdf(keys[version], None, label)
    return hmac.new(key, message(tenant, op.encode(), body), hashlib.sha256).hexdigest(), m.group(1).decode()


def main(argv):
    if len(argv) not in (3, 4):
        fail("usage: record-mac.py <key file> <tenant id> <record file>, or <UID key file> <tenant id> <manifest file> [<metadata file>]")
    tenant = argv[1]
    with open(argv[2], "rb") as f:
        data = f.read()
    if data.startswith(MANIFEST_START):
        metadata = bytes(32)
        if len(argv) == 4:
            with open(argv[3], "rb") as f:
                metadata = hashlib.sha256(f.read()).digest()
        check_manifest(read_uid_key(argv[0]), tenant, data, metadata)
        return
    if len(argv) != 3:
        fail("a record is checked with no metadata file")
    keys = read_keys(argv[0])

    want, got = mac_of(keys, tenant, data)
    if want is None or not hmac.compare_digest(want, got):
        fail("the record's MAC %s is not the one computed, %s" % (got, want))
    print("mac " + want)

    other, _ = mac_of(keys, tenant + "x", data)
    if other == got:
        fail("the record verifies for another tenant")
    print("refused for another tenant")

    changed = data.replace(b'"state":"', b'"state":"x', 1)
    w, g = mac_of(keys, tenant, changed)
    if w == g:
        fail("the record verifies with a byte of its body changed")
    print("refused with its body changed")

    if MAC_FIELD.search(MAC_FIELD.sub(b"}\n", data)) is not None:
        fail("the MAC field is still there once taken out")
    print("refused with its MAC taken out")

