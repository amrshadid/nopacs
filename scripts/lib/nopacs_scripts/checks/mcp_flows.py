# SPDX-License-Identifier: Apache-2.0
"""The reading and file tools of "nopacs mcp" against a real server, spoken
to as an assistant's host speaks, and each answer compared with what an
outside tool says.

The caller (mcp_changes) starts the installation, makes a tenant with a
de-identifying STOW-RS receiver that lists a masked key, and calls run() with
a "nopacs mcp --folder" process of that key. Then:

  - search: search_attributes, and search with a condition across levels
    (has, every), a date range, text folding, a facet with a count and an
    order; every answer's rows, count and facet equal those of
    "nopacs search --json" for the same condition under the same key;
  - download_data: a preview that writes nothing, then the confirmed call
    into the folder; every file written is read with pydicom and has the
    SHA-256 of the file "nopacs dataset download" fetches into another
    folder; a name with "..", an absolute name, a name with a separator, a
    name that exists and a reused token are refused, and leave no file;
  - upload_files: pydicom's test files in a subfolder (one with no
    extension, one in a nested folder, a text file, a cut file and a link to
    a file outside the folder); the preview sends nothing and counts what is
    left out by reason; the confirmed call stores the files; the archive
    holds exactly those instances (the pixels' SHA-256, read with pydicom,
    after downloading them), and nothing of the link's target; a path with
    ".." and a link leading out of the folder are refused;
  - upload_selection: a disc made by dcmtk's dcmmkdir; dicomdir_tree answers
    the tree and its counts equal those of the DICOMDIR read with pydicom; one
    study is uploaded by its ordinal and the archive holds exactly its
    instances (pixels' SHA-256), none of the others;
  - the hand-over: a command no tool runs (sender create) answers its exact
    command line from command_help.

The receiver de-identifies, as a masked key may only upload through one, and
it replaces every UID by a keyed remapping: so an archived instance is told
from the file it came from by what the profile keeps, the pixels' SHA-256,
and its SOP Instance UID is checked to be a new one, never the file's.
"""

import hashlib
import json
import os
import shutil
import subprocess
import time

from nopacs_scripts.report import failing

fail = failing("FAIL: ", stdout=True)

# The profile of the receiver the masked key uploads through: PS3.15 Annex
# E's Basic Profile with its Retain Longitudinal Temporal Information with
# Full Dates and Clean Descriptors options, so a study's date and its
# descriptions stay searchable.
SEARCHABLE = '{"bases": ["annex-e/basic:2026d", "annex-e/retain-longitudinal-full-dates:2026d", "annex-e/clean-descriptors:2026d"]}'

# Studies the search steps run on: (patient, study date, study description,
# [(modality, series description, instances)]). "Tête" carries an accent so
# that folding is told from an exact match.
STUDIES = [
    ("P1", "20240115", "Tête", [("CT", "Head", 2), ("MR", "T1", 1)]),
    ("P1", "20240620", "Thorax", [("CT", "Chest", 2)]),
    ("P2", "20250301", "Abdomen", [("MR", "Liver", 2)]),
    ("P2", "20250910", "Tete", [("CT", "Head", 1)]),
]


def ok(what):
    print("ok   " + what)


class Flow:
    """What the steps share: the programs, the server, the masked key, the
    tenant, the folder the assistant was started with and the tools' answers."""

    def __init__(self, cli, server, key_file, tenant, folder, corpus, dcmtk, session, work):
        self.cli, self.server, self.key_file, self.tenant = cli, server, key_file, tenant
        self.folder, self.corpus, self.dcmtk, self.s, self.work = folder, corpus, dcmtk, session, work
        self.said = []  # every value the standard error of the assistant's process must not hold

    def run(self, *args, timeout=120):
        """Runs the command line as the masked key and returns its completed process."""
        out = subprocess.run([self.cli, "--server", self.server, "--key-file", self.key_file, *args],
                             capture_output=True, text=True, timeout=timeout)
        return out

    def doc(self, *args, timeout=120):
        """The JSON of a command of the command line run as the masked key. A command that writes its answer
        in parts (a search with a facet writes the facet after the rows) writes more than one document: they
        are merged."""
        out = self.run(*args, "--json", timeout=timeout)
        if out.returncode != 0:
            fail("nopacs %s: exit %d: %s" % (" ".join(args), out.returncode, out.stderr.strip()))
        merged, rest, decoder = {}, out.stdout.strip(), json.JSONDecoder()
        while rest:
            part, end = decoder.raw_decode(rest)
            merged.update(part)
            rest = rest[end:].lstrip()
        return merged

    def refused(self, name, args, *words):
        """Calls a tool that must be refused with a message holding every word; returns the message."""
        text, is_err = self.s.tool(name, args)
        if not is_err or any(w not in text for w in words):
            fail("%s %s: wanted a refusal with %s, got error=%s: %s" % (name, json.dumps(args), words, is_err, text[:400]))
        return text

    def call(self, name, args):
        """Calls a tool that must answer, and returns its JSON."""
        return self.s.doc(name, args)


def sha256_of(path):
    """The SHA-256 of a file, in hexadecimal."""
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def tree_files(root):
    """The files under root, each by its path below root with '/'."""
    out = []
    for base, _, names in os.walk(root):
        for n in names:
            out.append(os.path.relpath(os.path.join(base, n), root).replace(os.sep, "/"))
    return sorted(out)


def synthetic(path, patient, study_uid, series_uid, date, description, modality, series_description, number):
    """Writes a small synthetic image (a two by two CT or MR slice)."""
    from pydicom.dataset import Dataset, FileMetaDataset
    from pydicom.uid import CTImageStorage, ExplicitVRLittleEndian, MRImageStorage, generate_uid

    storage = CTImageStorage if modality == "CT" else MRImageStorage
    meta = FileMetaDataset()
    meta.MediaStorageSOPClassUID = storage
    meta.MediaStorageSOPInstanceUID = generate_uid()
    meta.TransferSyntaxUID = ExplicitVRLittleEndian
    ds = Dataset()
    ds.file_meta = meta
    ds.SOPClassUID, ds.SOPInstanceUID = storage, meta.MediaStorageSOPInstanceUID
    ds.StudyInstanceUID, ds.SeriesInstanceUID = study_uid, series_uid
    ds.PatientName, ds.PatientID = "Synthetic^" + patient, patient
    ds.Modality, ds.StudyDate = modality, date
    # A CT or MR image that names no body part may be a slice of a head, whose
    # pixels a masked key is refused until it is defaced; these are not.
    ds.BodyPartExamined = "CHEST" if modality == "CT" else "KNEE"
    ds.StudyDescription, ds.SeriesDescription = description, series_description
    ds.SeriesNumber, ds.InstanceNumber = 1, number
    ds.Rows = ds.Columns = 2
    ds.SamplesPerPixel, ds.PhotometricInterpretation = 1, "MONOCHROME2"
    ds.BitsAllocated = ds.BitsStored = 16
    ds.HighBit, ds.PixelRepresentation = 15, 0
    ds.PixelData = bytes([number * 7 % 256] * 8)
    try:
        ds.save_as(path, enforce_file_format=True)  # pydicom 3
    except TypeError:
        ds.is_little_endian, ds.is_implicit_VR = True, False  # pydicom 2
        ds.save_as(path, write_like_original=False)


def seed(flow):
    """Archives the synthetic studies through the receiver, as the masked key, with the command line."""
    from pydicom.uid import generate_uid

    src = os.path.join(flow.work, "seed")
    os.makedirs(src)
    for i, (patient, date, description, series) in enumerate(STUDIES):
        study = generate_uid()
        for j, (modality, sdesc, count) in enumerate(series):
            uid = generate_uid()
            for n in range(1, count + 1):
                synthetic(os.path.join(src, "s%d-%d-%d.dcm" % (i, j, n)), patient, study, uid, date, description, modality, sdesc, n)
    out = flow.run("upload", flow.tenant, src, "--json", timeout=300)
    if out.returncode != 0:
        fail("seeding the archive: exit %d: %s %s" % (out.returncode, out.stdout[-400:], out.stderr[-400:]))
    total = sum(count for _, _, _, series in STUDIES for _, _, count in series)
    if instance_count(flow) != total:
        fail("seeding: the archive holds %d instances, want %d" % (instance_count(flow), total))
    shutil.rmtree(src)
    ok("seeded %d studies (%d instances, 2 patients) through the de-identifying receiver" % (len(STUDIES), total))


def instance_rows(flow):
    """Every instance row of the tenant, from the command line."""
    return flow.doc("search", flow.tenant, "--level", "instance", "--all").get("instances", [])


def instance_count(flow):
    """How many instances the tenant holds."""
    return len(instance_rows(flow))


def wait_for_instances(flow, want, what):
    """Waits until the tenant holds want instances (a reception settles after its quiet period)."""
    for _ in range(120):
        if instance_count(flow) >= want:
            return
        time.sleep(0.5)
    fail("%s: the archive holds %d instances, want %d" % (what, instance_count(flow), want))


LEVELS = {"patient": "patients", "study": "studies", "series": "series", "instance": "instances"}


def plain(value):
    """A row as the tool and the command line share it: the command line writes every member its protocol
    message has, with a false, an empty text or a zero where the tool leaves the member out, so those are dropped
    from both before they are compared."""
    if isinstance(value, dict):
        return {k: plain(v) for k, v in value.items() if v not in (False, "", "0", 0, None, [], {})}
    if isinstance(value, list):
        return [plain(v) for v in value]
    return value


def compare_search(flow, label, condition, level, expect=None, count=False, facet=None, order=None):
    """Runs a search through the tool and through the command line under the same key and requires the
    same rows in the same order, the same count and the same facet. expect, when given, is how many rows
    the condition must find, which a comparison of two empty answers would not prove. Returns the tool's answer."""
    args = {"tenant": flow.tenant, "condition": condition, "level": level}
    cmd = ["search", flow.tenant, condition, "--level", level, "--all"]
    if count:
        args["count"] = True
        cmd.append("--count")
    if facet:
        args["facet"] = facet
        cmd += ["--facet", facet]
    if order:
        args["order"] = order
        cmd += ["--order", order]
    got = flow.call("search", args)
    want = flow.doc(*cmd)
    key = LEVELS[level]
    if plain(got.get(key)) != plain(want.get(key)):
        fail("%s: the tool's %s differ from the command line's:\n tool: %s\n  cli: %s" % (label, key, json.dumps(got.get(key))[:800], json.dumps(want.get(key))[:800]))
    if expect is not None and len(got[key]) != expect:
        fail("%s: %d rows, want %d: %s" % (label, len(got[key]), expect, json.dumps(got[key])[:600]))
    if count and int(got.get("totalCount")) != int(want.get("totalCount")):
        fail("%s: totalCount %s, the command line's %s" % (label, got.get("totalCount"), want.get("totalCount")))
    if facet and [(f["value"], int(f["count"])) for f in got.get("facet", [])] != [(f["value"], int(f["count"])) for f in want.get("facet", [])]:
        fail("%s: facet %s, the command line's %s" % (label, got.get("facet"), want.get("facet")))
    return got


def check_search(flow):
    """search_attributes and the search tool against the command line."""
    attrs = flow.call("search_attributes", {"tenant": flow.tenant})
    cli = flow.doc("search", "attributes", flow.tenant)
    names = {a["field"]: a for a in attrs["attributes"]}
    if plain(attrs["attributes"]) != plain(cli["attributes"]) or not {"Modality", "SeriesDescription", "StudyDescription"} <= set(names) \
            or not names["Modality"].get("ready") or not names["Modality"].get("sortable"):
        fail("search_attributes: %d fields, the command line's %d; differing: %s" % (len(attrs["attributes"]), len(cli["attributes"]),
             [(a, b) for a, b in zip(plain(attrs["attributes"]), plain(cli["attributes"])) if a != b][:1]))
    ok("search_attributes: %d fields, the command line's, Modality ready and sortable" % len(names))

    # Across levels: a study with an MR series; a study all of whose series are CT.
    got = compare_search(flow, "has series", 'has series (Modality = "MR")', "study", expect=2)
    if {tuple(r["modalities"]) for r in got["studies"]} != {("CT", "MR"), ("MR",)}:
        fail("has series (Modality = MR): modalities %s" % [r["modalities"] for r in got["studies"]])
    ok("search has series (Modality = \"MR\") at study level: 2 studies, rows equal the command line's")
    got = compare_search(flow, "every series", 'every series (Modality = "CT")', "study", expect=2)
    if any(r["modalities"] != ["CT"] for r in got["studies"]):
        fail("every series (Modality = CT): modalities %s" % [r["modalities"] for r in got["studies"]])
    ok("search every series (Modality = \"CT\"): 2 studies, all CT, rows equal the command line's")

    # A date range: the two studies of 2024.
    got = compare_search(flow, "date range", "study.date between 2024-01-01 and 2024-12-31", "study", expect=2)
    if sorted(r["studyDate"] for r in got["studies"]) != ["20240115", "20240620"]:
        fail("study.date in 2024: %s" % [r["studyDate"] for r in got["studies"]])
    ok("search study.date between 2024-01-01 and 2024-12-31: the studies of 2024-01-15 and 2024-06-20, rows equal the command line's")

    # Folding: = ignores case and accents, == does not.
    got = compare_search(flow, "folded", 'has series (StudyDescription = "TETE")', "study", expect=2)
    if sorted(r["studyDate"] for r in got["studies"]) != ["20240115", "20250910"]:
        fail("folded StudyDescription: %s" % [r["studyDate"] for r in got["studies"]])
    exact = compare_search(flow, "exact", 'has series (StudyDescription == "Tete")', "study", expect=1)
    if exact["studies"][0]["studyDate"] != "20250910":
        fail("exact StudyDescription: %s" % exact["studies"])
    compare_search(flow, "exact, folded away", 'has series (StudyDescription == "tete")', "study", expect=0)
    ok("search StudyDescription = \"TETE\" folds case and accents (Tête and Tete); == \"Tete\" finds only Tete; == \"tete\" none; rows equal the command line's")

    # A facet and a count over the series.
    got = compare_search(flow, "facet", "", "series", count=True, facet="Modality", expect=5)
    facet = {f["value"]: int(f["count"]) for f in got["facet"]}
    if facet != {"CT": 3, "MR": 2} or int(got["totalCount"]) != 5:
        fail("facet of Modality: %s, totalCount %s, want CT 3, MR 2, 5" % (got["facet"], got.get("totalCount")))
    ok("search --facet Modality --count over series: CT 3, MR 2, totalCount 5, as the command line")

    # An order, newest study first, and by series description.
    got = compare_search(flow, "order", "", "study", order="study.date desc", expect=4)
    dates = [r["studyDate"] for r in got["studies"]]
    if dates != sorted(dates, reverse=True):
        fail("order study.date desc: %s" % dates)
    got = compare_search(flow, "order by series", "", "series", order="SeriesDescription, SeriesNumber desc", expect=5)
    ok("search order study.date desc: %s; the rows' order is the command line's" % dates)

    # Paging: a page of two, then the next, equals the whole.
    first = flow.call("search", {"tenant": flow.tenant, "level": "study", "order": "study.date", "limit": 2})
    if len(first["studies"]) != 2 or not first.get("nextPageToken"):
        fail("search page of 2: %s" % json.dumps(first)[:400])
    second = flow.call("search", {"tenant": flow.tenant, "level": "study", "order": "study.date", "limit": 2, "page_token": first["nextPageToken"]})
    whole = flow.doc("search", flow.tenant, "--level", "study", "--order", "study.date", "--all")["studies"]
    if plain(first["studies"] + second["studies"]) != plain(whole):
        fail("search paged: %s, the command line's whole list %s" % (json.dumps(first["studies"] + second["studies"])[:400], json.dumps(whole)[:400]))
    ok("search in pages of two: the two pages are the command line's four studies in order")

    # An unserved condition is refused with the field to index, as the command line refuses it.
    flow.refused("search", {"tenant": flow.tenant, "condition": 'NoSuchKeyword = "x"'}, "INVALID_ARGUMENT")
    ok("search with an unknown keyword: refused as INVALID_ARGUMENT")


def pydicom_files(root):
    """Every file under root read with pydicom: {relative path: dataset} (without pixels' decoding)."""
    from pydicom import dcmread

    return {rel: dcmread(os.path.join(root, rel.replace("/", os.sep))) for rel in tree_files(root)}


def cli_download(flow, out_dir, *args):
    """Fetches a set with "nopacs dataset download" into out_dir as the masked key."""
    out = flow.run("dataset", "download", flow.tenant, *args, "--out", out_dir, timeout=300)
    if out.returncode != 0:
        fail("dataset download %s: exit %d: %s" % (" ".join(args), out.returncode, out.stderr[-500:]))


def hashes(root, ignore=()):
    """{relative path: SHA-256} of the files under root, but those whose name starts with an ignored name."""
    return {rel: sha256_of(os.path.join(root, rel.replace("/", os.sep))) for rel in tree_files(root) if not rel.startswith(tuple(ignore))}


def check_download(flow, folder):
    """download_data: previews write nothing, confirmed calls write whole subfolders equal to the command line's, refusals leave nothing."""
    study = flow.doc("search", flow.tenant, "--level", "study", "--all", "--order", "study.date")["studies"][0]
    ref = "%s/%s" % (study["patientLabel"], study["label"])
    before = sorted(os.listdir(folder))
    ask = {"tenant": flow.tenant, "refs": [ref], "name": "dl-first-study"}

    plan = flow.call("download_data", ask)
    token = plan.get("confirmToken")
    if not plan.get("preview") or not token or plan["plan"]["files"] != 3 or plan["plan"]["series"] != 2 \
            or plan["folder"] != "dl-first-study" or "downloaded" in plan:
        fail("download_data preview: %s" % json.dumps(plan)[:500])
    if sorted(os.listdir(folder)) != before:
        fail("the preview of download_data wrote %s" % sorted(set(os.listdir(folder)) - set(before)))
    ok("download_data preview of %s: %d files, %d series, %d bytes, into dl-first-study; the folder is unchanged" % (ref, plan["plan"]["files"], plan["plan"]["series"], plan["plan"]["bytes"]))
    flow.said.append(token)

    done = flow.call("download_data", dict(ask, confirm_token=token))
    out = os.path.join(folder, "dl-first-study")
    if not done.get("downloaded") or done.get("complete") is not True or done["files"] != 3 or done["written"] != 3 or done["failed"] != 0:
        fail("download_data confirmed: %s" % json.dumps(done)[:500])
    if sorted(os.listdir(folder)) != sorted(before + ["dl-first-study"]):
        fail("after the download the folder holds %s, want %s plus dl-first-study" % (sorted(os.listdir(folder)), before))
    mine = hashes(out)
    other = os.path.join(flow.work, "cli-first-study")
    cli_download(flow, other, ref)
    theirs = hashes(other, ignore=("selection", "dataset"))
    if mine != theirs or len(mine) != 3:
        fail("download_data wrote %s, the command line's download %s" % (mine, theirs))
    datasets = pydicom_files(out)
    if {d.Modality for d in datasets.values()} != {"CT", "MR"} or {d.StudyDate for d in datasets.values()} != {"20240115"}:
        fail("the files download_data wrote read as %s" % [(d.Modality, d.StudyDate) for d in datasets.values()])
    if any(d.PatientName and str(d.PatientName).startswith("Synthetic") for d in datasets.values()):
        fail("a file download_data wrote holds the original patient name")
    ok("download_data confirmed: 3 files written, every one read with pydicom (CT and MR, 2024-01-15, no original name) and with the SHA-256 of the command line's download of the same study")

    # A reused token, a token for another set, and a name that exists.
    text = flow.refused("download_data", dict(ask, confirm_token=token), "already used")
    ok("download_data with the same token again: " + text[:100])
    other_ask = dict(ask, name="dl-second-try")
    other_token = flow.call("download_data", other_ask)["confirmToken"]
    flow.said.append(other_token)
    flow.refused("download_data", dict(ask, confirm_token=other_token), "another change")
    flow.refused("download_data", ask, "already exists")
    ok("download_data with a token of another download, and with a name that exists: refused")
    for bad, why in (("..", "name"), ("../escape", "name"), (os.path.join(flow.work, "outside"), "name"), ("a/b", "name"), (".hidden", "name"), ("NUL", "device")):
        args = {"tenant": flow.tenant, "refs": [ref], "name": bad}
        flow.refused("download_data", args, "INVALID_ARGUMENT", why)
    ok("download_data with the names .., ../escape, an absolute path, a/b, .hidden and NUL: refused as INVALID_ARGUMENT before any plan")
    # A name with .. never reached the preview; none of it made a file here or above.
    if os.path.exists(os.path.join(flow.work, "escape")) or os.path.exists(os.path.join(flow.work, "outside")):
        fail("a refused name made a file outside the folder")
    leftover = sorted(set(os.listdir(folder)) - set(before) - {"dl-first-study"})
    if leftover:
        fail("refused downloads left %s in the folder" % leftover)

    # A search names the set: the MR series (one in the first study, two in the third).
    ask = {"tenant": flow.tenant, "search": 'Modality = "MR"', "level": "series", "name": "dl-mr"}
    plan = flow.call("download_data", ask)
    if plan["plan"]["files"] != 3 or plan["plan"]["series"] != 2:
        fail("download_data by search, preview: %s" % json.dumps(plan)[:400])
    flow.said.append(plan["confirmToken"])
    done = flow.call("download_data", dict(ask, confirm_token=plan["confirmToken"]))
    if done["files"] != 3 or not done.get("complete"):
        fail("download_data by search, confirmed: %s" % json.dumps(done)[:400])
    other = os.path.join(flow.work, "cli-mr")
    cli_download(flow, other, "--search", 'Modality = "MR"', "--level", "series")
    mine, theirs = hashes(os.path.join(folder, "dl-mr")), hashes(other, ignore=("selection", "dataset"))
    if mine != theirs or {d.Modality for d in pydicom_files(os.path.join(folder, "dl-mr")).values()} != {"MR"}:
        fail("download_data by search wrote %s, the command line's %s" % (mine, theirs))
    ok("download_data by search Modality = \"MR\" (series): 3 files, the SHA-256 of the command line's download by the same search")
    shutil.rmtree(os.path.join(flow.work, "cli-first-study"))
    shutil.rmtree(other)


def pixel_hashes(paths):
    """{SHA-256 of the pixel data: path} of DICOM files read with pydicom; a duplicate pixel set is a failure."""
    from pydicom import dcmread

    out = {}
    for p in paths:
        ds = dcmread(p)
        digest = hashlib.sha256(bytes(ds.PixelData)).hexdigest()
        if digest in out:
            fail("two test files hold the same pixels: %s and %s" % (p, out[digest]))
        out[digest] = p
    return out


def new_instances(flow, known):
    """The instance rows of the tenant not in known (a set of SOP Instance UIDs)."""
    return [r for r in instance_rows(flow) if r["sopInstanceUid"] not in known]


def fetch_instances(flow, rows, out_dir):
    """Downloads the instances of rows with the command line; returns the pydicom datasets read from them."""
    refs = ["%s/%s/%s/%s" % (r["patientLabel"], r["studyLabel"], r["seriesLabel"], r["sopInstanceUid"]) for r in rows]
    listed = os.path.join(flow.work, "refs.txt")
    with open(listed, "w") as f:
        f.write("\n".join(refs) + "\n")
    cli_download(flow, out_dir, "--refs-file", listed)
    from pydicom import dcmread

    out = []
    for rel in tree_files(out_dir):
        if rel.endswith(".dcm"):
            out.append((rel, dcmread(os.path.join(out_dir, rel.replace("/", os.sep)))))
    os.remove(listed)
    return out


def expect_archive(flow, what, known, sources, label):
    """Waits for the archive to hold exactly the sources' instances beyond known (by the pixels' SHA-256, read with
    pydicom from the archive's files and from the sources), and none of their original SOP Instance UIDs."""
    wait_for_instances(flow, len(known) + len(sources), what)
    time.sleep(1)  # a late arrival would show as one more
    rows = new_instances(flow, known)
    if len(rows) != len(sources):
        fail("%s: the archive holds %d new instances, want %d" % (what, len(rows), len(sources)))
    back = os.path.join(flow.work, "back-" + label)
    got = fetch_instances(flow, rows, back)
    seen = {hashlib.sha256(bytes(ds.PixelData)).hexdigest(): ds for _, ds in got}
    want = pixel_hashes(sources)
    if set(seen) != set(want) or len(got) != len(sources):
        fail("%s: the archive's pixels %s are not the sources' %s" % (what, sorted(h[:12] for h in seen), sorted(h[:12] for h in want)))
    from pydicom import dcmread

    originals = {str(dcmread(p).SOPInstanceUID) for p in sources}
    if originals & {str(ds.SOPInstanceUID) for _, ds in got}:
        fail("%s: an archived instance keeps its original SOP Instance UID, which a de-identifying receiver replaces" % what)
    shutil.rmtree(back)
    return {r["sopInstanceUid"] for r in rows}


def check_upload_files(flow, folder, known):
    """upload_files: a folder of pydicom's test files, one preview, one confirm, refusals."""
    up = os.path.join(folder, "up")
    os.makedirs(os.path.join(up, "nested", "deeper"))
    names = {"ct.dcm": "CT_small.dcm", "noextension": "MR_small.dcm", os.path.join("nested", "deeper", "dose"): "rtdose_1frame.dcm"}
    sources = []
    from pydicom import dcmread

    for dest, src in names.items():
        ds = dcmread(os.path.join(flow.corpus, src))
        # The CT and MR files name no body part, so they may be slices of a
        # head, whose pixels the masked key is refused until they are
        # defaced: each names a part that is not, and keeps its pixels and
        # UIDs.
        if ds.get("Modality") in ("CT", "MR"):
            ds.BodyPartExamined = "CHEST" if ds.Modality == "CT" else "KNEE"
            ds.save_as(os.path.join(up, dest))
        else:
            shutil.copy(os.path.join(flow.corpus, src), os.path.join(up, dest))
        sources.append(os.path.join(flow.corpus, src))
    with open(os.path.join(up, "notes.txt"), "w") as f:
        f.write("not a DICOM file\n")
    with open(os.path.join(flow.corpus, "MR_truncated.dcm"), "rb") as f:
        cut = f.read()
    with open(os.path.join(up, "nested", "cut.dcm"), "wb") as f:
        f.write(cut)
    # A link to a DICOM file outside the folder: left out as a link, never read; a link to a folder is not walked.
    outside = os.path.join(flow.work, "outside-folder")
    os.makedirs(outside)
    shutil.copy(os.path.join(flow.corpus, "examples_ybr_color.dcm"), os.path.join(outside, "secret.dcm"))
    os.symlink(os.path.join(outside, "secret.dcm"), os.path.join(up, "linked.dcm"))
    os.symlink(outside, os.path.join(folder, "escape"))

    ask = {"tenant": flow.tenant, "path": "up"}
    plan = flow.call("upload_files", ask)
    token = plan.get("confirmToken")
    p = plan.get("plan", {})
    if not plan.get("preview") or not token or p.get("files") != 3 or sum(s["files"] for s in p["studies"]) != 3 \
            or sorted(m for s in p["studies"] for m in s["modalities"]) != ["CT", "MR", "RTDOSE"] or p["leftOut"] != {"link": 1, "not_dicom": 2}:
        fail("upload_files preview: %s" % json.dumps(plan)[:700])
    if instance_count(flow) != len(known):
        fail("the preview of upload_files stored %d instances" % (instance_count(flow) - len(known)))
    ok("upload_files preview of up/: 3 files in 3 studies (CT, MR, RTDOSE); left out by reason %s; nothing stored" % json.dumps(p["leftOut"], sort_keys=True))
    flow.said.append(token)
    # The text of the folder is in no answer: not a file's name, not a patient's.
    if any(w in json.dumps(plan) for w in ("noextension", "notes.txt", "secret", "deeper", "1CT1", "4MR1", "id11111")):
        fail("the preview of upload_files names something of the folder: %s" % json.dumps(plan)[:500])

    done = flow.call("upload_files", dict(ask, confirm_token=token))
    if not done.get("uploaded") or done["files"] != 3 or done["stored"] != 3 or done["refused"] != 0 or done.get("stopped"):
        fail("upload_files confirmed: %s" % json.dumps(done)[:700])
    ok("upload_files confirmed: 3 files, 3 stored, 0 refused; receptions %s" % [r["step"] for r in done["receptions"]])
    arrived = expect_archive(flow, "upload_files", known, sources, "files")
    ok("the archive holds exactly the 3 files' pixels (SHA-256, read with pydicom from the downloaded instances), with new SOP Instance UIDs; the file behind the link and the text file did not arrive")

    flow.refused("upload_files", dict(ask, confirm_token=token), "already used")
    ok("upload_files with the same token again: refused as already used")
    for bad in ("../outside-folder", "up/../../outside-folder", os.path.join(flow.work, "outside-folder")):
        flow.refused("upload_files", {"tenant": flow.tenant, "path": bad}, "INVALID_ARGUMENT")
    flow.refused("upload_files", {"tenant": flow.tenant, "path": "escape"}, "INVALID_ARGUMENT", "symbolic link")
    flow.refused("upload_files", {"tenant": flow.tenant, "path": "no-such-folder"}, "INVALID_ARGUMENT", "no such folder")
    ok("upload_files with the paths ../outside-folder, up/../../outside-folder, an absolute path and a link leading out (escape): refused; a missing folder: no such folder")
    after = {r["sopInstanceUid"] for r in instance_rows(flow)}
    if after != known | arrived:
        fail("a refused upload_files changed the archive")
    shutil.rmtree(up)
    os.remove(os.path.join(folder, "escape"))
    shutil.rmtree(outside)
    return known | arrived




def derived(src, dest, patient, study, series, number):
    """Writes a copy of a public test file as another instance: new UIDs, another patient, the instance number
    and a changed first byte of the pixels, so no two instances of the check share a SOP Instance UID or pixels."""
    from pydicom import dcmread
    from pydicom.uid import generate_uid

    ds = dcmread(src)
    ds.SOPInstanceUID = ds.file_meta.MediaStorageSOPInstanceUID = generate_uid()
    ds.StudyInstanceUID, ds.SeriesInstanceUID = study, series
    ds.PatientID, ds.PatientName = patient, "Disc^" + patient
    ds.InstanceNumber = number
    # A CT or MR image that names no body part may be of the head, and its
    # pixels are refused to the masked key that downloads them back; each
    # names a part that is not.
    if ds.Modality in ("CT", "MR"):
        ds.BodyPartExamined = "CHEST" if ds.Modality == "CT" else "KNEE"
    pixels = bytearray(ds.PixelData)
    pixels[0] ^= 16 * number + len(patient)
    ds.PixelData = bytes(pixels)
    os.makedirs(os.path.dirname(dest), exist_ok=True)
    ds.save_as(dest, write_like_original=True)


def make_disc(flow, disc):
    """Makes a disc with dcmtk's dcmmkdir from copies of public test files in nested folders with File IDs with
    no extension: three patients, the third with two images of one series. Returns the File IDs."""
    from pydicom.uid import generate_uid

    layout = [("DICOM/P1/S1/I0000001", "MR_small.dcm", "DISC1", 1), ("DICOM/P2/S1/I0000001", "CT_small.dcm", "DISC2", 1),
              ("DICOM/P3/S1/I0000001", "CT_small.dcm", "DISC3", 1), ("DICOM/P3/S1/I0000002", "CT_small.dcm", "DISC3", 2)]
    uids = {}
    for fid, src, patient, number in layout:
        study, series = uids.setdefault(patient, (generate_uid(), generate_uid()))
        derived(os.path.join(flow.corpus, src), os.path.join(disc, *fid.split("/")), patient, study, series, number)
    ids = sorted(fid for fid, _, _, _ in layout)
    out = subprocess.run([os.path.join(flow.dcmtk, "dcmmkdir"), "+id", ".", "+D", "DICOMDIR", "+F", "NOPACSCHK", "-Pgp", "-W", *ids],
                         cwd=disc, capture_output=True, text=True, timeout=60)
    if out.returncode != 0 or not os.path.exists(os.path.join(disc, "DICOMDIR")):
        fail("dcmmkdir: exit %d: %s" % (out.returncode, out.stderr[-500:]))
    return ids


def disc_index(disc):
    """The DICOMDIR read with pydicom: for each patient, for each study, for each series, the File IDs of its
    records, in the directory's order (the order the tree's ordinals follow)."""
    from pydicom import dcmread

    tree = []
    for rec in dcmread(os.path.join(disc, "DICOMDIR")).DirectoryRecordSequence:
        kind = str(rec.DirectoryRecordType)
        if kind == "PATIENT":
            tree.append([])
        elif kind == "STUDY":
            tree[-1].append([])
        elif kind == "SERIES":
            tree[-1][-1].append([])
        elif "ReferencedFileID" in rec:
            tree[-1][-1][-1].append("/".join(rec.ReferencedFileID))
    return tree


def check_upload_selection(flow, folder, known):
    """dicomdir_tree and upload_selection on a disc made by dcmmkdir: the tree is the index's, one study is
    uploaded by its ordinal, and the archive holds exactly its instances."""
    disc = os.path.join(folder, "disc")
    os.makedirs(disc)
    ids = make_disc(flow, disc)
    index = disc_index(disc)
    # A DICOM file the index does not name, in another folder: not part of a selection.
    os.makedirs(os.path.join(disc, "NOTES"))
    shutil.copy(os.path.join(flow.corpus, "rtplan.dcm"), os.path.join(disc, "NOTES", "STRAY"))

    answer = flow.call("dicomdir_tree", {"path": "disc"})
    tree = answer["tree"]
    text = json.dumps(answer)
    for word in ("DISC1", "DISC3", "Disc^", "I0000001", "NOPACSCHK", "DICOMDIR", "STRAY"):
        if word in text:
            fail("dicomdir_tree answers %r of the disc: %s" % (word, text[:500]))
    if len(tree["patients"]) != len(index) or tree["images"] != len(ids) or tree["notInDicomdir"] != 1 or tree["missingCount"] != 0:
        fail("dicomdir_tree: %s; the index read with pydicom has %d patients and %d files" % (text[:400], len(index), len(ids)))
    chosen = None
    for pi, patient in enumerate(tree["patients"]):
        for si, study in enumerate(patient["studies"]):
            if [s["images"] for s in study["series"]] != [len(files) for files in index[pi][si]]:
                fail("dicomdir_tree %s holds series of %s images, the index's %s" % (study["ordinal"], [s["images"] for s in study["series"]], [len(f) for f in index[pi][si]]))
            if study["images"] == 2:
                chosen = (study["ordinal"], index[pi][si])
    if chosen is None:
        fail("dicomdir_tree: no study of two images in %s" % text[:400])
    ordinal, series = chosen
    sources = [os.path.join(disc, *fid.split("/")) for files in series for fid in files]
    ok("dicomdir_tree: %d patients, %d images, 1 file the index does not name; every record count equals the DICOMDIR read with pydicom; no name, ID or path in the answer" % (len(tree["patients"]), tree["images"]))

    ask = {"tenant": flow.tenant, "path": "disc", "select": [ordinal]}
    plan = flow.call("upload_selection", ask)
    token = plan.get("confirmToken")
    p = plan.get("plan", {})
    if not plan.get("preview") or not token or p.get("files") != 2 or len(p["studies"]) != 1:
        fail("upload_selection preview: %s" % json.dumps(plan)[:700])
    if instance_count(flow) != len(known):
        fail("the preview of upload_selection stored instances")
    flow.said.append(token)
    ok("upload_selection preview of %s: %d files, left out by reason %s; nothing stored" % (ordinal, p["files"], json.dumps(p["leftOut"], sort_keys=True)))
    # The token is for this selection only.
    flow.refused("upload_selection", dict(ask, select=[tree["patients"][0]["ordinal"]], confirm_token=token), "another change")
    done = flow.call("upload_selection", dict(ask, confirm_token=token))
    if not done.get("uploaded") or done["files"] != 2 or done["stored"] != 2 or done["refused"] != 0:
        fail("upload_selection confirmed: %s" % json.dumps(done)[:700])
    arrived = expect_archive(flow, "upload_selection", known, sources, "disc")
    ok("upload_selection %s confirmed: 2 files stored; the archive holds exactly that study's 2 images (pixels' SHA-256 read with pydicom, new SOP Instance UIDs) and none of the other studies' or the stray file" % ordinal)
    flow.refused("upload_selection", dict(ask, confirm_token=token), "already used")
    flow.refused("upload_selection", dict(ask, select=["P9.ST9"]), "INVALID_ARGUMENT")
    for bad in ("..", "../disc", os.path.join(flow.work, "disc")):
        flow.refused("dicomdir_tree", {"path": bad}, "INVALID_ARGUMENT")
    flow.refused("dicomdir_tree", {"path": "up-not-here"}, "NOT_FOUND")
    os.symlink(disc, os.path.join(folder, "disc-link"))
    flow.refused("dicomdir_tree", {"path": "disc-link"}, "INVALID_ARGUMENT", "symbolic link")
    os.remove(os.path.join(folder, "disc-link"))
    ok("upload_selection with the same token, with the ordinal P9.ST9, and dicomdir_tree with .., ../disc, an absolute path, a missing folder and a link: refused")
    if {r["sopInstanceUid"] for r in instance_rows(flow)} != known | arrived:
        fail("a refused call changed the archive")
    shutil.rmtree(disc)
    return known | arrived


def usage_of(flow, command):
    """The first usage line of a command's own help, from the command line."""
    out = subprocess.run([flow.cli, *command.split(), "--help"], capture_output=True, text=True, timeout=30)
    lines = out.stdout.splitlines()
    return lines[lines.index("Usage:") + 1].strip()


def check_handover(flow):
    """A command no tool runs is handed to the person with its exact command line and the reason."""
    text, is_err = flow.s.tool("command_help", {"command": "sender create"})
    usage = usage_of(flow, "sender create").removeprefix("nopacs ").removesuffix(" [flags]")
    want = "No tool runs this command for an assistant (chooses a destination: a sender names where data is sent). The person runs it themselves: nopacs " + usage
    if is_err or want not in text or "nopacs sender create --help shows its flags" not in text:
        fail("command_help sender create: error=%s, wanted %r in %s" % (is_err, want, text[-700:]))
    ok("command_help sender create: %s" % want[:200])
    text, is_err = flow.s.tool("manage_peers", {"action": "sender create", "args": [flow.tenant, "pacs2"], "flags": {"host": "127.0.0.1", "port": 4243, "called-aet": "X"}})
    if not is_err or "sender create" not in text:
        fail("manage_peers sender create: error=%s: %s" % (is_err, text[:300]))
    ok("manage_peers cannot run sender create: " + text[:160].replace("\n", " "))
    text, is_err = flow.s.tool("command_help", {"command": "no such command"})
    if not is_err or "INVALID_ARGUMENT" not in text:
        fail("command_help of an unknown command: error=%s: %s" % (is_err, text[:300]))
    ok("command_help of an unknown command: refused")


def run(flow):
    """Runs every step; the caller closes the assistant's process and checks its standard error against flow.said."""
    tools = {t["name"] for t in flow.s.request("tools/list")["tools"]}
    needed = {"search", "search_attributes", "download_data", "upload_files", "upload_selection", "dicomdir_tree", "command_help"}
    if not needed <= tools:
        fail("tools/list lacks %s" % sorted(needed - tools))
    seed(flow)
    check_search(flow)
    check_download(flow, flow.folder)
    known = {r["sopInstanceUid"] for r in instance_rows(flow)}
    known = check_upload_files(flow, flow.folder, known)
    check_upload_selection(flow, flow.folder, known)
    check_handover(flow)
