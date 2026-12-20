# SPDX-License-Identifier: Apache-2.0
"""Check a DIMSE receiver's Query/Retrieve service against what desktop
viewers send: Horos, Weasis, 3D Slicer (its classic dialog and its visual
browser) and RadiAnt, each identifier and negotiation as the viewer makes
it, read from its source or its manual, replayed with pynetdicom.

Usage: qr-viewers.py <spec.json>

The spec is qr-scu.py's (nopacs_scripts.checks.qr_scu), the tenant already
holding its files. Each C-FIND's matches are compared with the reference
filter over those files where the viewer's key has one reading; each answer
must carry QueryRetrieveLevel with its value (Horos drops one without), and
every refusal an Error Comment (Horos shows it as the reason). A C-MOVE is
received by a listener of the sender's called AE title on its port, and its
pending responses must carry the four sub-operation counts. Horos's C-GET,
which proposes no role selection, must bring the study.

Last, a study stored compressed is sent to the tenant: public corpus files
(spec "corpus") in RLE, JPEG Lossless, JPEG 2000 lossless and JPEG 2000
lossy, given UIDs of a new study by pydicom with their pixel data untouched.
A C-GET offering Explicit VR Little Endian only, as Horos does (no role
selection) and as 3D Slicer does (with it), must bring each instance in
that syntax with the pixels pydicom decodes from the stored file: the same
SHA-256 of pixel_array for the lossless ones, within a tolerance for the
lossy one, decoded by another decoder. An instance in a syntax the archive
does not decode (a video syntax) must be listed failed; a corpus with none
is printed as a SKIP line. What the archive does not
do is printed as a LIMIT line, with what happened, never as a pass.

Exit status 0 when every check agrees; each difference is printed.
"""
import hashlib
import json
import os
import re
import time

import numpy
import pydicom
from pydicom.dataset import Dataset
from pydicom.uid import generate_uid
from pynetdicom import AE, AllStoragePresentationContexts, evt
from pynetdicom.pdu_primitives import SOPClassExtendedNegotiation
from pynetdicom.sop_class import (
    StudyRootQueryRetrieveInformationModelFind as FIND,
    StudyRootQueryRetrieveInformationModelGet as GET,
    StudyRootQueryRetrieveInformationModelMove as MOVE,
)

from nopacs_scripts.checks.qr_agreed import check_agreed
from nopacs_scripts.checks.qr_random import check_random
from nopacs_scripts.checks.qr_scu import build_role, records, store, text

# The syntaxes Horos proposes in one context per storage class.
HOROS_SYNTAXES = ["1.2.840.10008.1.2.1", "1.2.840.10008.1.2", "1.2.840.10008.1.2.2", "1.2.840.10008.1.2.4.90",
                  "1.2.840.10008.1.2.4.91", "1.2.840.10008.1.2.4.70", "1.2.840.10008.1.2.4.50", "1.2.840.10008.1.2.4.51",
                  "1.2.840.10008.1.2.5", "1.2.840.10008.1.2.4.100"]
UNCOMPRESSED = ["1.2.840.10008.1.2.1", "1.2.840.10008.1.2.2", "1.2.840.10008.1.2"]
EXPLICIT_LE = "1.2.840.10008.1.2.1"
# The compressed study: corpus files in each syntax, and whether the syntax
# is lossless (pixels decoded must be equal) or lossy (within LOSSY_TOLERANCE
# of pydicom's decoding, another decoder's).
COMPRESSED = [("MR_small_RLE.dcm", True), ("SC_rgb_jpeg_gdcm.dcm", True), ("MR_small_jp2klossless.dcm", True),
              ("JPEG2000.dcm", False)]
LOSSY_TOLERANCE = 2
# The syntaxes the archive does not decode: the video syntaxes, MPEG-2,
# MPEG-4 AVC/H.264 and HEVC/H.265, fragmentable or not (PS3.5 A.4.5 to A.4.7).
UNDECODED = {"1.2.840.10008.1.2.4.100", "1.2.840.10008.1.2.4.100.1", "1.2.840.10008.1.2.4.101",
             "1.2.840.10008.1.2.4.101.1", "1.2.840.10008.1.2.4.102", "1.2.840.10008.1.2.4.102.1",
             "1.2.840.10008.1.2.4.103", "1.2.840.10008.1.2.4.103.1", "1.2.840.10008.1.2.4.104",
             "1.2.840.10008.1.2.4.104.1", "1.2.840.10008.1.2.4.105", "1.2.840.10008.1.2.4.105.1",
             "1.2.840.10008.1.2.4.106", "1.2.840.10008.1.2.4.106.1", "1.2.840.10008.1.2.4.107",
             "1.2.840.10008.1.2.4.108"}

HOROS_STUDY = dict(SpecificCharacterSet="ISO_IR 100", PatientName="", PatientID="", AccessionNumber="", PatientBirthDate="",
                   StudyDescription="", StudyDate="", StudyTime="", StudyInstanceUID="", StudyID="",
                   NumberOfStudyRelatedInstances="", InstitutionName="", ReferringPhysicianName="", PerformingPhysicianName="",
                   StudyComments="", InterpretationStatusID="", ModalitiesInStudy="")
WEASIS_STUDY = dict(SpecificCharacterSet="ISO_IR 192", PatientName="", PatientID="", PatientSex="", PatientBirthDate="",
                    IssuerOfPatientID="", StudyInstanceUID="", StudyDescription="", StudyDate="", StudyTime="", AccessionNumber="",
                    ReferringPhysicianName="", StudyID="", ModalitiesInStudy="", NumberOfStudyRelatedSeries="",
                    NumberOfStudyRelatedInstances="")
SLICER_STUDY = dict(SpecificCharacterSet="ISO_IR 100", PatientID="", PatientName="", PatientBirthDate="", StudyID="",
                    StudyInstanceUID="", StudyDescription="", StudyDate="", StudyTime="", ModalitiesInStudy="", AccessionNumber="",
                    NumberOfStudyRelatedInstances="", NumberOfStudyRelatedSeries="")


def ident(level, **keys):
    """An identifier of the level and keys: "" a return key, a list several
    values."""
    ds = Dataset()
    ds.QueryRetrieveLevel = level
    for k, v in keys.items():
        setattr(ds, k, v)
    return ds


def find(spec, identifier, ext_neg=None):
    """C-FIND on Study Root: the answers, the final status and its Error
    Comment, or None for an association not made."""
    ae = AE(ae_title=spec["callers"]["pynetdicom"])
    ae.add_requested_context(FIND)
    assoc = ae.associate(spec["host"], spec["port"], ae_title=spec["aet"], ext_neg=ext_neg or [])
    if not assoc.is_established:
        return None
    answers, final, comment, statuses = [], None, "", []
    for status, rsp in assoc.send_c_find(identifier, FIND):
        if status is None:
            break
        statuses.append(status.Status)
        if status.Status in (0xFF00, 0xFF01):
            answers.append(rsp)
        else:
            final, comment = status.Status, str(status.get("ErrorComment", ""))
    assoc.release()
    return answers, final, comment, statuses


def fold(s):
    """A person's name as a viewer's key is compared with it: case folded."""
    return s.lower()


def like(pattern, value, name=False):
    """Whether value matches a C-FIND pattern: * and ? anywhere; for a name,
    without regard to case, a space also matching "^"."""
    if name:
        pattern, value = fold(pattern), fold(value)
    rx = ""
    for c in pattern:
        rx += ".*" if c == "*" else "." if c == "?" else "[ ^]" if (name and c == " ") else re.escape(c)
    return re.fullmatch(rx, value, re.S) is not None


def studies(recs, keep):
    """The Study Instance UIDs of the files keep holds."""
    return sorted({r["StudyInstanceUID"] for r in recs if keep(r)})


def uids(answers, kw):
    """The values of kw in the answers."""
    return sorted({text(a, kw) for a in answers})


def main(argv):
    with open(argv[0]) as f:
        spec = json.load(f)
    recs = records(spec["files"], spec["labels"])
    problems, limits = [], []

    def check(name, ok, why=""):
        print("%-70s %s" % (name, "ok" if ok else "DIFFER " + why))
        if not ok:
            problems.append("%s: %s" % (name, why))

    def limit(name, what):
        print("%-70s LIMIT %s" % (name, what))
        limits.append(name)

    def search(name, identifier, want, unique="StudyInstanceUID", level=None):
        got = find(spec, identifier)
        if got is None:
            check(name, False, "the association was not made")
            return []
        answers, final, comment, statuses = got
        level = level or str(identifier.QueryRetrieveLevel)
        bad = [a for a in answers if text(a, "QueryRetrieveLevel") != level]
        found = uids(answers, unique)
        check(name, final == 0x0000 and found == want and not bad,
              "found %s, the reference %s, final %s %r, %d answers without their level" % (found, want, hex(final or 0), comment, len(bad)))
        return answers

    def refused(name, identifier, status):
        got = find(spec, identifier)
        ok = got is not None and got[1] == status and got[2] != ""
        check(name, ok, "final %s, Error Comment %r" % ((hex(got[1] or 0), got[2]) if got else ("no association", "")))

    named = next(r for r in recs if "^" in r["PatientName"])
    family, given = named["PatientName"].split("^")[:2]
    dated = next(r for r in recs if r["StudyDate"])
    study = dated["StudyInstanceUID"]
    series_rec = next(r for r in recs if r["StudyInstanceUID"] == study)
    series = series_rec["SeriesInstanceUID"]
    of_study = [r for r in recs if r["StudyInstanceUID"] == study]
    modalities = sorted({r["Modality"] for r in recs if r["Modality"]})[:2]

    # Horos: Study Root always; its search, with every return key it sends.
    search("horos name as typed, '*' appended", ident("STUDY", **{**HOROS_STUDY, "PatientName": fold(family[:4]) + "*"}),
           studies(recs, lambda r: like(fold(family[:4]) + "*", r["PatientName"], True)))
    search("horos name with a space", ident("STUDY", **{**HOROS_STUDY, "PatientName": fold(family) + " " + fold(given) + "*"}),
           studies(recs, lambda r: like(family + " " + given + "*", r["PatientName"], True)))
    search("horos patient ID", ident("STUDY", **{**HOROS_STUDY, "PatientID": dated["PatientID"]}),
           studies(recs, lambda r: r["PatientID"] == dated["PatientID"]))
    d = dated["StudyDate"]
    search("horos today (D-D)", ident("STUDY", **{**HOROS_STUDY, "StudyDate": d + "-" + d}), studies(recs, lambda r: r["StudyDate"] == d))
    search("horos last days (D-)", ident("STUDY", **{**HOROS_STUDY, "StudyDate": d + "-"}),
           studies(recs, lambda r: r["StudyDate"] != "" and r["StudyDate"] >= d))
    search("horos AM (time range with fractions)", ident("STUDY", **{**HOROS_STUDY, "StudyTime": "000000.000-120000.000"}),
           studies(recs, lambda r: r["StudyTime"] != "" and r["StudyTime"].replace(":", "")[:6] <= "120000"))
    search("horos modality buttons (a list)", ident("STUDY", **{**HOROS_STUDY, "ModalitiesInStudy": modalities}),
           studies(recs, lambda r: r["Modality"] in modalities))
    old = {k: v for k, v in HOROS_STUDY.items() if k != "ModalitiesInStudy"}
    answers = search("horos Modality at the STUDY level", ident("STUDY", **old, Modality=modalities[0]),
                     studies(recs, lambda r: r["Modality"] == modalities[0]))
    check("horos Modality at the STUDY level answered as Modality", all(modalities[0] in text(a, "Modality") for a in answers),
          str([text(a, "Modality") for a in answers]))
    answers = search("horos open a study (SERIES with study keys)",
                     ident("SERIES", SpecificCharacterSet="ISO_IR 100", SeriesDescription="", SeriesDate="", SeriesTime="",
                           StudyInstanceUID=study, SeriesInstanceUID="", SeriesNumber="", NumberOfSeriesRelatedInstances="",
                           Modality="", ReferringPhysicianName="", PerformingPhysicianName="", InstitutionName="",
                           StudyComments="", InterpretationStatusID=""),
                     sorted({r["SeriesInstanceUID"] for r in of_study}), unique="SeriesInstanceUID")
    check("horos series answers carry the study keys asked", all("ReferringPhysicianName" in a for a in answers), "")
    search("horos open a series (IMAGE)", ident("IMAGE", SpecificCharacterSet="ISO_IR 100", InstanceCreationDate="",
                                                InstanceCreationTime="", StudyInstanceUID=study, SeriesInstanceUID=series,
                                                SOPInstanceUID="", InstanceNumber="", ImageComments=""),
           sorted(r["SOPInstanceUID"] for r in of_study if r["SeriesInstanceUID"] == series), unique="SOPInstanceUID")
    answers = search("horos images of a study (series universal)", ident("IMAGE", SpecificCharacterSet="ISO_IR 100",
                                                                          StudyInstanceUID=study, SeriesInstanceUID="", SOPInstanceUID=""),
                     sorted(r["SOPInstanceUID"] for r in of_study), unique="SOPInstanceUID")
    check("horos images of a study each carry their series", all(text(a, "SeriesInstanceUID") for a in answers), "")
    got = find(spec, ident("STUDY", **{**HOROS_STUDY, "StudyComments": "research*"}))
    check("horos comments tab (a key not kept): answered, each match FF01",
          got is not None and got[1] == 0x0000 and got[0] and all(s == 0xFF01 for s in got[3][:-1]), str(got and got[3]))
    # Horos's stop button aborts the association mid-answer (A-ABORT, never
    # C-CANCEL): the archive ends quietly and answers the next query.
    ae = AE(ae_title=spec["callers"]["pynetdicom"])
    ae.add_requested_context(FIND)
    assoc = ae.associate(spec["host"], spec["port"], ae_title=spec["aet"])
    for status, _ in assoc.send_c_find(ident("STUDY", **HOROS_STUDY), FIND):
        assoc.abort()
        break
    got = find(spec, ident("STUDY", StudyInstanceUID=""))
    check("horos stop (A-ABORT mid-answer), then the next query is answered", got is not None and got[1] == 0x0000, str(got and got[1]))
    move(spec, ident("SERIES", StudyInstanceUID=study, SeriesInstanceUID=series),
         sorted(r["SOPInstanceUID"] for r in of_study if r["SeriesInstanceUID"] == series), check)
    horos_get(spec, recs, study, check, limit)

    # Weasis: names as typed, no wildcard; strict levels; C-CANCEL; fuzzy.
    search("weasis name as typed (no wildcard)", ident("STUDY", **{**WEASIS_STUDY, "PatientName": named["PatientName"].upper()}),
           studies(recs, lambda r: fold(r["PatientName"]) == fold(named["PatientName"])))
    search("weasis week (a range of two dates)", ident("STUDY", **{**WEASIS_STUDY, "StudyDate": "19000101-" + d}),
           studies(recs, lambda r: r["StudyDate"] != "" and r["StudyDate"] <= d))
    search("weasis three modalities", ident("STUDY", **{**WEASIS_STUDY, "ModalitiesInStudy": sorted({r["Modality"] for r in recs})[:3]}),
           studies(recs, lambda r: r["Modality"] in sorted({x["Modality"] for x in recs})[:3]))
    search("weasis series", ident("SERIES", StudyInstanceUID=study, SeriesInstanceUID="", Modality="", SeriesNumber="",
                                  SeriesDescription="", NumberOfSeriesRelatedInstances=""),
           sorted({r["SeriesInstanceUID"] for r in of_study}), unique="SeriesInstanceUID")
    fuzzy = SOPClassExtendedNegotiation()
    fuzzy.sop_class_uid = FIND
    fuzzy.service_class_application_information = b"\x01\x00\x01"
    got = find(spec, ident("STUDY", StudyInstanceUID=""), ext_neg=[fuzzy])
    check("weasis fuzzy matching asked: the association is made, the query answered", got is not None and got[1] == 0x0000, str(got and got[1]))

    # 3D Slicer, classic dialog: contains, everywhere.
    search("slicer name (*text*)", ident("STUDY", **{**SLICER_STUDY, "PatientName": "*" + fold(family[1:4]) + "*"}),
           studies(recs, lambda r: like("*" + family[1:4] + "*", r["PatientName"], True)))
    pid = dated["PatientID"]
    search("slicer patient ID (*text*)", ident("STUDY", **{**SLICER_STUDY, "PatientID": "*" + pid[2:] + "*"}),
           studies(recs, lambda r: like("*" + pid[2:] + "*", r["PatientID"])))
    search("slicer series with Rows and Columns", ident("SERIES", SeriesNumber="", SeriesDescription="", SeriesInstanceUID="",
                                                        SeriesDate="", SeriesTime="", Modality="", Rows=None, Columns=None,
                                                        NumberOfSeriesRelatedInstances="", StudyInstanceUID=study),
           sorted({r["SeriesInstanceUID"] for r in of_study}), unique="SeriesInstanceUID")
    # Its visual browser.
    refused("slicer PATIENT on Study Root: C000 with a comment (relational)",
            ident("PATIENT", SpecificCharacterSet="ISO_IR 100", PatientID="", PatientName="*", PatientBirthDate=""), 0xC000)
    search("slicer series with the patient's keys", ident("SERIES", PatientID=dated["PatientID"], PatientName="", PatientBirthDate="",
                                                          StudyID="", StudyInstanceUID=study, StudyDescription="", StudyDate="",
                                                          StudyTime="", SeriesNumber="", SeriesDescription="", SeriesInstanceUID="",
                                                          SeriesDate="", SeriesTime="", Modality="", NumberOfSeriesRelatedInstances=""),
           sorted({r["SeriesInstanceUID"] for r in of_study}), unique="SeriesInstanceUID")
    search("slicer series with another patient's ID", ident("SERIES", PatientID="NOBODY", StudyInstanceUID=study, SeriesInstanceUID=""),
           [], unique="SeriesInstanceUID")
    refused("slicer SERIES without its study: C000 with a comment (relational)",
            ident("SERIES", SeriesInstanceUID="", Modality=modalities), 0xC000)
    slicer_get(spec, recs, study, series, dated["PatientID"], check, limit)

    # RadiAnt: wildcards on both sides, no character set; carets.
    search("radiant name (*text*, no character set)", ident("STUDY", PatientName="*" + fold(family[:3]) + "*", PatientID="",
                                                            StudyInstanceUID="", StudyDate="", StudyDescription="",
                                                            ModalitiesInStudy="", AccessionNumber=""),
           studies(recs, lambda r: like("*" + family[:3] + "*", r["PatientName"], True)))
    search("radiant name with a caret", ident("STUDY", PatientName="*" + fold(family) + "^" + fold(given[:2]) + "*", StudyInstanceUID=""),
           studies(recs, lambda r: like("*" + family + "^" + given[:2] + "*", r["PatientName"], True)))

    # What a requestor may agree to beyond the hierarchical queries above.
    check_agreed(spec, recs, ident, find, check)
    check_random(spec, recs, ident, find, check)

    # Last, as it adds a study the searches above do not know.
    compressed_study(spec, check)

    for p in problems:
        print("DIFFER", p)
    print("viewers: %d differ, %d limits" % (len(problems), len(limits)))
    return 1 if problems else 0


def move(spec, identifier, want, check):
    """C-MOVE to the listed sender, received by a listener of its called AE
    title: every instance, each pending response with the four counts, the
    final status Success."""
    got = []

    def on_store(event):
        got.append(event.request.AffectedSOPInstanceUID)
        return 0x0000

    dest = AE(ae_title=spec["move"]["aet"])
    dest.supported_contexts = AllStoragePresentationContexts
    for c in dest.supported_contexts:
        c.transfer_syntax = HOROS_SYNTAXES
    server = dest.start_server(("127.0.0.1", spec["move"]["port"]), block=False, evt_handlers=[(evt.EVT_C_STORE, on_store)])
    try:
        ae = AE(ae_title=spec["callers"]["pynetdicom"])
        ae.add_requested_context(MOVE)
        assoc = ae.associate(spec["host"], spec["port"], ae_title=spec["aet"])
        statuses, counted = [], True
        for status, _ in assoc.send_c_move(identifier, spec["move"]["aet"], MOVE):
            if status is None:
                break
            statuses.append(status.Status)
            if status.Status == 0xFF00:
                counted = counted and all(k in status for k in ("NumberOfRemainingSuboperations", "NumberOfCompletedSuboperations",
                                                               "NumberOfFailedSuboperations", "NumberOfWarningSuboperations"))
        assoc.release()
    finally:
        server.shutdown()
    check("horos C-MOVE of a series: every instance, counts in each pending, final 0000",
          sorted(got) == want and statuses and statuses[-1] == 0x0000 and counted,
          "got %d of %d, statuses %s, counted %s" % (len(got), len(want), [hex(s) for s in statuses], counted))


def get(spec, identifier, contexts, roles, datasets=None):
    """C-GET with the storage contexts and role items given: the instances
    received and the final status with its failed list. Each data set
    received, with the syntax it came in, is put in datasets when given."""
    received = []

    def on_store(event):
        received.append(event.request.AffectedSOPInstanceUID)
        if datasets is not None:
            ds = event.dataset
            ds.file_meta = event.file_meta
            datasets[event.request.AffectedSOPInstanceUID] = (str(event.context.transfer_syntax), ds)
        return 0x0000

    ae = AE(ae_title=spec["callers"]["pynetdicom"])
    ae.add_requested_context(GET)
    for cls, syntaxes in contexts:
        ae.add_requested_context(cls, syntaxes)
    assoc = ae.associate(spec["host"], spec["port"], ae_title=spec["aet"], ext_neg=roles, evt_handlers=[(evt.EVT_C_STORE, on_store)])
    if not assoc.is_established:
        return received, None, ""
    if not roles:
        # A requestor that proposed no role selection takes a C-STORE on its
        # storage contexts as Horos (DCMTK) does; pynetdicom alone would
        # answer it 0122, SOP class not supported, as it holds such a context
        # as SCU only (PS3.7 D.3.3.4).
        for cx in assoc.accepted_contexts:
            if cx.abstract_syntax != GET:
                cx._as_scp = True
    final, failed = None, ""
    for status, rsp in assoc.send_c_get(identifier, GET):
        if status is None:
            break
        if status.Status not in (0xFF00, 0xFF01):
            final = status.Status
            if rsp is not None and "FailedSOPInstanceUIDList" in rsp:
                failed = str(rsp.FailedSOPInstanceUIDList)
    assoc.release()
    return received, final, failed


def horos_get(spec, recs, study, check, limit):
    """Horos's C-GET: one context per storage class with every syntax in it,
    and no role selection item (PS3.7 D.3.3.4): the archive sends on the
    contexts it accepted, and the whole study arrives."""
    classes = sorted({r["SOPClassUID"] for r in recs if r["StudyInstanceUID"] == study})
    want = sorted(r["SOPInstanceUID"] for r in recs if r["StudyInstanceUID"] == study)
    received, final, failed = get(spec, ident("STUDY", StudyInstanceUID=study), [(c, HOROS_SYNTAXES) for c in classes], [])
    check("horos C-GET without role selection brings the study", sorted(received) == want and final == 0x0000,
          "%d of %d received, final %s, failed %s" % (len(received), len(want), hex(final or 0), failed))


def slicer_get(spec, recs, study, series, patient, check, limit):
    """Slicer's C-GET of a series with its Patient ID: uncompressed contexts
    with the SCP role. Every instance arrives, one stored compressed decoded
    into a syntax the peer takes. Another patient's ID is A900."""
    rows = [r for r in recs if r["SeriesInstanceUID"] == series]
    classes = sorted({r["SOPClassUID"] for r in rows})
    identifier = ident("SERIES", SeriesInstanceUID=series, StudyInstanceUID=study, PatientID=patient)
    datasets = {}
    received, final, failed = get(spec, identifier, [(c, UNCOMPRESSED) for c in classes], [build_role(c) for c in classes], datasets)
    want = sorted(r["SOPInstanceUID"] for r in rows)
    check("slicer C-GET of a series with its Patient ID brings every instance, final 0000",
          sorted(received) == want and final == 0x0000,
          "got %d, want %d, final %s, failed %s" % (len(received), len(want), hex(final or 0), failed))
    off = sorted(ts for ts, _ in datasets.values() if ts not in UNCOMPRESSED)
    check("slicer C-GET instances each arrive in a syntax it offered", not off, str(off))
    _, other, _ = get(spec, ident("SERIES", SeriesInstanceUID=series, StudyInstanceUID=study, PatientID="NOBODY"),
                      [(c, UNCOMPRESSED) for c in classes], [build_role(c) for c in classes])
    check("slicer C-GET with another patient's ID is A900", other == 0xA900, hex(other or 0))


def pixel_digest(ds):
    """The SHA-256 of a data set's pixels as pydicom decodes them."""
    return hashlib.sha256(numpy.ascontiguousarray(ds.pixel_array).tobytes()).hexdigest()


def make_study(spec, files):
    """Copies corpus files, given as (name, lossless) pairs, into the work
    directory as one new study: new Study, Series and SOP Instance UIDs
    written by pydicom, the encapsulated pixel data untouched. Returns the
    study's UID and, by SOP Instance UID, (the corpus file's name, whether
    it is lossless, the path of the copy)."""
    study = generate_uid()
    made = {}
    for name, lossless in files:
        ds = pydicom.dcmread(os.path.join(spec["corpus"], name))
        uid = generate_uid()
        ds.StudyInstanceUID, ds.SeriesInstanceUID, ds.SOPInstanceUID = study, generate_uid(), uid
        ds.file_meta.MediaStorageSOPInstanceUID = uid
        path = os.path.join(spec["work"], "compressed-" + name)
        ds.save_as(path)
        made[uid] = (name, lossless, path)
    return study, made


def undecoded_corpus_file(corpus):
    """The name of a corpus file in a syntax the archive does not decode, or
    None when the corpus has none."""
    for name in sorted(os.listdir(corpus)):
        if not name.endswith(".dcm"):
            continue
        try:
            ts = str(pydicom.dcmread(os.path.join(corpus, name), stop_before_pixels=True).file_meta.TransferSyntaxUID)
        except Exception:  # noqa: BLE001 - a corpus file pydicom cannot read is not one to use
            continue
        if ts in UNDECODED:
            return name
    return None


def wait_archived(spec, study, uids, bound=120):
    """Waits until a C-FIND of the study's images answers every UID; returns
    whether it did within bound seconds."""
    deadline = time.monotonic() + bound
    while time.monotonic() < deadline:
        got = find(spec, ident("IMAGE", StudyInstanceUID=study, SeriesInstanceUID="", SOPInstanceUID=""))
        if got is not None and set(uids) <= {text(a, "SOPInstanceUID") for a in got[0]}:
            return True
        time.sleep(1)
    return False


def compressed_study(spec, check):
    """A study stored in RLE, JPEG Lossless and JPEG 2000 (lossless and
    lossy), retrieved by C-GET offering Explicit VR Little Endian only, as
    Horos does (no role selection) and 3D Slicer does (with it): every
    instance arrives in that syntax, its pixels equal to pydicom's decoding
    of the stored file (within LOSSY_TOLERANCE for the lossy one)."""
    study, made = make_study(spec, COMPRESSED)
    if not send_study(spec, study, made, "the compressed study", check):
        return
    stored = {uid: pydicom.dcmread(os.path.join(spec["corpus"], name)) for uid, (name, _, _) in made.items()}
    classes = sorted({str(ds.SOPClassUID) for ds in stored.values()})
    for style, roles in (("horos", []), ("slicer", [build_role(c) for c in classes])):
        datasets = {}
        received, final, failed = get(spec, ident("STUDY", StudyInstanceUID=study), [(c, [EXPLICIT_LE]) for c in classes], roles, datasets)
        check("%s-style C-GET (explicit little endian only) of a compressed study brings every instance, final 0000" % style,
              sorted(received) == sorted(made) and final == 0x0000,
              "got %d of %d, final %s, failed %s" % (len(received), len(made), hex(final or 0), failed))
        for uid, (name, lossless, _) in sorted(made.items(), key=lambda kv: kv[1][0]):
            if uid not in datasets:
                continue
            ts, ds = datasets[uid]
            what = "%s-style C-GET of %s (%s)" % (style, name, str(stored[uid].file_meta.TransferSyntaxUID))
            if ts != EXPLICIT_LE:
                check(what + " arrives in explicit little endian", False, "it came in " + ts)
                continue
            if lossless:
                got, want = pixel_digest(ds), pixel_digest(stored[uid])
                check(what + " arrives decoded, pixels equal to pydicom's (sha256)", got == want, "sha256 %s, pydicom's %s" % (got[:16], want[:16]))
            else:
                a, b = ds.pixel_array.astype(numpy.int64), stored[uid].pixel_array.astype(numpy.int64)
                diff = int(numpy.abs(a - b).max()) if a.shape == b.shape else None
                check(what + " arrives decoded, pixels within %d of pydicom's" % LOSSY_TOLERANCE,
                      diff is not None and diff <= LOSSY_TOLERANCE, "shapes %s %s, largest difference %s" % (a.shape, b.shape, diff))
    undecoded_study(spec, check)


def send_study(spec, study, made, what, check):
    """Stores a study made by make_study and waits until it is archived;
    returns whether both went."""
    problems = store({**spec, "files": [p for _, _, p in made.values()]})
    check(what + " is stored", not problems, "; ".join(problems))
    if problems:
        return False
    archived = wait_archived(spec, study, made)
    check(what + " is archived", archived, "not every instance is answered by a C-FIND")
    return archived


def undecoded_study(spec, check):
    """An instance in a syntax the archive does not decode (a video syntax),
    got by a C-GET offering Explicit VR Little Endian only, is not sent and
    is listed failed, the C-GET ending A702. Without such a file in the
    corpus, a SKIP line says so."""
    name = undecoded_corpus_file(spec["corpus"])
    what = "an instance in a video syntax is listed failed"
    if name is None:
        print("%-70s SKIP %s" % (what, "the corpus has no file in a syntax the archive does not decode"))
        return
    study, made = make_study(spec, [(name, True)])
    if not send_study(spec, study, made, "the study of " + name, check):
        return
    classes = sorted({str(pydicom.dcmread(p, stop_before_pixels=True).SOPClassUID) for _, _, p in made.values()})
    received, final, failed = get(spec, ident("STUDY", StudyInstanceUID=study), [(c, [EXPLICIT_LE]) for c in classes], [])
    uid = next(iter(made))
    check(what, not received and final == 0xA702 and uid in failed, "received %d, final %s, failed %s" % (len(received), hex(final or 0), failed))
