# SPDX-License-Identifier: Apache-2.0
"""The proof of searching by topic, from outside the binary.

It builds and runs the real program, sets it up with its own command line,
imports public corpus files (three studies, eight series of CT, MR, NM and OT)
through an import receiver, and puts topics on series with "topic add". What
the search says is compared with what pydicom reads from the same files: the
rows of 'topic == "x"' are exactly the series that got the topic, those of
'topic == "x" and Modality == "MR"' are exactly the ones among them whose file
says MR, a change of topics by search ("topic change --yes --wait") reaches
exactly the MR series, and a CSV export read with Python's csv module holds
each row's topics in its topics column. Each check prints one line, "ok" or
"FAIL", with what it saw; the run ends with a count and exits 1 when one
failed.

  search.py --go GO [--pydicom-corpus DIR]   (make prove-search)

Needs: Go and a Python with pydicom (scripts/requirements/prove-reception.txt
or prove-reading.txt). No container, no dcmtk.
"""

import argparse
import csv
import json
import os
import shutil
import subprocess
import tempfile
import time

from pydicom import dcmread
from pydicom.uid import generate_uid

from nopacs_scripts.net import free_port
from nopacs_scripts.proc import build_binaries
from nopacs_scripts.proof import Programs, Reporting
from nopacs_scripts.report import Failure

DEFAULT_CORPUS = "/Users/amrshadid/Downloads/go-dicom/.vscode/refrance/pydicom-main/src/pydicom/data/test_files"
ENDED = ("JOB_STATE_DONE", "JOB_STATE_PARTIAL", "JOB_STATE_FAILED", "JOB_STATE_CANCELED")
PATTERN = r"^proj/(?P<study>[^/]+)/(?P<series>[^/]+)/[^/]+$"

# study folder -> series folder -> the corpus file its one instance is made from.
TREE = {
    "stuA": {"a-ct": "CT_small.dcm", "a-mr": "MR_small.dcm", "a-nm": "JPEG2000.dcm"},
    "stuB": {"b-mr1": "MR_small_implicit.dcm", "b-mr2": "MR_small_padded.dcm", "b-ot": "SC_rgb_small_odd.dcm"},
    "stuC": {"c-ct": "CT_small.dcm", "c-mr": "MR_small.dcm"},
}


class Proof(Reporting, Programs):
    """The run: its work directory, the server it runs, and its results."""

    def __init__(self, args):
        self.args = args
        # A short directory: the local socket's path must fit the 104 bytes a Unix socket address holds on macOS.
        self.work = tempfile.mkdtemp(prefix="nopacs-srch.", dir="/tmp")
        os.chmod(self.work, 0o700)
        self.data = os.path.join(self.work, "data")
        self.bin = os.path.join(self.work, "nopacs")
        self.sbin = os.path.join(self.work, "nopacs-server")
        self.roots = os.path.join(self.work, "roots")
        self.tree = os.path.join(self.work, "tree")
        self.server = None
        self.api_port = free_port()
        self.counts = {"ok": 0, "FAIL": 0, "skip": 0}
        self.modality = {}  # series folder -> Modality as pydicom reads its file

    def run(self, *args):
        return subprocess.run([self.exe(*args), "--data-dir", self.data, *args], capture_output=True, text=True, timeout=120)

    def m(self, *args):
        p = self.run(*args)
        if p.returncode != 0:
            raise Failure("nopacs %s: exit %d: %s" % (" ".join(args), p.returncode, p.stderr.strip()))
        return p.stdout

    def serve(self):
        log = open(os.path.join(self.work, "serve.log"), "a")
        self.server = subprocess.Popen([self.sbin, "--data-dir", self.data, "serve", "--listen", "127.0.0.1:%d" % self.api_port],
                                       stdout=log, stderr=log)
        for _ in range(300):
            if self.server.poll() is not None:
                raise Failure("the server exited at its start; see serve.log")
            if self.run("whoami").returncode == 0:
                return
            time.sleep(0.1)
        raise Failure("the server did not answer")

    def build_tree(self):
        """Writes the three studies: each series one instance of a corpus file with new UIDs and a patient of its own."""
        n = 0
        for study, series in TREE.items():
            study_uid = generate_uid()
            for name, source in series.items():
                n += 1
                ds = dcmread(os.path.join(self.args.pydicom_corpus, source))
                ds.StudyInstanceUID = study_uid
                ds.SeriesInstanceUID = generate_uid()
                ds.SOPInstanceUID = generate_uid()
                ds.file_meta.MediaStorageSOPInstanceUID = ds.SOPInstanceUID
                ds.PatientName = "Proof^%s" % study
                ds.PatientID = "PROOF-%s" % study
                ds.InstanceNumber = 1
                dest = os.path.join(self.tree, "proj", study, name, "i1.dcm")
                os.makedirs(os.path.dirname(dest), exist_ok=True)
                ds.save_as(dest, write_like_original=True)
                # The truth the search is held to: what pydicom reads back from the file written.
                self.modality[name] = str(dcmread(dest, stop_before_pixels=True).Modality)
        return n

    def setup(self):
        os.makedirs(self.roots)
        build_binaries(self.args.go, self.bin, self.sbin)
        self.m("init")
        self.serve()
        self.m("setting", "set", "storage.directory-roots", "fast=" + self.roots)
        # The default reserve (10% free) would stop the receiver on a disk that is nearly full, which says nothing about topics.
        self.m("setting", "set", "storage.reserve", "1%,1GiB")
        self.m("setting", "set", "import.roots", "old=" + self.tree)
        self.m("tenant", "create", "lab")
        self.m("setting", "set", "import.allowed-roots", "old", "--tenant", "lab")
        self.m("setting", "set", "receiver.allow-as-received", "true", "--tenant", "lab")
        self.m("storage", "add", "lab", "main", "--type", "dir", "--root", "fast", "--path", "main")
        self.m("receiver", "add", "lab", "imp", "--type", "import", "--storage", "main", "--root", "old", "--layout", "pattern",
               "--pattern", PATTERN, "--unit-depth", "2", "--naming-patient", "{study}", "--naming-study", "{study}",
               "--naming-series", "{series}", "--max-file-size", "4MiB", "--quiet-period", "5s", "--as-received", "--enabled")

    def import_all(self):
        job = self.mj("job", "import", "lab", "imp", "proj")["job"]["id"]
        deadline = time.time() + 170
        j = self.mj("job", "show", "lab", job)["job"]
        while j["state"] not in ENDED and time.time() < deadline:
            time.sleep(0.3)
            j = self.mj("job", "show", "lab", job)["job"]
        return j

    def refs(self, *args):
        """The references a search lists (patient/study/series), as a set."""
        out = self.m("search", "lab", *args, "--all", "--refs")
        return {line.strip() for line in out.splitlines() if line.strip()}

    def topics_of(self, ref):
        """The topic names of a row, from topic show --json."""
        doc = self.mj("topic", "show", "lab", ref)
        return sorted(t["topic"] for t in doc.get("row", doc).get("topics", []))


def ref_of(folder, study):
    """The reference a series folder becomes under the receiver's naming: patient and study are the study folder."""
    return "%s/%s/%s" % (study, study, folder)


def study_of(folder):
    return next(s for s, series in TREE.items() if folder in series)


def check(p):
    refs = {name: ref_of(name, study_of(name)) for name in p.modality}
    by_ref = {v: k for k, v in refs.items()}
    everything = p.refs()
    p.result("1 import: every series of the tree is in the catalog", everything == set(refs.values()),
             "%d series listed, %d in the tree" % (len(everything), len(refs)),
             ["missing %s" % sorted(set(refs.values()) - everything), "extra %s" % sorted(everything - set(refs.values()))])

    # Topics on series: "x" on the CT series, one MR series of each study and the NM series; "y" on a study only.
    marked = ["a-ct", "a-mr", "a-nm", "b-mr1", "c-ct"]
    for name in marked:
        p.m("topic", "add", "lab", refs[name], "x", "grp.%s" % name[0])
    p.m("topic", "add", "lab", "stuB/stuB", "study-note")
    marked_refs = {refs[n] for n in marked}
    p.result("2 topic == \"x\" finds exactly the series given it", p.refs('topic == "x"') == marked_refs,
             "%d rows of %d expected" % (len(p.refs('topic == "x"')), len(marked_refs)),
             ["got %s" % sorted(p.refs('topic == "x"'))])

    # The other condition's truth is pydicom's reading of each file.
    want_mr = {refs[n] for n in marked if p.modality[n] == "MR"}
    got = p.refs('topic == "x" and Modality == "MR"')
    p.result("3 topic == \"x\" and Modality == \"MR\" equals the marked series pydicom says are MR", got == want_mr and len(want_mr) == 2,
             "%d rows; pydicom reads MR in %s" % (len(got), sorted(by_ref[r] for r in want_mr)), ["got %s" % sorted(got)])

    want_not_mr = {refs[n] for n in marked if p.modality[n] != "MR"}
    got = p.refs('topic == "x" and Modality != "MR"')
    p.result("4 topic == \"x\" and Modality != \"MR\" equals the marked series pydicom says are not MR", got == want_not_mr,
             "%d rows" % len(got), ["got %s" % sorted(got), "want %s" % sorted(want_not_mr)])

    # The operators beside ==.
    ops = [('topic = "X"', marked_refs, "= ignores case"),
           ('topic == "X"', set(), "== is exact"),
           ('topic in ("x", "nothing")', marked_refs, "in"),
           ('topic prefix "grp."', marked_refs, "prefix"),
           ('topic like "grp.?"', marked_refs, "like"),
           ('topic == "grp.a"', {refs[n] for n in marked if n[0] == "a"}, "a name held by the series of one study"),
           ('topic present and Modality == "OT"', set(), "present, and nothing marked is OT")]
    for cond, want, what in ops:
        got = p.refs(cond)
        p.result("5 %s: %s" % (cond, what), got == want, "%d rows of %d expected" % (len(got), len(want)),
                 ["got %s" % sorted(got), "want %s" % sorted(want)])

    # Across levels: a study's own topic is reached with has, and is not its series'.
    got = p.refs('has study (topic == "study-note")')
    want = {refs[n] for n in refs if study_of(n) == "stuB"}
    p.result("6 has study (topic == ...) reaches the series of the study that holds it", got == want, "%d rows" % len(got),
             ["got %s" % sorted(got)])
    p.result("6 a study's topic is not its series'", p.refs('topic == "study-note"') == set(),
             "series level finds %d rows for the study's topic" % len(p.refs('topic == "study-note"')))
    studies = p.refs('topic == "study-note"', "--level", "study")
    p.result("6 at the study level topic == finds the study", studies == {"stuB/stuB"}, "%s" % sorted(studies))

    # The facet counts each name's rows.
    # With --facet the command writes the rows' document and then the facet's: the second is read.
    text = p.m("search", "lab", 'Modality == "MR" or topic == "x"', "--facet", "topic", "--json")
    decoder = json.JSONDecoder()
    _, end = decoder.raw_decode(text)
    facet, _ = decoder.raw_decode(text[end:].lstrip())
    counts = {f["value"]: int(f["count"]) for f in facet.get("facet", [])}
    p.result("7 --facet topic counts the rows holding each name", counts.get("x") == len(marked) and counts.get("grp.a") == 3,
             "counts %s" % dict(sorted(counts.items())))

    # A change by search: every MR series gets "batch".
    out = p.run("topic", "change", "lab", "--level", "series", "--query", 'Modality == "MR"', "--add", "batch", "--yes", "--wait")
    p.result("8 topic change --yes --wait ends well", out.returncode == 0, "exit %d: %s" % (out.returncode, out.stdout.strip().splitlines()[-1:] or out.stderr.strip()),
             [out.stdout, out.stderr])
    mr = {refs[n] for n in refs if p.modality[n] == "MR"}
    got = p.refs('topic == "batch"')
    p.result("8 afterwards \"batch\" is on exactly the series pydicom says are MR", got == mr and len(mr) == 4,
             "%d rows; MR in %s" % (len(got), sorted(n for n in refs if p.modality[n] == "MR")), ["got %s" % sorted(got)])
    shown = {r: p.topics_of(r) for r in refs.values()}
    bad = [r for r, t in shown.items() if ("batch" in t) != (p.modality[by_ref[r]] == "MR")]
    p.result("8 topic show agrees on every series, and \"x\" is left where it was", not bad and all(("x" in t) == (by_ref[r] in marked) for r, t in shown.items()),
             "%d series read; wrong %s" % (len(shown), bad), ["a-mr: %s" % shown[refs["a-mr"]]])

    # And removal by search.
    p.m("topic", "change", "lab", "--level", "series", "--query", 'topic == "x" and Modality == "CT"', "--remove", "x", "--yes", "--wait")
    want = {refs[n] for n in marked if p.modality[n] != "CT"}
    p.result("9 topic change --remove takes \"x\" off the marked CT series only", p.refs('topic == "x"') == want,
             "%d rows left of %d expected" % (len(p.refs('topic == "x"')), len(want)), ["got %s" % sorted(p.refs('topic == "x"'))])

    # The CSV export, read by Python's csv module.
    path = os.path.join(p.work, "rows.csv")
    p.m("search", "export", "lab", 'topic present', "--out", path)
    with open(path, newline="", encoding="utf-8") as f:
        rows = list(csv.DictReader(f))
    got = {"%s/%s/%s" % (r["patient"], r["study"], r["series"]): sorted(r["topics"].split("\\")) if r["topics"] else [] for r in rows}
    p.result("10 the CSV export's topics column holds each row's topics, joined by a backslash",
             rows and all(got[r] == shown_now for r, shown_now in ((r, p.topics_of(r)) for r in got)) and len(got) == len(rows),
             "%d rows; e.g. %s" % (len(rows), {k: v for k, v in list(got.items())[:2]}), ["%s" % got])
    p.result("10 that export has the rows of the search and no others", set(got) == p.refs("topic present"),
             "%d rows" % len(got))


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--go", default="go")
    ap.add_argument("--pydicom-corpus", default=os.environ.get("PYDICOM_TEST_FILES", DEFAULT_CORPUS), help="pydicom's test files directory")
    args = ap.parse_args(argv)
    p = Proof(args)
    t0 = time.time()
    try:
        n = p.build_tree()
        print("     the tree: %d series in %d studies; pydicom reads %s" % (n, len(TREE), dict(sorted(p.modality.items()))), flush=True)
        p.setup()
        j = p.import_all()
        p.result("0 the import ends done", j["state"] == "JOB_STATE_DONE", "job %s" % j["state"])
        check(p)
    finally:
        p.stop()
    print("   (took %.0f s)" % (time.time() - t0), flush=True)
    if p.counts["FAIL"]:
        print("the work directory is kept: %s" % p.work)
    else:
        shutil.rmtree(p.work, ignore_errors=True)
    print()
    print("%d ok, %d FAIL" % (p.counts["ok"], p.counts["FAIL"]))
    return 1 if p.counts["FAIL"] else 0
