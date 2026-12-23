# SPDX-License-Identifier: Apache-2.0
"""The proof of download packages, from outside the binary.

It builds and runs the real program, sets it up with its own command line,
imports public corpus files (three studies, eight series) through import
receivers (two studies archived as received, one de-identified), and then
holds a package to the tools that are not nopacs:

  * a series, a study and a search result are each made into a package and
    fetched by its one link with curl, cut half-way and resumed with
    "curl -C -", extracted with the system's tar readers and checked with
    shasum -a 256 -c (the plain layout) and "python -m bagit --validate" (the
    BagIt layout, never --fast); the files are read with pydicom;
  * the same link gives the same bytes on a second request and after the
    server was stopped and started again;
  * a ZIP is read by unzip, by Python's zipfile and, when installed, by 7-Zip;
  * a revoked and an expired package are refused, a package one of whose
    members was deleted and purged answers 410, and what was purged before a
    package is made is not in it;
  * a masked key's package leaves out what was archived as received and names
    it, a study whose images may show a face not defaced is refused to it, and
    a path template naming an identifying attribute is refused for a
    masked key and on a de-identified tenant.

A member over 4 GiB is not made here (no heavy tests on this machine): the
size arithmetic of internal/pack is tested there with sparse files and read by
unzip and Python's zipfile. Each check prints one line, "ok", "FAIL" or
"skip", with what it saw; the run ends with a count and exits 1 when one
failed.

  downloads.py --go GO --python PYTHON_WITH_BAGIT [--pydicom-corpus DIR]   (make prove-downloads)

Needs: Go, curl, tar, unzip, shasum or sha256sum, a Python with pydicom (the
one that runs this), and one with bagit (--python, default this one).
"""

import argparse
import os
import shutil
import tempfile
import time

from pydicom import dcmread
from pydicom.uid import generate_uid

from nopacs_scripts.net import free_port
from nopacs_scripts.proc import build_binaries
from nopacs_scripts.proof import Programs, Reporting
from nopacs_scripts.report import Failure
from nopacs_scripts.sections import downloads_checks, downloads_host

DEFAULT_CORPUS = "/Users/amrshadid/Downloads/go-dicom/.vscode/refrance/pydicom-main/src/pydicom/data/test_files"

# study folder -> series folder -> the corpus file its instance is made from,
# and whether the study is archived as received (asis) or de-identified (anon).
TREE = {
    "stuA": ("asis", {"a-ct": "CT_small.dcm", "a-mr": "MR_small.dcm"}),
    "stuB": ("asis", {"b-mr1": "MR_small_implicit.dcm", "b-mr2": "MR_small_padded.dcm", "b-ot": "SC_rgb_small_odd.dcm"}),
    "stuC": ("anon", {"c-ct": "CT_small.dcm", "c-mr": "MR_small.dcm"}),
}


class Proof(downloads_host.Host, Reporting, Programs):
    """The run: its work directory, the server it runs, and its results."""

    def __init__(self, args):
        self.args = args
        # A short directory: the local socket's path must fit the 104 bytes a Unix socket address holds on macOS.
        self.work = tempfile.mkdtemp(prefix="nopacs-pkg.", dir="/tmp")
        os.chmod(self.work, 0o700)
        self.data = os.path.join(self.work, "data")
        self.bin = os.path.join(self.work, "nopacs")
        self.sbin = os.path.join(self.work, "nopacs-server")
        self.roots = os.path.join(self.work, "roots")
        self.tree = os.path.join(self.work, "tree")
        self.scratch = os.path.join(self.work, "fetched")
        self.server = None
        self.api_port = free_port()
        self.counts = {"ok": 0, "FAIL": 0, "skip": 0}
        self.originals = {}  # series folder -> (SOP Instance UID, Modality) of the file written
        self.n = 0
        self.anon_refs = {}  # tenant -> the series references of its de-identified study
        self.kept = {}

    def build_tree(self):
        """Writes the three studies: each series one instance of a corpus file with new UIDs and a patient of its own."""
        for study, (kind, series) in TREE.items():
            study_uid = generate_uid()
            for name, source in series.items():
                ds = dcmread(os.path.join(self.args.pydicom_corpus, source))
                ds.StudyInstanceUID = study_uid
                ds.SeriesInstanceUID = generate_uid()
                ds.SOPInstanceUID = generate_uid()
                ds.file_meta.MediaStorageSOPInstanceUID = ds.SOPInstanceUID
                ds.PatientName = "Proof^%s" % study
                ds.PatientID = "PROOF-%s" % study
                ds.InstanceNumber = 1
                dest = os.path.join(self.tree, kind, "proj", study, name, "i1.dcm")
                os.makedirs(os.path.dirname(dest), exist_ok=True)
                ds.save_as(dest, write_like_original=True)
                back = dcmread(dest, stop_before_pixels=True)
                self.originals[name] = (str(back.SOPInstanceUID), str(back.Modality))


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--go", default="go")
    ap.add_argument("--python", default=None, help="a Python with bagit, for bagit --validate (default: the one running this)")
    ap.add_argument("--pydicom-corpus", default=os.environ.get("PYDICOM_TEST_FILES", DEFAULT_CORPUS), help="pydicom's test files directory")
    args = ap.parse_args(argv)
    if args.python is None:
        import sys
        args.python = sys.executable
    p = Proof(args)
    t0 = time.time()
    try:
        p.build_tree()
        p.note("the tree: %s" % {k: sorted(v[1]) for k, v in TREE.items()})
        os.makedirs(p.scratch)
        build_binaries(args.go, p.bin, p.sbin)
        p.setup(TREE)
        downloads_checks.check(p)
    except Failure as failure:
        p.result("the run could continue", False, failure.message)
    finally:
        p.stop()
    print("   (took %.0f s)" % (time.time() - t0), flush=True)
    if p.counts["FAIL"]:
        print("the work directory is kept: %s" % p.work)
    else:
        shutil.rmtree(p.work, ignore_errors=True)
    print()
    print("%d ok, %d FAIL, %d skip" % (p.counts["ok"], p.counts["FAIL"], p.counts["skip"]))
    return 1 if p.counts["FAIL"] else 0
