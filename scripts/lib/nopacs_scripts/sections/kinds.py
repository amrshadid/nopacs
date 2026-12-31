# SPDX-License-Identifier: Apache-2.0
"""The proof, kind of imaging by kind of imaging, from outside the binary.

It builds and runs the real program, sets it up with its own commands, and
takes one small public file (or one built from public files) of each kind of
imaging through every path: received over DICOM (dcmtk's storescu) and by
STOW-RS (dicomweb-client), de-identified, cataloged, read back by DICOMweb,
sent to two DICOM peers, and deleted and purged. Each kind then gets the
checks of what can break that kind: dates and UIDs inside functional
groups, references between objects, burned-in text, text that cannot be
searched, syntaxes no coder handles. Everything is judged by tools that are
not nopacs: pydicom, dcmtk, curl, dicomweb-client, pynetdicom, OpenJPEG
(through pylibjpeg), ffprobe and Pillow.

  kinds.py --go GO --dcmtk DIR [--ffprobe PATH] [--only KIND,...] [--skip KIND,...]      (make prove-kinds)

The files are in the cache (NOPACS_KINDS_CORPUS, default
~/.cache/nopacs/kinds), put there by scripts/tools/fetch-corpus.py. A kind
whose file is missing stops the run, unless --only (or PROVE_KINDS_ONLY)
names the kinds to run: then the others are not looked at. A video kind
whose file could not be built (no ffmpeg coder) is skipped with the reason.

A failed check prints "FAIL" with what it saw and leaves the run failing: it
is a finding about the program, never an accepted outcome, unless the
behavior is the documented one (a hold, a named refusal), which the check
asserts.

Needs: Go, dcmtk, curl, and a Python with pydicom 3, pynetdicom 3, highdicom,
dicomweb-client, Pillow, numpy and pylibjpeg with its openjpeg and libjpeg
plugins (scripts/requirements/prove-kinds.txt).
"""

import argparse
import os
import shutil
import sys
import time

from pydicom import dcmread

from nopacs_scripts import corpus, kindsfiles
from nopacs_scripts.report import Failure
from nopacs_scripts.sections import kinds_common as common
from nopacs_scripts.sections import kinds_delete, kinds_send
from nopacs_scripts.sections.kinds_host import Host, RECEIVERS, SHIFTING, WEB
from nopacs_scripts.sections.kinds_own import shift_can_meet_a_date
from nopacs_scripts.sections.kinds_stow import store_all

GROUPS = ("images", "multiframe", "documents", "rt", "video", "wsi")


def all_kinds():
    """Every kind, in the order the groups list them."""
    from nopacs_scripts.sections import kinds_documents, kinds_images, kinds_multiframe, kinds_rt, kinds_video, kinds_wsi
    out = []
    for mod in (kinds_images, kinds_multiframe, kinds_documents, kinds_rt, kinds_video, kinds_wsi):
        out += mod.KINDS
    return out


def available(k):
    """Why a kind cannot run here (a file of its is not in the cache), or
    None."""
    missing = []
    for spec in k.specs:
        try:
            common.resolve(spec)
        except Failure:
            missing.append(spec)
    return "missing from the cache: %s" % ", ".join(missing) if missing else None


def plan(p, kinds):
    """Makes every kind's copies for every way in (a copy for each receiver
    and one for STOW-RS), each kind's files remapped together under a name
    of their own so no two kinds meet the same instance."""
    number = 1000
    for k in kinds:
        sources = [common.resolve(s) for s in k.specs]
        for tag in k.receivers():
            d = os.path.join(p.files, tag, k.name)
            k.var[tag] = kindsfiles.variant(sources, "%s|%s" % (tag, k.name), d, number, force_meta=(tag == "stow"), label=k.name, keep_names=k.keep_names)
            for e, spec in zip(k.var[tag], k.specs):
                e["support"] = spec in k.support
            number += len(sources)


def outcomes(p, kinds, tag, tenant, recs, by_number):
    """What became of each copy sent by way of tag: archived (its catalog
    row and file), held (its quarantine record) or missing. A file at a
    de-identifying receiver is told again by its Instance Number, since its
    UIDs are new."""
    rows, held_rows = p.archived(recs, tenant), p.held(recs, tenant)
    holds = {h["sop_instance_uid"]: h for h in held_rows}
    held_by_num = {}
    for h in held_rows:
        # A file held after de-identification began carries the UIDs it was
        # given; the file as received, which the quarantine keeps, tells
        # which copy it was by its Instance Number.
        path = os.path.join(p.data, "incoming", tenant, h["incoming"]) if h["incoming"] else ""
        if by_number and os.path.exists(path):
            n = dcmread(path, stop_before_pixels=True, force=True).get("InstanceNumber")
            if n is not None:
                held_by_num[int(n)] = h
    by_sop = {r["uid"]: r for r in rows}
    by_num = {}
    if by_number:
        for r in rows:
            n = dcmread(p.stored_path(r, tenant), stop_before_pixels=True).get("InstanceNumber")
            if n is not None:
                by_num[int(n)] = r
    for k in kinds:
        if tag not in k.var:
            continue
        k.out[tag] = []
        for e in k.var[tag]:
            r = by_num.get(e["number"]) if by_number else by_sop.get(e["sop"])
            if r is not None:
                k.out[tag].append({"state": "archived", "row": r, "path": p.stored_path(r, tenant)})
            elif (held_by_num.get(e["number"]) if by_number else holds.get(e["sop"])) is not None:
                h = held_by_num[e["number"]] if by_number else holds[e["sop"]]
                k.out[tag].append({"state": "held", "hold": h, "why": "held as %s %s" % (h["reason"], h["details"])})
            else:
                k.out[tag].append({"state": "missing", "why": "neither archived nor held"})


def send_all(p, kinds):
    """Sends every kind's copies by DICOM to the five receivers at once and
    by STOW-RS to the second tenant, waits for every reception to end, and
    reads what became of each copy."""
    before = {r: p.receptions(r) for r in RECEIVERS}
    sent = {}
    for rcv in RECEIVERS:
        entries = [e for k in kinds if rcv in k.var for e in k.var[rcv]]
        if not entries:
            continue
        ok, out = p.storescu_files(p.ports[rcv], entries)
        sent[rcv] = (ok, len(entries))
        print("     sent %d of %d files to %s" % (ok, len(entries), rcv), flush=True)
        if ok != len(entries):
            print("     | " + "\n     | ".join(l for l in out.splitlines() if "Failed" in l or "Refus" in l or "Error" in l or "Warning" in l)[:1200], flush=True)
    web_before = p.receptions("web", WEB)
    store_all(p, kinds)
    for rcv in sent:
        recs = p.settle(rcv, before[rcv])
        outcomes(p, kinds, rcv, "lab", recs, rcv != "raw")
    web_recs = p.settle("web", web_before, WEB)
    outcomes(p, kinds, "stow", WEB, web_recs, False)


def send_collided_again(p, kinds, tries=3):
    """Sends again, as another patient, each kind of which a file was held
    for a date at a receiver that shifts dates, when a shift can move that
    date onto another date the file was sent with. The shift is a random one
    for each patient, made new for each run, and the check after rightly
    holds a file in which it finds a date as sent, wherever it came from.
    Another patient has another shift. A date left as it was is held every
    time, so it still fails; so does a file no shift explains, which is not
    sent again."""
    for n in range(1, tries + 1):
        for tag in SHIFTING:
            again = [k for k in kinds if tag in k.out and not k.keep_names and any(
                o["state"] == "held" and o["hold"]["reason"] == "residual_value" and shift_can_meet_a_date(e["path"], o["hold"]["details"])
                for e, o in zip(k.var[tag], k.out[tag]))]
            if not again:
                continue
            for k in again:
                print("     %s: a date of a file at %s can have been shifted onto another it was sent with; sent again as another patient (%d of %d)"
                      % (k.name, tag, n, tries), flush=True)
                old = k.var[tag]
                name = "%s-again%d" % (k.name, n)
                k.var[tag] = kindsfiles.variant([e["source"] for e in old], "%s|%s" % (tag, name), os.path.join(p.files, tag, name),
                                                old[0]["number"], label=name)
                for e, o in zip(k.var[tag], old):
                    e["support"] = o["support"]
            before = p.receptions(tag)
            p.storescu_files(p.ports[tag], [e for k in again for e in k.var[tag]])
            outcomes(p, again, tag, "lab", p.settle(tag, before), True)


def resend_all(p, kinds):
    """Sends the raw copies again after the delete and reads what became of
    each: {kind name: [outcome per copy]}."""
    before = p.receptions("raw")
    entries = [e for k in kinds for e in k.var["raw"]]
    ok, _ = p.storescu_files(p.ports["raw"], entries)
    recs = p.settle("raw", before)
    holds = {h["sop_instance_uid"]: h for h in p.held(recs)}
    archived = {r["uid"] for r in p.archived(recs)}
    out = {}
    for k in kinds:
        out[k.name] = [{"state": "archived"} if e["sop"] in archived else {"state": "held", "hold": holds[e["sop"]]} if e["sop"] in holds
                       else {"state": "missing", "why": "neither archived nor held"} for e in k.var["raw"]]
    return out


def run_kinds(p, kinds):
    """Everything after the setup: copies, sends, the checks of each kind,
    then the delete of all."""
    plan(p, kinds)
    send_all(p, kinds)
    send_collided_again(p, kinds)
    raw_sops = [e["sop"] for k in kinds for e, o in zip(k.var["raw"], k.out["raw"]) if o["state"] == "archived"]
    full, narrow = p.peers
    late = full.wait_for(raw_sops, 240)
    if late:
        print("     the open peer had not been sent %d of %d instances after 240 s" % (len(late), len(raw_sops)), flush=True)
    narrow.wait_for([s for s in raw_sops], 30)
    p.wait_jobs_ended()
    p.failures_by_uid = kinds_send.job_failures(p)
    for k in kinds:
        print("== %s%s" % (k.name, " (%s)" % k.note if k.note else ""), flush=True)
        began = time.time()
        for check in (common.received, common.deidentified, common.cataloged, common.read, kinds_send.sent):
            try:
                check(p, k)
            except Exception as e:  # noqa: BLE001 - one check's own failure is a failed check; the others still run
                p.result("%s %s" % (k.name, check.__name__), False, "the check itself failed: %r" % (e,))
        if k.own:
            try:
                k.own(p, k)
            except Exception as e:  # noqa: BLE001
                p.result("%s own checks" % k.name, False, "the check itself failed: %r" % (e,))
        print("   (%s took %.0f s)" % (k.name, time.time() - began), flush=True)
    if p.args.no_delete:
        return
    print("== deleted and purged", flush=True)
    state = kinds_delete.delete(p, kinds)
    for k in kinds:
        kinds_delete.after_delete(p, k, state)
    kinds_delete.resent(p, kinds, resend_all(p, kinds))


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--go", default="go")
    ap.add_argument("--dcmtk", default="", help="the directory of dcmtk's programs")
    ap.add_argument("--ffprobe", default="ffprobe", help="the ffprobe program that decodes the video streams")
    ap.add_argument("--only", default=os.environ.get("PROVE_KINDS_ONLY", ""), help="kinds to run, comma separated (default all)")
    ap.add_argument("--skip", default="", help="kinds to leave out, comma separated")
    ap.add_argument("--no-delete", action="store_true", help="stop before the delete and purge, leaving the archive for a look")
    ap.add_argument("--binary", default="", help="a built nopacs to run, in place of building the working tree's; needs --server-binary")
    ap.add_argument("--server-binary", default="", help="a built nopacs-server to run")
    args = ap.parse_args(argv)
    kinds = all_kinds()
    names = [k.name for k in kinds]
    only = [n for n in args.only.split(",") if n]
    skip = [n for n in args.skip.split(",") if n]
    bad = [n for n in only + skip if n not in names]
    if bad:
        raise Failure("no kind %s; the kinds are %s" % (bad, ", ".join(names)))
    chosen = [k for k in kinds if (not only or k.name in only) and k.name not in skip]
    p = Host(args)
    runnable = []
    for k in chosen:
        why = available(k)
        if why is None:
            runnable.append(k)
        elif only or k.needs:
            p.skip(k.name, why + ("; run scripts/tools/fetch-corpus.py" if not k.needs else ""))
        else:
            raise Failure("%s %s: run scripts/tools/fetch-corpus.py" % (k.name, why))
    began = time.time()
    try:
        p.install()
        kinds_send.start_peers(p)
        run_kinds(p, runnable)
    finally:
        p.stop_all()
    print()
    print("%d kinds; %d ok, %d FAIL, %d skipped; %.0f s" % (len(runnable), p.counts["ok"], p.counts["FAIL"], p.counts["skip"], time.time() - began))
    if p.counts["FAIL"]:
        print("the work directory is kept: %s" % p.work)
        return 1
    shutil.rmtree(p.work, ignore_errors=True)
