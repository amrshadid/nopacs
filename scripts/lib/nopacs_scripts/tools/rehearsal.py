# SPDX-License-Identifier: Apache-2.0
"""The data of a restore rehearsal and its comparisons, outside NoPACs.

    rehearsal.py studies OUT --corpus DIR [--patients 2 --studies 2 --series 2 --instances 6]
    rehearsal.py series BEFORE AFTER
    rehearsal.py manifests BEFORE AFTER
    rehearsal.py checkpoint FILE

studies writes synthetic studies with pydicom: copies of the public test
files CT_small.dcm and MR_small.dcm, each patient, study, series and
instance with new identifiers and a made-up name, nothing of a real person.

series compares two listings of `nopacs catalog series TENANT --all --json`:
every series by its labels, Series Instance UID, instance count, bytes and
manifest SHA-256. It prints one line per series and exits 1 when any
differs, is missing or is extra.

manifests compares the manifest-sha256.txt of two BagIt downloads
(RFC 8493 2.1.3): the same paths with the same SHA-256, one per instance.

checkpoint reads `nopacs audit checkpoints --limit 1 --json` and prints the
newest checkpoint's last seq and digest, the values `audit verify
--expect-seq --expect-digest` takes.

Exit status: 0 when everything compared is equal, 1 when not, 2 for a
mistake in the command line.
"""

import argparse
import base64
import json
import os

from nopacs_scripts.report import Failure

# The fields a series is compared by: what identifies it to a person (its
# labels), to DICOM (its UID), and what proves its content (counts, bytes
# and the digest of its manifest).
SERIES_FIELDS = ("patientLabel", "studyLabel", "label", "seriesInstanceUid", "instanceCount", "sizeBytes", "manifestSha256")


def studies(out, corpus, patients=2, per_patient=2, per_study=2, per_series=6):
    """Writes patients x per_patient x per_study x per_series instances under
    out, one folder per study, and returns how many files it wrote."""
    from pydicom import dcmread
    from pydicom.uid import generate_uid

    sources = [os.path.join(corpus, "CT_small.dcm"), os.path.join(corpus, "MR_small.dcm")]
    written = 0
    for p in range(patients):
        for s in range(per_patient):
            study_uid = generate_uid()
            folder = os.path.join(out, "p%d-s%d" % (p + 1, s + 1))
            os.makedirs(folder, exist_ok=True)
            for r in range(per_study):
                series_uid = generate_uid()
                for i in range(per_series):
                    ds = dcmread(sources[r % len(sources)])
                    ds.PatientName = "Rehearsal^Patient%d" % (p + 1)
                    ds.PatientID = "RH-%04d" % (p + 1)
                    ds.StudyInstanceUID = study_uid
                    ds.StudyID = str(s + 1)
                    ds.StudyDate = "2026010%d" % (s + 1)
                    ds.StudyDescription = "Rehearsal study %d" % (s + 1)
                    ds.SeriesInstanceUID = series_uid
                    ds.SeriesNumber = r + 1
                    ds.SOPInstanceUID = generate_uid()
                    ds.file_meta.MediaStorageSOPInstanceUID = ds.SOPInstanceUID
                    ds.InstanceNumber = i + 1
                    ds.save_as(os.path.join(folder, "r%d-%02d.dcm" % (r + 1, i + 1)), enforce_file_format=True)
                    written += 1
    return written


def _series_of(path):
    """The series of a catalog listing, keyed by Series Instance UID."""
    with open(path, encoding="utf-8") as f:
        doc = json.load(f)
    items = doc.get("series", doc) if isinstance(doc, dict) else doc
    out = {}
    for item in items:
        out[item["seriesInstanceUid"]] = {k: item.get(k) for k in SERIES_FIELDS}
    return out


def compare_series(before, after):
    """Lines saying, per series, whether it is the same in both listings,
    and whether all are."""
    a, b = _series_of(before), _series_of(after)
    lines, same = [], True
    for uid in sorted(set(a) | set(b)):
        if uid not in b:
            lines.append("MISSING %s" % uid)
            same = False
        elif uid not in a:
            lines.append("EXTRA %s" % uid)
            same = False
        elif a[uid] != b[uid]:
            diff = [k for k in SERIES_FIELDS if a[uid][k] != b[uid][k]]
            lines.append("DIFFERS %s: %s" % (uid, ", ".join(diff)))
            same = False
        else:
            s = a[uid]
            lines.append("same %s/%s/%s %s: %s instances, %s bytes, manifest %s" % (
                s["patientLabel"], s["studyLabel"], s["label"], uid, s["instanceCount"], s["sizeBytes"], s["manifestSha256"]))
    if not a:
        lines.append("the listing before holds no series")
        same = False
    return lines, same


def _manifest(path):
    rows = {}
    with open(path, encoding="utf-8") as f:
        for line in f:
            line = line.rstrip("\n")
            if line:
                digest, name = line.split(" ", 1)
                rows[name.strip()] = digest
    return rows


def compare_manifests(before, after):
    """Lines saying how two bags' manifests compare, and whether they are
    equal."""
    a, b = _manifest(before), _manifest(after)
    missing = sorted(set(a) - set(b))
    extra = sorted(set(b) - set(a))
    changed = sorted(n for n in set(a) & set(b) if a[n] != b[n])
    lines = ["%d files before, %d after: %d missing, %d extra, %d changed" % (len(a), len(b), len(missing), len(extra), len(changed))]
    lines += ["MISSING " + n for n in missing] + ["EXTRA " + n for n in extra] + ["CHANGED " + n for n in changed]
    return lines, bool(a) and not (missing or extra or changed)


def checkpoint(path):
    """The newest checkpoint's last seq and digest in an `audit checkpoints
    --json` listing."""
    with open(path, encoding="utf-8") as f:
        doc = json.load(f)
    items = doc.get("checkpoints", doc) if isinstance(doc, dict) else doc
    if not items:
        raise Failure("rehearsal: %s holds no checkpoint" % path)
    c = items[0]
    # The JSON carries the digest in base64, as protobuf's JSON mapping does
    # for bytes; audit verify takes it in hexadecimal.
    return int(c["toSeq"]), base64.b64decode(c["digest"]).hex()


def main(argv):
    """The command line above."""
    parser = argparse.ArgumentParser(prog="rehearsal.py")
    sub = parser.add_subparsers(dest="what", required=True)
    p = sub.add_parser("studies")
    p.add_argument("out")
    p.add_argument("--corpus", required=True)
    p.add_argument("--patients", type=int, default=2)
    p.add_argument("--studies", type=int, default=2)
    p.add_argument("--series", type=int, default=2)
    p.add_argument("--instances", type=int, default=6)
    for name in ("series", "manifests"):
        p = sub.add_parser(name)
        p.add_argument("before")
        p.add_argument("after")
    p = sub.add_parser("checkpoint")
    p.add_argument("file")
    args = parser.parse_args(argv)
    if args.what == "studies":
        n = studies(args.out, args.corpus, args.patients, args.studies, args.series, args.instances)
        print("rehearsal: %d synthetic instances written under %s" % (n, args.out))
        return 0
    if args.what == "checkpoint":
        seq, digest = checkpoint(args.file)
        print("%d %s" % (seq, digest))
        return 0
    lines, same = (compare_series if args.what == "series" else compare_manifests)(args.before, args.after)
    for line in lines:
        print(line)
    return 0 if same else 1
