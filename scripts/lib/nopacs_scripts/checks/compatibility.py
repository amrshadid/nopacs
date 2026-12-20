# SPDX-License-Identifier: Apache-2.0
"""Send the same public files into nopacs and out of it with the products that
stand beside it in a hospital or a laboratory, and say what each pair did.

dcmtk, pynetdicom, dicomweb-client, Orthanc and dcm4chee-arc each send the
files to nopacs, receive them from it, and query it and retrieve from it where
they can; pydicom compares what arrived with what was sent, element by
element. Storage commitment and the rejection notes of IHE's Imaging Object
Change Management are asked of nopacs and of dcm4chee-arc in the same words.

Orthanc and dcm4chee-arc run in Docker, named by digest, in containers that
hold this run's id in their names, on free ports, and are removed at the end.

Each check prints one line, "ok" or "FAIL" with what it saw. A difference
passes only when its cause is written in compat/explained.py. The tables of
docs/reference/compatibility.md are then printed, and the page must hold the
same ones; --write puts them there.
"""

import argparse
import collections
import datetime
import importlib.metadata
import os
import re
import shutil
import sys
import warnings

from nopacs_scripts.compat import explained as ex
from nopacs_scripts.compat import files as corpus_files
from nopacs_scripts.compat import page, promises, searches, ways
from nopacs_scripts.compat.host import MAIN, Archive
from nopacs_scripts.compat.products import HOST, Containers, Dcm4chee, Orthanc, Relay, Scp
from nopacs_scripts.paths import ROOT
from nopacs_scripts.report import Failure

PAGE = os.path.join(ROOT, "docs", "reference", "compatibility.md")


class Run:
    """The products, the files and the results of one run."""

    def __init__(self, args, containers):
        self.args, self.containers, self.failed = args, containers, 0
        self.rows, self.queries = [], []
        self.orthanc, self.arc = Orthanc(containers), Dcm4chee(containers)
        containers.find_gateway("orthanc")
        self.p = self.scp = self.relay = None

    def start(self):
        """nopacs and what its senders reach."""
        self.p = Archive(self.args)
        self.files = corpus_files.prepare(self.out("sent"))
        self.p.install(self.orthanc, self.arc)
        self.scp = Scp(self.p.scp_port, "PYNET")
        self.relay = Relay(self.containers.gateway, self.p.api_port)
        self.arc.know("NOPACS", self.p.ports["dcm4chee"])
        self.arc.know("PYNET", self.p.report_port)

    def stop(self, keep):
        for x in (self.scp, self.relay):
            if x:
                x.stop()
        if self.p:
            self.p.stop()
            if not keep:
                shutil.rmtree(self.p.work)

    def out(self, name):
        return os.path.join(self.p.work, name)

    def result(self, ok, name, detail, evidence=()):
        self.failed += not ok
        print("%-4s %s: %s" % ("ok" if ok else "FAIL", name, detail), flush=True)
        for e in list(evidence)[:12] if not ok else ():
            print("     | " + e, flush=True)

    def judge(self, way, got, why, quarantine=()):
        """Compares what stands at the far end with the files sent, and counts
        each as equal, converted, changed or not moved."""
        counts, causes, bad = collections.Counter(), set(), []
        for f in self.files:
            if f.sop in why:
                kind, what = "refused", why[f.sop]
            elif f.sop not in got:
                kind, what = "refused", "it is not there, and nobody said why"
            else:
                kind, what = corpus_files.compare(f.path, got[f.sop])
            counts[kind] += 1
            if kind != "equal":
                numbers, unknown = ex.causes(way, kind, what)
                causes |= numbers
                bad += ["%s %s: %s" % (f.name, kind, u) for u in unknown]
        bad += ["in quarantine: %s" % q for q in quarantine]
        self.rows.append((way, counts, causes))
        self.result(not bad, "%s, %s" % way, ", ".join("%d %s" % (counts[k], k) for k in ("equal", "converted", "changed", "refused") if counts[k]), bad)

    # ---- the sections ----

    def into(self):
        """Every product sends the files to a tenant of its own."""
        p, files, args = self.p, self.files, self.args

        def arrived(way, tenant, why):
            got = p.archived(tenant, len(files) - len(why))
            self.judge(way, {uid: path for uid, (path, _) in got.items()}, why, p.quarantined(tenant).values())
        arrived(ex.INTO_DCMTK, "dcmtk", ways.storescu(args, p.ports["dcmtk"], "NOPACS", files))
        arrived(ex.INTO_PYNETDICOM, MAIN, ways.pynetdicom_store(p.ports[MAIN], "NOPACS", files))
        arrived(ex.INTO_WEB_CLIENT, "web-client", ways.web_client(p.web_url("web-client"), p.key, files))
        self.orthanc.load(files)
        arrived(ex.INTO_ORTHANC, "orthanc", ways.orthanc_sends(self.orthanc, files, p.ports["orthanc"], HOST))
        ways.orthanc_web_server(self.orthanc, p.web_url("orthanc-web", HOST, self.relay.port), p.key)
        arrived(ex.INTO_ORTHANC_WEB, "orthanc-web", ways.orthanc_stows(self.orthanc, files))
        refused = ways.pynetdicom_store(self.arc.dimse, self.arc.aet, files)
        held = [f for f in files if f.sop not in refused]
        why = ways.dcm4chee_sends(args, self.arc, held)
        why.update({uid: "not sent: dcm4chee-arc does not hold it" for uid in refused})
        arrived(ex.INTO_DCM4CHEE, "dcm4chee", why)

    def sent(self):
        """nopacs sends what it archived to every product."""
        p, rows = self.p, [row for _, row in self.p.archived(MAIN, len(self.files)).values()]
        self.judge(ex.TO_DCMTK, *ways.storescp(self.args, p, rows, self.out("storescp")))
        self.scp.keep_in(self.out("scp"))
        why = p.send_all("pynetdicom", rows)
        self.judge(ex.TO_PYNETDICOM, dict(self.scp.paths), why)
        for way, sender, peer in ((ex.TO_ORTHANC, "orthanc", self.orthanc), (ex.TO_ORTHANC_WEB, "orthanc-web", self.orthanc),
                                  (ex.TO_DCM4CHEE, "dcm4chee", self.arc), (ex.TO_DCM4CHEE_WEB, "dcm4chee-web", self.arc)):
            peer.clear()
            why = p.send_all(sender, rows)
            self.judge(way, peer.holds(self.out("to-" + sender)), why)

    def retrieved(self):
        """Every product retrieves what nopacs archived."""
        p, files, args = self.p, self.files, self.args
        self.judge(ex.MOVESCU, *ways.movescu(args, p, files, self.out("movescu")))
        self.judge(ex.GETSCU, *ways.getscu(args, p, files, self.out("getscu")))
        self.judge(ex.PYNETDICOM_MOVE, *ways.pynetdicom_move(p, self.scp, files, self.out("move")))
        self.judge(ex.PYNETDICOM_GET, *ways.pynetdicom_get(p, files, self.out("get")))
        for way, method in ((ex.ORTHANC_MOVE, "C-MOVE"), (ex.ORTHANC_GET, "C-GET")):
            self.judge(way, *ways.orthanc_retrieves(self.orthanc, files, p.ports[MAIN], HOST, method, self.out("orthanc-" + method)))
        ways.orthanc_web_server(self.orthanc, p.web_url(MAIN, HOST, self.relay.port), p.key)
        self.judge(ex.ORTHANC_WADO, *ways.orthanc_wado(self.orthanc, files, self.out("orthanc-wado")))
        self.judge(ex.WEB_CLIENT_WADO, *ways.web_client_retrieve(p.web_url(MAIN), p.key, files, self.out("web-client")))

    def asked(self):
        """The same questions by every product that can ask."""
        p = self.p
        held = p.archived(MAIN, len(self.files)).values()
        paths, labels = [path for path, _ in held], {row["study_uid"]: row["patient"] for _, row in held}
        for name, ask in (("dcmtk `findscu`, C-FIND", searches.by_findscu(self.args, p, p.work)), ("pynetdicom, C-FIND", searches.by_pynetdicom(p)),
                          ("Orthanc, C-FIND", searches.by_orthanc(self.orthanc)), ("Orthanc, QIDO-RS", searches.by_orthanc_web(self.orthanc)),
                          ("dicomweb-client, QIDO-RS", searches.by_web_client(p.web_url(MAIN), p.key))):
            asked, wrong = searches.run(ask, paths, labels)
            questions = {w.split(":")[0] for w in wrong}
            self.queries.append((name, asked, asked - len(questions)))
            self.result(not wrong, "Queries, " + name, "%d of %d questions answered as the files say" % (asked - len(questions), asked), wrong)

    def promised(self):
        """Storage commitment and rejection notes."""
        p = self.p
        self.commitments = promises.commitment_questions(p, self.arc, self.files, self.containers.gateway)
        self.expect("Commitment", self.commitments, ex.COMMITMENTS)
        ct = self.files[0]  # which dcm4chee-arc sent to nopacs before
        self.requested = {"Orthanc": promises.orthanc_commitment(self.orthanc, ct, p.ports["orthanc"], HOST),
                          "dcm4chee-arc": promises.dcm4chee_commitment(self.arc, ct.study)}
        for name, said in self.requested.items():
            self.result(said == ex.REQUESTED[name], "Commitment asked by " + name, said)
        self.rejections = promises.rejections(p, self.arc, self.out("notes"))
        self.expect("Rejection", self.rejections, ex.REJECTIONS)

    def expect(self, what, got, want):
        """Each archive's answer is the one written down for it."""
        for question, answer in got.items():
            said = (answer["nopacs"], answer["dcm4chee-arc"])
            self.result(said == want[question], "%s, %s" % (what, question), "nopacs %s; dcm4chee-arc %s" % said)

    def versions(self):
        """The line that names the day and every product's version."""
        _, dcmtk = ways.tool(self.args, "storescu", "--version")
        installed = ["%s %s" % (m, importlib.metadata.version(m)) for m in ("pynetdicom", "dicomweb-client", "pydicom")]
        return "%s with dcmtk %s, %s, Orthanc %s, dcm4chee-arc %s." % (
            datetime.date.today().isoformat(), re.search(r"v(\d[\d.]*)", dcmtk).group(1), ", ".join(installed), self.orthanc.version, self.arc.version)


def check(args, containers):
    """Runs every section; returns how many checks failed."""
    run = Run(args, containers)
    done = False
    try:
        run.start()
        run.into()
        run.sent()
        run.retrieved()
        run.asked()
        run.promised()
        text = page.block(run.versions(), run.files, run.rows, run.queries, run.commitments, run.requested, run.rejections)
        print("\n" + text)
        if args.write and not run.failed:
            page.write(PAGE, text)
        run.result(page.same(page.split(PAGE)[1], text), "The page", "docs/reference/compatibility.md says what this run saw")
        done = run.failed == 0
    finally:
        run.stop(keep=not done)
        if not done and run.p:
            print("the work directory is kept: " + run.p.work, flush=True)
    return run.failed


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--go", default="go")
    ap.add_argument("--dcmtk", default="", help="the directory of dcmtk's programs; default: the PATH")
    ap.add_argument("--docker", default="docker", help="the docker program, which runs Orthanc and dcm4chee-arc")
    ap.add_argument("--work", default="/tmp", help="where the work directory is made; a short path, since a socket's path is bounded")
    ap.add_argument("--write", action="store_true", help="write the results to the page, when every check passed")
    args = ap.parse_args(argv)
    args.python = sys.executable
    for tool in ("curl", args.docker, *(os.path.join(args.dcmtk, t) for t in ("storescu", "storescp", "findscu", "movescu", "getscu"))):
        if not shutil.which(tool):
            raise Failure("check-compatibility: %s is needed" % tool)
    # What pydicom says of the odd values of old public files is not a result.
    warnings.filterwarnings("ignore")
    containers = Containers(args.docker)
    try:
        failed = check(args, containers)
    finally:
        containers.close()
    print("%d checks failed" % failed)
    return 1 if failed else 0
