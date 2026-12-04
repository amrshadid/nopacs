# SPDX-License-Identifier: Apache-2.0
"""What the proof of kinds of imaging does to files and to what it reads of
them, apart from any check: the copy of a corpus file sent to one receiver
(its UIDs made new, together across the files that refer to each other, so
no two receivers meet the same instance; values planted where a profile
must find them; a number that tells the file again once its UIDs are
remapped), and the pairing of what was sent with what was archived by the
elements of both, which pydicom reads. Plain functions; nothing here imports
NoPACs' code.
"""

import hashlib
import os

from pydicom import dcmread
from pydicom.dataset import Dataset
from pydicom.sequence import Sequence
from pydicom.uid import ExplicitVRLittleEndian, ImplicitVRLittleEndian

from nopacs_scripts.corpusbuild import uid
from nopacs_scripts.deid import registered, walk

# The values planted in every file's copy, each looked for in what a
# de-identifying receiver archived. They stand at the top level and, in a
# sequence, below it.
PLANTED = {
    "PatientBirthDate": "19590408",
    "AccessionNumber": "KNDACC7741",
    "InstitutionName": "Kindsham Memorial Clinic",
    "ReferringPhysicianName": "Referwell^Doctora",
    "OperatorsName": "Operatus^Techna",
}
NESTED_ID = "KNDOTHER55021"
NESTED_PROCEDURE = "KNDREQ9087"
NESTED_NAME = "Nestwell^Scheduler"
PRIVATE_CREATOR = "KINDS PRIVATE"
PRIVATE_NAME = "Privatus Kindsworth"


def element_path(parents, e):
    """The path of an element as a string: sequence tags and item numbers,
    then its tag."""
    return "/".join(parents + ["%08X" % int(e.tag)])


def walk_paths(ds, parents=()):
    """{path: element} of every element of ds at any depth (the item
    number is part of the path), pixel data left out."""
    out = {}
    for e in ds:
        if e.tag == 0x7FE00010:
            continue
        out[element_path(list(parents), e)] = e
        if e.VR == "SQ" and e.value:
            for i, item in enumerate(e.value):
                out.update(walk_paths(item, tuple(parents) + ("%08X[%d]" % (int(e.tag), i),)))
    return out


def values_of(e):
    """An element's values as a list of strings, [] for what has no text
    form (a sequence, binary data, an empty value)."""
    if e.VR in ("SQ", "OB", "OW", "OD", "OF", "OL", "OV", "UN") or e.value is None or e.value == "":
        return []
    return [str(v) for v in (e.value if e.VM > 1 else [e.value])]


def _has_meta(ds):
    return "TransferSyntaxUID" in ds.file_meta


def read_part10_or_not(path):
    """A file as pydicom reads it, with force, and whether it had a file
    meta group (PS3.10 7.1): False for a data set stored alone."""
    with open(path, "rb") as f:
        head = f.read(132)
    ds = dcmread(path, force=True)
    return ds, head[128:132] == b"DICM"


def remap_uids(ds, mapping):
    """Replaces, at any depth, every UI value that is a key of mapping by
    its new value; the file meta's media storage UID follows the SOP
    Instance UID."""
    for e in walk(ds):
        if e.VR != "UI" or e.value in (None, ""):
            continue
        if e.VM > 1:
            e.value = [mapping.get(str(v), str(v)) for v in e.value]
        elif str(e.value) in mapping:
            e.value = mapping[str(e.value)]
    if hasattr(ds, "file_meta") and "MediaStorageSOPInstanceUID" in ds.file_meta:
        ds.file_meta.MediaStorageSOPInstanceUID = ds.SOPInstanceUID


def collect_uids(datasets):
    """Every UI value of the data sets that is not in a public registry,
    in the order first met."""
    seen = {}
    for ds in datasets:
        for e in walk(ds):
            if e.VR == "UI" and e.value not in (None, ""):
                for v in (e.value if e.VM > 1 else [e.value]):
                    v = str(v).strip(" \x00")
                    if v and not registered(v):
                        seen.setdefault(v, True)
    return list(seen)


def plant(ds, label, keep_names=False):
    """Plants the values every file carries: a patient of the kind's own
    (unless keep_names, for a file whose own names are the test), the
    planted top-level values, a patient ID and a procedure inside
    sequences, and a private block holding a name."""
    if not keep_names or not str(ds.get("PatientID", "")).strip():
        ds.PatientID = "KINDS-" + label
    if not keep_names or not str(ds.get("PatientName", "")).strip():
        # A name no word of the file (a modality, a code) can equal.
        ds.PatientName = "Kindsford^Q%s" % hashlib.sha1(label.encode()).hexdigest()[:8]
    if not keep_names:
        # Identifiers a public file fills with words other values repeat
        # ("NONE", a trial's name) would make a de-identifying receiver hold
        # the file for a word found again; each is a value of its own here.
        for kw in ("StudyID", "ClinicalTrialProtocolID", "ClinicalTrialSubjectID", "ClinicalTrialSiteID", "ClinicalTrialSponsorName",
                   "ClinicalTrialSiteName", "ClinicalTrialProtocolName", "OtherPatientIDs"):
            if str(ds.get(kw, "")).strip():
                setattr(ds, kw, "KND%s%s" % (kw[:6].upper(), hashlib.sha1((label + kw).encode()).hexdigest()[:6].upper()))
    for k, v in PLANTED.items():
        setattr(ds, k, v)
    other = Dataset()
    other.PatientID = NESTED_ID
    other.IssuerOfPatientID = "KINDSHAM ISSUER"
    ds.OtherPatientIDsSequence = Sequence([other])
    req = Dataset()
    req.RequestedProcedureID = NESTED_PROCEDURE
    req.ScheduledPerformingPhysicianName = NESTED_NAME
    ds.RequestAttributesSequence = Sequence([req])
    block = ds.private_block(0x0011, PRIVATE_CREATOR, create=True)
    block.add_new(0x10, "LO", PRIVATE_NAME)


ENHANCED_MR = "1.2.840.10008.5.1.4.1.1.4.1"


def plant_groups(ds):
    """Gives an Enhanced MR image that has no functional groups (the public
    one has none) a Per-Frame Functional Groups Sequence, each frame's item
    holding a Frame Acquisition and a Frame Reference date time and a
    Derivation Image whose Source Image is the instance itself, so the
    dates and UIDs de-identification must treat inside items are there."""
    if str(ds.get("SOPClassUID", "")) != ENHANCED_MR or "PerFrameFunctionalGroupsSequence" in ds:
        return
    day = str(ds.get("StudyDate", "") or "20240101")
    items = []
    for i in range(int(ds.get("NumberOfFrames", 1) or 1)):
        content = Dataset()
        content.FrameAcquisitionDateTime = "%s10%02d00" % (day, i % 60)
        content.FrameReferenceDateTime = "%s10%02d30" % (day, i % 60)
        source = Dataset()
        source.ReferencedSOPClassUID, source.ReferencedSOPInstanceUID = ds.SOPClassUID, ds.SOPInstanceUID
        derivation = Dataset()
        derivation.SourceImageSequence = Sequence([source])
        item = Dataset()
        item.FrameContentSequence = Sequence([content])
        item.DerivationImageSequence = Sequence([derivation])
        items.append(item)
    ds.PerFrameFunctionalGroupsSequence = Sequence(items)


def variant(sources, tag, out_dir, first_number, plant_values=True, force_meta=False, label="FILE", keep_names=False):
    """Copies of the source files for one receiver: every UID not in a
    public registry made new (the same new UID for the same old one across
    all the files, so files that name each other still do), the values
    planted, and Instance Number first_number + i, which a de-identifying
    receiver keeps and so tells each archived file again.

    Returns a list of dicts, one per source: path, source, number, whether
    the copy has a file meta group, and the old and new SOP Instance UIDs.
    The patient is the kind's (label): its name and ID are replaced unless
    keep_names. A source stored as a bare data set stays one, unless force_meta gives
    it a file meta group (a way in that needs a Part 10 file)."""
    os.makedirs(out_dir, exist_ok=True)
    read = [read_part10_or_not(s) for s in sources]
    olds = collect_uids([ds for ds, _ in read])
    mapping = {o: uid("variant|%s|%s" % (tag, o)) for o in olds}
    out, seen = [], set()
    for i, (src, (ds, meta)) in enumerate(zip(sources, read)):
        old_sop = str(ds.SOPInstanceUID)
        remap_uids(ds, mapping)
        if str(ds.SOPInstanceUID) in seen:
            # Files that are one instance in other encodings share a SOP
            # Instance UID; here each is an instance of its own.
            ds.SOPInstanceUID = uid("variant|%s|%s|file %d" % (tag, old_sop, i))
            if hasattr(ds, "file_meta") and "MediaStorageSOPInstanceUID" in ds.file_meta:
                ds.file_meta.MediaStorageSOPInstanceUID = ds.SOPInstanceUID
        seen.add(str(ds.SOPInstanceUID))
        if plant_values:
            plant(ds, label.upper(), keep_names)
            plant_groups(ds)
        ds.InstanceNumber = first_number + i
        path = os.path.join(out_dir, "%03d-%s" % (i, os.path.basename(src)))
        if not meta and force_meta:
            ds.file_meta.TransferSyntaxUID = ImplicitVRLittleEndian if ds.is_implicit_VR else ExplicitVRLittleEndian
            ds.file_meta.MediaStorageSOPClassUID, ds.file_meta.MediaStorageSOPInstanceUID = ds.SOPClassUID, ds.SOPInstanceUID
            meta = True
        if meta:
            ds.save_as(path, enforce_file_format=True)
        else:
            ds.save_as(path, enforce_file_format=False)
        out.append({"path": path, "source": src, "number": first_number + i, "meta": meta, "old_sop": old_sop,
                    "sop": str(ds.SOPInstanceUID), "class": str(ds.SOPClassUID),
                    "syntax": str(ds.file_meta.get("TransferSyntaxUID", ImplicitVRLittleEndian if ds.is_implicit_VR else ExplicitVRLittleEndian))})
    return out


def pairs(sent, archived):
    """The elements a sent file and an archived one both hold, by path: a
    list of (path, sent element, archived element). An element a profile
    removed has no pair; an item that moved has none either."""
    a, b = walk_paths(sent), walk_paths(archived)
    return [(p, a[p], b[p]) for p in a if p in b]


def sha256(b):
    """The SHA-256 of bytes, in lowercase hexadecimal."""
    return hashlib.sha256(b).hexdigest()
