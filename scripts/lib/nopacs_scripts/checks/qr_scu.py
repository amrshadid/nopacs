# SPDX-License-Identifier: Apache-2.0
"""Check a DIMSE receiver's Query/Retrieve service with dcmtk and pynetdicom,
against a reference filter over the files the tenant was sent.

Usage: qr-scu.py store <spec.json>    send the files to the receiver first
       qr-scu.py <spec.json>          check, once they are archived

"store" sends each file by pynetdicom on a context of exactly its SOP class
and transfer syntax, its data set read from the file and sent unchanged, so
the archive holds the file's own data set bytes. The spec is
  {"host": <address>, "port": <the receiver's port>, "aet": <its AE title>,
   "dcmtk": <the directory of dcmtk's programs>, "work": <a directory to write in>,
   "files": [<the paths of the files the tenant holds>],
   "labels": {<Study Instance UID>: <the patient label the archive gave>},
   "move": {"aet": <the listed sender's called AE title>, "port": <its port>},
   "callers": {"find": <AE>, "move": <AE>, "get": <AE>, "pynetdicom": <AE>,
               "storer": <an AE admitted to store, not to query>}}

The files were archived as received (the receiver's block allows it), so
every value the reference filter reads with pydicom is the archived one;
Patient ID is answered as the patient's label, so the reference takes it from
"labels". Each C-FIND is made by dcmtk's findscu (Study Root and Patient Root,
answers written to files with -X and read back with pydicom) and by pynetdicom,
and the matched UIDs, and each answer's values, must be the reference's. A
C-MOVE by movescu, receiving the sub-operations itself, and a C-GET by
pynetdicom proposing a context for each stored class and syntax, must bring
back every instance of a study with its data set byte for byte as the file
sent. dcmtk's getscu, which proposes one context per class of uncompressed
syntaxes, brings back every instance, one stored compressed decoded. Refusals are
checked too: a caller admitted only to store negotiates no query context, a
move to an unknown destination is A801, a series query without its study is
C000, and movescu --cancel ends a move of a study with Cancel (FE00).

Exit status 0 when everything agrees; each difference is printed.
"""
import glob
import json
import os
import re
import subprocess
import tempfile

import pydicom
from pydicom.dataset import Dataset
from pynetdicom import AE, _config, evt
from pynetdicom.sop_class import (
    PatientRootQueryRetrieveInformationModelFind,
    StudyRootQueryRetrieveInformationModelFind,
    StudyRootQueryRetrieveInformationModelGet,
)

# The attributes the reference reads, by keyword, with their level.
STUDY_KEYS = ["PatientName", "StudyDate", "StudyTime", "AccessionNumber", "StudyID", "StudyInstanceUID"]
SERIES_KEYS = ["Modality", "SeriesNumber", "SeriesInstanceUID"]
IMAGE_KEYS = ["SOPInstanceUID", "SOPClassUID", "InstanceNumber"]
DATES, TIMES, UIDS, PERSON = {"StudyDate"}, {"StudyTime"}, {"StudyInstanceUID", "SeriesInstanceUID", "SOPInstanceUID", "SOPClassUID"}, {"PatientName"}


def text(ds, kw):
    """An attribute's value as text, multiple values joined by a backslash;
    "" for none."""
    v = ds.get(kw)
    if v is None or v == "":
        return ""
    if isinstance(v, pydicom.multival.MultiValue):
        return "\\".join(str(x) for x in v)
    return str(v).strip()


def records(paths, labels):
    """One record per file: the keys of each level as the archive holds them,
    Patient ID as the patient's label, and the file's transfer syntax and the
    data set's bytes after the file meta information: the tenant was sent
    those bytes unchanged (store), archived them as received, and a retrieve
    must send them back unchanged."""
    out = []
    for p in paths:
        ds = pydicom.dcmread(p, stop_before_pixels=True)
        r = {kw: text(ds, kw) for kw in STUDY_KEYS + SERIES_KEYS + IMAGE_KEYS}
        r["PatientID"] = labels.get(r["StudyInstanceUID"], "")
        r["syntax"] = str(ds.file_meta.TransferSyntaxUID)
        with open(p, "rb") as f:
            raw = f.read()
        r["dataset"] = raw[dataset_offset(raw):]
        out.append(r)
    return out


def store(spec):
    """Sends each file to the receiver by pynetdicom on a context of exactly
    its own SOP class and transfer syntax, its data set read from the file
    and sent as it is, not decoded; returns the problems."""
    # Sent from the file in chunks, the data set is the file's bytes; read
    # and encoded again, pydicom would drop its group lengths.
    _config.STORE_SEND_CHUNKED_DATASET = True
    problems = []
    for p in spec["files"]:
        ds = pydicom.dcmread(p, stop_before_pixels=True)
        ae = AE(ae_title=spec["callers"]["storer"])
        ae.add_requested_context(str(ds.SOPClassUID), [str(ds.file_meta.TransferSyntaxUID)])
        assoc = ae.associate(spec["host"], spec["port"], ae_title=spec["aet"])
        if not assoc.is_established:
            problems.append("%s: the association was not established" % os.path.basename(p))
            continue
        status = assoc.send_c_store(p)
        assoc.release()
        if status is None or status.Status != 0x0000:
            problems.append("%s: C-STORE answered %s" % (os.path.basename(p), status))
    return problems


def dataset_offset(raw):
    """Where a Part 10 file's data set begins: after the preamble, "DICM" and
    the meta group, whose length (0002,0000) is its first element (PS3.10
    7.1)."""
    length = int.from_bytes(raw[140:144], "little")
    return 144 + length


def matches(kw, query, stored):
    """Whether a stored value matches one key of a query (PS3.4 C.2.2.2):
    universal, list of UIDs, range of dates or times, wildcard, or a single
    value, a person's name without regard to case; a stored value of several
    matches when one does."""
    if query == "" or query == "*":
        return True
    if kw in PERSON:
        query, stored = query.lower(), stored.lower()
    values = [stored] if kw in UIDS else stored.split("\\")
    if kw in UIDS:
        return stored in query.split("\\")
    if (kw in DATES or kw in TIMES) and "-" in query:
        lo, hi = query.split("-", 1)
        norm = (lambda s: s.replace(":", "").ljust(6, "0")[:6]) if kw in TIMES else (lambda s: s)
        return any(v and (not lo or norm(v) >= norm(lo)) and (not hi or norm(v) <= norm(hi)) for v in values)
    if "*" in query or "?" in query:
        pattern = "^" + "".join(".*" if c == "*" else "." if c == "?" else re.escape(c) for c in query) + "$"
        return any(re.match(pattern, v, re.S) for v in values)
    if kw in TIMES:
        return any(v.replace(":", "").ljust(6, "0")[:6] == query.ljust(6, "0")[:6] for v in values)
    return query in values


def reference(recs, level, keys):
    """The unique keys of the rows of level a query matches, by the reference
    filter."""
    unique = {"PATIENT": "PatientID", "STUDY": "StudyInstanceUID", "SERIES": "SeriesInstanceUID", "IMAGE": "SOPInstanceUID"}[level]
    found = set()
    for r in recs:
        # A study's modalities are those of its series: a study matches
        # ModalitiesInStudy when one of its files' Modality does.
        if all(matches(kw, v, r.get("Modality" if kw == "ModalitiesInStudy" else kw, "")) for kw, v in keys.items()):
            found.add(r[unique])
    return sorted(found)


def findscu(spec, model, level, keys, aet, extra=()):
    """Runs findscu and returns its exit status, its output, and the answers
    it extracted, read back with pydicom."""
    out = tempfile.mkdtemp(dir=spec["work"])
    args = [os.path.join(spec["dcmtk"], "findscu"), model, "-aet", aet, "-aec", spec["aet"], "-X", "-od", out, *extra,
            "-k", "QueryRetrieveLevel=" + level]
    for kw, v in keys.items():
        args += ["-k", "%s=%s" % (kw, v)]
    # Return keys of the query's own level only: a hierarchical query holds
    # no key of a level above but its unique key (PS3.4 C.4.1.2.1).
    for kw in ["StudyInstanceUID", "SeriesInstanceUID", "SOPInstanceUID", "PatientID", "PatientName", "StudyDate", "Modality",
               "NumberOfStudyRelatedInstances"]:
        if kw not in keys and own_level(kw, model == "-S") == level_rank(level):
            args += ["-k", kw]
    args += [spec["host"], str(spec["port"])]
    p = subprocess.run(args, capture_output=True, text=True, timeout=120)
    answers = [pydicom.dcmread(f) for f in sorted(glob.glob(os.path.join(out, "rsp*.dcm")))]
    return p.returncode, p.stdout + p.stderr, answers


def level_rank(level):
    """A level's depth from the patient."""
    return {"PATIENT": 0, "STUDY": 1, "SERIES": 2, "IMAGE": 3}[level]


def own_level(kw, study_root):
    """The depth of the level an attribute is a key of in a model: Study Root
    has no patient level, and holds the patient's attributes at the study's
    (PS3.4 C.6.2.1.2)."""
    if study_root and kw in ("PatientID", "PatientName"):
        return 1
    return level_of(kw)


def level_of(kw):
    """The depth of the level an attribute belongs to."""
    if kw in ("PatientID", "PatientName"):
        return 0
    if kw in STUDY_KEYS or kw == "NumberOfStudyRelatedInstances":
        return 1
    if kw in SERIES_KEYS:
        return 2
    return 3


def answers_agree(recs, level, answers):
    """The differences between each answer's values and the reference's for
    the row its unique key names."""
    problems = []
    unique = {"PATIENT": "PatientID", "STUDY": "StudyInstanceUID", "SERIES": "SeriesInstanceUID", "IMAGE": "SOPInstanceUID"}[level]
    for a in answers:
        row = next((r for r in recs if r[unique] == text(a, unique)), None)
        if row is None:
            problems.append("an answer names %s %s the tenant does not hold" % (unique, text(a, unique)))
            continue
        for kw in ["PatientID", "StudyInstanceUID", "StudyDate", "PatientName", "Modality", "SeriesInstanceUID", "SOPInstanceUID"]:
            if kw in a and level_of(kw) <= level_rank(level) and text(a, kw) != row[kw]:
                problems.append("%s of %s %s: answered %r, the file holds %r" % (kw, unique, row[unique], text(a, kw), row[kw]))
        if text(a, "QueryRetrieveLevel") != level:
            problems.append("an answer's QueryRetrieveLevel is %r, not %s" % (text(a, "QueryRetrieveLevel"), level))
    return problems


def pynetdicom_find(spec, model, level, keys):
    """C-FIND by pynetdicom: the statuses and the answers."""
    ae = AE(ae_title=spec["callers"]["pynetdicom"])
    ae.add_requested_context(model)
    assoc = ae.associate(spec["host"], spec["port"], ae_title=spec["aet"])
    if not assoc.is_established:
        return None, [], ["pynetdicom: the association was not established"]
    ds = Dataset()
    ds.QueryRetrieveLevel = level
    for kw, v in keys.items():
        setattr(ds, kw, v)
    study_root = model is StudyRootQueryRetrieveInformationModelFind
    for kw in ["StudyInstanceUID", "SeriesInstanceUID", "SOPInstanceUID", "PatientID"]:
        if kw not in keys and own_level(kw, study_root) == level_rank(level):
            setattr(ds, kw, "")
    statuses, answers = [], []
    for status, ident in assoc.send_c_find(ds, model):
        if status is None:
            break
        statuses.append(status.Status)
        if ident is not None and status.Status in (0xFF00, 0xFF01):
            answers.append(ident)
    assoc.release()
    return statuses, answers, []


def main(argv):
    if len(argv) == 2 and argv[0] == "store":
        with open(argv[1]) as f:
            spec = json.load(f)
        problems = store(spec)
        for p in problems:
            print("DIFFER", p)
        print("%d files sent; %d differ" % (len(spec["files"]), len(problems)))
        return 1 if problems else 0
    with open(argv[0]) as f:
        spec = json.load(f)
    recs = records(spec["files"], spec["labels"])
    one = recs[0]
    problems = []

    def check(name, ok, why=""):
        print("%-60s %s" % (name, "ok" if ok else "DIFFER " + why))
        if not ok:
            problems.append("%s: %s" % (name, why))

    queries = [
        ("-S", "STUDY", {}),
        ("-S", "STUDY", {"StudyDate": "19000101-20991231"}),
        ("-S", "STUDY", {"StudyDate": "-20040101"}),
        ("-S", "STUDY", {"PatientID": one["PatientID"]}),
        ("-S", "STUDY", {"PatientName": one["PatientName"].lower() or "*"}),
        ("-S", "STUDY", {"PatientName": (one["PatientName"][:3] + "*") if one["PatientName"] else "*"}),
        ("-S", "STUDY", {"StudyInstanceUID": "\\".join(sorted({r["StudyInstanceUID"] for r in recs})[:2])}),
        ("-S", "SERIES", {"StudyInstanceUID": one["StudyInstanceUID"]}),
        ("-S", "SERIES", {"StudyInstanceUID": one["StudyInstanceUID"], "Modality": one["Modality"]}),
        ("-S", "IMAGE", {"StudyInstanceUID": one["StudyInstanceUID"], "SeriesInstanceUID": one["SeriesInstanceUID"]}),
        ("-S", "STUDY", {"StudyTime": "0000-1200"}),
        ("-S", "STUDY", {"ModalitiesInStudy": "CT"}),
        ("-P", "PATIENT", {}),
        ("-P", "PATIENT", {"PatientID": one["PatientID"]}),
        ("-P", "STUDY", {"PatientID": one["PatientID"]}),
    ]
    with_accession = next((r for r in recs if r["AccessionNumber"]), None)
    if with_accession:
        queries.append(("-S", "STUDY", {"AccessionNumber": with_accession["AccessionNumber"]}))
    with_id = next((r for r in recs if r["StudyID"]), None)
    if with_id:
        queries.append(("-S", "STUDY", {"StudyID": with_id["StudyID"]}))
    models = {"-S": StudyRootQueryRetrieveInformationModelFind, "-P": PatientRootQueryRetrieveInformationModelFind}
    for model, level, keys in queries:
        name = "findscu %s %s %s" % (model, level, ",".join(sorted(keys)) or "(all)")
        code, out, answers = findscu(spec, model, level, keys, spec["callers"]["find"])
        unique = {"PATIENT": "PatientID", "STUDY": "StudyInstanceUID", "SERIES": "SeriesInstanceUID", "IMAGE": "SOPInstanceUID"}[level]
        got, want = sorted({text(a, unique) for a in answers}), reference(recs, level, keys)
        check(name, code == 0 and got == want, "found %s, the reference %s; %s" % (got, want, out[-300:] if code else ""))
        for p in answers_agree(recs, level, answers):
            check(name + " values", False, p)
        statuses, pans, perr = pynetdicom_find(spec, models[model], level, keys)
        pgot = sorted({text(a, unique) for a in pans})
        check("pynetdicom " + name[8:], not perr and pgot == want and statuses and statuses[-1] == 0x0000,
              "found %s, the reference %s, statuses %s %s" % (pgot, want, statuses, perr))

    # A key no search attribute holds is answered empty, each match FF01
    # (PS3.4 C.2.2.1.2).
    statuses, pans, perr = pynetdicom_find(spec, StudyRootQueryRetrieveInformationModelFind, "STUDY", {"ReferringPhysicianName": "Z*"})
    check("pynetdicom an optional key not matched is FF01", not perr and statuses and all(s == 0xFF01 for s in statuses[:-1]) and len(pans) > 0,
          "statuses %s" % statuses)

    # A series query without its study is relational (PS3.4 C.4.1.2.3),
    # which is not negotiated: Unable to process (C000), as dcmqrscp answers.
    statuses, _, perr = pynetdicom_find(spec, StudyRootQueryRetrieveInformationModelFind, "SERIES", {"Modality": one["Modality"]})
    check("a series query without its study is C000", not perr and statuses and statuses[-1] == 0xC000, "statuses %s" % statuses)

    # C-CANCEL (PS3.4 C.4.2.3.1): movescu cancels a move of the largest
    # study after its first pending response, while the sub-operations are
    # still being sent; the move ends Cancel (FE00) with the rest not sent.
    # (A C-FIND of a tenant this small is answered whole before a cancel
    # can reach it, so its cancel is not a check here.)
    counts = {}
    for r in recs:
        counts[r["StudyInstanceUID"]] = counts.get(r["StudyInstanceUID"], 0) + 1
    big = max(counts, key=counts.get)
    cancel_dir = tempfile.mkdtemp(dir=spec["work"])
    p = subprocess.run([os.path.join(spec["dcmtk"], "movescu"), "-v", "-S", "-aet", spec["callers"]["move"], "-aec", spec["aet"],
                        "-aem", spec["move"]["aet"], "+P", str(spec["move"]["port"]), "-od", cancel_dir, "--cancel", "1",
                        "-k", "QueryRetrieveLevel=STUDY", "-k", "StudyInstanceUID=" + big, spec["host"], str(spec["port"])],
                       capture_output=True, text=True, timeout=180)
    said = (p.stdout + p.stderr).lower().replace(" ", "")
    moved = len(glob.glob(os.path.join(cancel_dir, "*")))
    check("movescu --cancel 1 ends with Cancel, the rest not sent (%d instances)" % counts[big],
          counts[big] >= 4 and ("0xfe00" in said or "terminatedduetocancel" in said) and moved < counts[big],
          "%d of %d sent; %s" % (moved, counts[big], (p.stdout + p.stderr)[-400:]))

    # A caller admitted only to store negotiates no query context.
    code, out, _ = findscu(spec, "-S", "STUDY", {}, spec["callers"]["storer"])
    check("a caller admitted only to store cannot query", code != 0 and ("no acceptable presentation contexts" in out.lower() or "rejected" in out.lower()),
          out[-300:])

    # C-MOVE to the listed sender, received by movescu itself.
    study = one["StudyInstanceUID"]
    want = sorted(r["SOPInstanceUID"] for r in recs if r["StudyInstanceUID"] == study)
    got_dir = tempfile.mkdtemp(dir=spec["work"])
    p = subprocess.run([os.path.join(spec["dcmtk"], "movescu"), "-S", "-aet", spec["callers"]["move"], "-aec", spec["aet"],
                        "-aem", spec["move"]["aet"], "+P", str(spec["move"]["port"]), "+B", "-od", got_dir,
                        "-k", "QueryRetrieveLevel=STUDY", "-k", "StudyInstanceUID=" + study, spec["host"], str(spec["port"])],
                       capture_output=True, text=True, timeout=180)
    received = {}
    for f in glob.glob(os.path.join(got_dir, "*")):
        ds = pydicom.dcmread(f)
        with open(f, "rb") as fh:
            raw = fh.read()
        received[text(ds, "SOPInstanceUID")] = raw[dataset_offset(raw):]
    check("movescu C-MOVE of a study brings every instance", p.returncode == 0 and sorted(received) == want,
          "got %s, want %s; %s" % (sorted(received), want, (p.stdout + p.stderr)[-400:]))
    for r in recs:
        if r["SOPInstanceUID"] in received:
            check("movescu instance %s is the file sent, byte for byte" % r["SOPInstanceUID"][-16:], received[r["SOPInstanceUID"]] == r["dataset"],
                  differs(received[r["SOPInstanceUID"]], r["dataset"]))

    p = subprocess.run([os.path.join(spec["dcmtk"], "movescu"), "-S", "-aet", spec["callers"]["move"], "-aec", spec["aet"],
                        "-aem", "NOWHERE", "-k", "QueryRetrieveLevel=STUDY", "-k", "StudyInstanceUID=" + study, spec["host"], str(spec["port"])],
                       capture_output=True, text=True, timeout=60)
    said = (p.stdout + p.stderr).lower()
    check("a move to an unknown destination is A801", "0xa801" in said or "movedestinationunknown" in said, said[-300:])
    # The refusal carries an Error Comment (0000,0902) beside the
    # sub-operation counts; PS3.5 7.1 orders a command's elements by tag,
    # and dcmtk warns when they are not.
    check("the A801 response's command elements are in ascending tag order",
          "not in ascending tag order" not in said, said[-300:])

    # C-GET by pynetdicom, a context for each stored class and syntax.
    problems += pynetdicom_get(spec, recs, check)

    # dcmtk's getscu proposes one context per class, of uncompressed
    # syntaxes: every instance arrives, one stored in another syntax decoded.
    get_dir = tempfile.mkdtemp(dir=spec["work"])
    every = sorted({r["StudyInstanceUID"] for r in recs})
    for st in every:
        subprocess.run([os.path.join(spec["dcmtk"], "getscu"), "-S", "-aet", spec["callers"]["get"], "-aec", spec["aet"], "-od", get_dir,
                        "-k", "QueryRetrieveLevel=STUDY", "-k", "StudyInstanceUID=" + st, spec["host"], str(spec["port"])],
                       capture_output=True, text=True, timeout=180)
    got = set()
    for f in glob.glob(os.path.join(get_dir, "*")):
        got.add(text(pydicom.dcmread(f, stop_before_pixels=True), "SOPInstanceUID"))
    every_instance = {r["SOPInstanceUID"] for r in recs}
    check("getscu brings every instance, those in another syntax decoded", got == every_instance,
          "got %d of %d" % (len(got), len(every_instance)))

    for p in problems:
        print("DIFFER", p)
    print("%d files, %d studies; %d differ" % (len(recs), len(every), len(problems)))
    return 1 if problems else 0


def pynetdicom_get(spec, recs, check):
    """C-GET of every study by pynetdicom, proposing a context for each
    (SOP class, transfer syntax) pair the files are stored in with the SCP
    role (PS3.7 D.3.3.4): every instance arrives as the file sent."""
    received = {}

    def on_store(event):
        received[event.request.AffectedSOPInstanceUID] = event.request.DataSet.getvalue()
        return 0x0000

    ae = AE(ae_title=spec["callers"]["pynetdicom"])
    ae.add_requested_context(StudyRootQueryRetrieveInformationModelGet)
    roles = []
    for cls, ts in sorted({(r["SOPClassUID"], r["syntax"]) for r in recs}):
        ae.add_requested_context(cls, [ts])
    for cls in sorted({r["SOPClassUID"] for r in recs}):
        roles.append(build_role(cls))
    assoc = ae.associate(spec["host"], spec["port"], ae_title=spec["aet"], ext_neg=roles, evt_handlers=[(evt.EVT_C_STORE, on_store)])
    if not assoc.is_established:
        check("pynetdicom C-GET association", False, "not established")
        return []
    final = []
    for st in sorted({r["StudyInstanceUID"] for r in recs}):
        ds = Dataset()
        ds.QueryRetrieveLevel = "STUDY"
        ds.StudyInstanceUID = st
        for status, _ in assoc.send_c_get(ds, StudyRootQueryRetrieveInformationModelGet):
            if status is not None and status.Status not in (0xFF00, 0xFF01):
                final.append(status.Status)
    assoc.release()
    want = sorted(r["SOPInstanceUID"] for r in recs)
    check("pynetdicom C-GET of every study brings every instance", sorted(received) == want and all(s == 0 for s in final),
          "got %d of %d, final statuses %s" % (len(received), len(want), [hex(s) for s in final]))
    for r in recs:
        if r["SOPInstanceUID"] in received:
            check("pynetdicom C-GET instance %s is the file sent" % r["SOPInstanceUID"][-16:], received[r["SOPInstanceUID"]] == r["dataset"],
                  differs(received[r["SOPInstanceUID"]], r["dataset"]))
    return []


def differs(got, want):
    """Where two data sets' bytes part: their lengths and the first offset at
    which they differ."""
    at = next((i for i, (a, b) in enumerate(zip(got, want)) if a != b), min(len(got), len(want)))
    return "the data set differs: %d bytes received, %d sent, first differing at %d (%r against %r)" % (
        len(got), len(want), at, got[at:at + 8], want[at:at + 8])


def build_role(cls):
    """An SCP/SCU role selection item asking for the SCP role of a storage
    class, as a C-GET requestor must (PS3.4 C.4.3.1)."""
    from pynetdicom.pdu_primitives import SCP_SCU_RoleSelectionNegotiation
    role = SCP_SCU_RoleSelectionNegotiation()
    role.sop_class_uid = cls
    role.scu_role = False
    role.scp_role = True
    return role
