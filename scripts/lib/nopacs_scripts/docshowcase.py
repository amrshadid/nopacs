# SPDX-License-Identifier: Apache-2.0
"""The installation the pictures and the transcript of the AI assistant features are made on.

One tenant holds a study archived as received (synthetic, with identifiers
that cannot be mistaken for a person's), a chest CT series of public data
archived de-identified, and one file held in quarantine. Three contexts are
saved for it: an operator's plain key and an operator's masked key (the one an
assistant holds); the person at the server's machine reads the audit log. The scenes of nopacs_scripts.docscenes
(SHOWCASE) run commands of the real program with these contexts and show what
each printed; nopacs_scripts.mcptranscript records an assistant's session on
the same installation.

Nothing real is used: the as-received study is a public test file whose
identifying values are replaced by invented ones, the chest CT is a public
series pinned in corpus_manifest.json (fetched by make fetch-corpus).
"""

import os
import re
import shlex
import subprocess
import time

from pydicom import dcmread

from nopacs_scripts import corpus, docscenes, mcptranscript, screensvg, showstable
from nopacs_scripts.checks.tui_real.scene import Scene
from nopacs_scripts.report import Failure

TENANT = "demo"
# The invented identifying values of the as-received study, in the style of the leak test's: none is a real person's,
# and each is searched for in every masked picture and transcript (SEEDED below).
NAME = "Zxqvnt9^Kwalbrix9"
PATIENT_ID = "SEEDID-7K93X9"
OTHER_IDS = ("OPID-W3V9Q9", "OPID-R8M2T9")
ACCESSION = "ACC-QJ48Z9"
BIRTH = "19370529"
STUDY_DATE = "20160229"
STUDY_DESCRIPTION = "Seeded knee follow-up"
STAFF = "Ozmanthe9 Quillfeather9"
SEEDED = (NAME, "Zxqvnt9", "Kwalbrix9", PATIENT_ID, *OTHER_IDS, ACCESSION, BIRTH, STAFF, "Ozmanthe9", "Quillfeather9")
# What the held file carries: invented as well.
HELD_NAME, HELD_ID = "Zxqvnt8^Kwalbrix8", "SEEDID-7K93X8"
SEEDED_HELD = (HELD_NAME, "Zxqvnt8", "Kwalbrix8", HELD_ID)
CHEST_KIND = "chest-ct"
# The names a context is saved under: what a person typing the commands would read.
PLAIN, MASKED = "reviewer", "assistant"
ROOT_UID = "1.2.826.0.1.3680043.8.498.779"


def chest_files(cache=None):
    """The chest CT series' files, in slice order, from the corpus cache; raises Failure naming the command that fetches them."""
    entries = [e for e in corpus.manifest() if e["kind"] == CHEST_KIND]
    paths = [corpus.fetched_path(e, cache) for e in entries]
    for e in entries:
        bad = corpus.check(e, cache)
        if bad:
            raise Failure("the chest CT series of the AI pictures is not whole (%s): run make fetch-corpus" % bad)
    return paths


def attribution():
    """The citation line the chest CT series carries in the manifest."""
    return next(e["attribution"] for e in corpus.manifest() if e["kind"] == CHEST_KIND)


def seeded_study(src_dir, out_dir):
    """Writes the as-received study: three images of a public MR file with the invented identifying values; returns the paths.

    The UIDs are fixed, so the same installation is made every run.
    """
    os.makedirs(out_dir, exist_ok=True)
    study, series = ROOT_UID + ".1", ROOT_UID + ".2"
    paths = []
    for i, src in enumerate(("MR_small.dcm", "MR_small_implicit.dcm", "MR_small_padded.dcm")):
        ds = dcmread(os.path.join(src_dir, src))
        ds.StudyInstanceUID, ds.SeriesInstanceUID = study, series
        ds.SOPInstanceUID = ds.file_meta.MediaStorageSOPInstanceUID = "%s.%d" % (ROOT_UID + ".3", i + 1)
        ds.PatientName, ds.PatientID = NAME, PATIENT_ID
        ds.OtherPatientIDs = list(OTHER_IDS)
        ds.AccessionNumber = ACCESSION
        ds.PatientBirthDate, ds.StudyDate = BIRTH, STUDY_DATE
        ds.StudyDescription, ds.SeriesDescription = STUDY_DESCRIPTION, "Seeded sagittal series"
        ds.InstanceNumber, ds.SeriesNumber = i + 1, 1
        ds.add_new((0x0020, 0x4000), "LT", "Scanned by %s on the night shift" % STAFF)
        p = os.path.join(out_dir, "seeded-%d.dcm" % (i + 1))
        ds.save_as(p, write_like_original=False)
        paths.append(p)
    return paths


def held_file(src_dir, out_dir):
    """Writes the file the de-identifying receiver holds for want of a pixel template: invented identifiers, burned-in text declared."""
    os.makedirs(out_dir, exist_ok=True)
    ds = dcmread(os.path.join(src_dir, "CT_small.dcm"))
    root = ROOT_UID.rsplit(".", 1)[0] + "8"
    ds.StudyInstanceUID, ds.SeriesInstanceUID = root + ".1", root + ".2"
    ds.SOPInstanceUID = ds.file_meta.MediaStorageSOPInstanceUID = root + ".3"
    ds.PatientName, ds.PatientID = HELD_NAME, HELD_ID
    ds.Manufacturer, ds.ManufacturerModelName, ds.StationName = "Imaging Co", "Scan 7", "ST-7"
    ds.BurnedInAnnotation = "YES"
    p = os.path.join(out_dir, "held.dcm")
    ds.save_as(p, write_like_original=False)
    return p


class Showcase(Scene):
    """The installation of the AI features' pictures, and the program run with each of its contexts."""

    def __init__(self, args):
        super().__init__(args)
        self.key_ids = {}  # context name -> the id of its key (the part of the key the audit log names)
        self.quarantine_id = ""
        self.names = {}    # a label or id of this run -> the fixed one the documentation shows
        self.values = {}   # the "{NAME}" of a scene's arguments -> its value in this run

    def m(self, *args):
        """Runs a command of the program on the local socket; the administrator key's holder is named as a person would name it."""
        return super().m(*("site administrator" if a == "whole proof" else a for a in args))

    def url(self):
        """The server's address on the loopback, which serves plain HTTP for a trial."""
        return "http://127.0.0.1:%d" % self.api_port

    def clean_env(self):
        """The process environment without what would point a command at another server or another set of contexts."""
        drop = ("NOPACS_SERVER", "NOPACS_KEY", "NOPACS_DATA_DIR", "NOPACS_CONFIG", "NOPACS_CONTEXT", "NO_COLOR")
        return {k: v for k, v in os.environ.items() if k not in drop}

    def env(self):
        """The environment of a command run by a context: the saved contexts of this installation, nothing else."""
        return dict(self.clean_env(), NOPACS_CONFIG=self.config, NO_COLOR="1", TZ="UTC")

    def run_as(self, context, *args, timeout=170):
        """Runs the program with the context named, or on the server's own socket when the context is "" (the person who runs the server).

        Returns the CompletedProcess; a non-zero exit does not raise.
        """
        who = ["--context", context] if context else ["--data-dir", self.data]
        return subprocess.run([self.bin, *who, *args], capture_output=True, text=True, env=self.env(), cwd=self.work, timeout=timeout,
                              stdin=subprocess.DEVNULL)

    def make_key(self, holder, *flags):
        """Makes a key through the local socket and returns it."""
        return self.m("key", "create", "--holder", holder, *flags).splitlines()[0].strip()

    def save_context(self, name, key):
        """Saves a context of this installation: its server, the key in a private file, and the tenant."""
        self.key_ids[name] = key.split("_")[1]
        keyfile = os.path.join(self.work, name + ".key")
        with open(keyfile, "w") as f:
            f.write(key + "\n")
        os.chmod(keyfile, 0o600)
        made = subprocess.run([self.bin, "context", "add", name, "--server", self.url(), "--key-file", keyfile, "--tenant", TENANT],
                              capture_output=True, text=True, env=dict(self.clean_env(), NOPACS_CONFIG=self.config), timeout=120)
        if made.returncode != 0:
            raise Failure("context add %s: %s" % (name, made.stderr.strip()))

    def populate(self, cache=None):
        """Makes the installation: the tenant, the study as received, the chest CT de-identified, one file held, the keys and their contexts."""
        chest = chest_files(cache)
        self.setup(TENANT)
        self.wait_receivers(tenant=TENANT)
        src = self.args.pydicom_corpus
        sent, out = self.storescu(self.raw_port, seeded_study(src, os.path.join(self.work, "seeded")))
        if sent != 3:
            raise Failure("storescu sent %d of 3 files to the as-received receiver:\n%s" % (sent, out[-600:]))
        sent, out = self.storescu(self.deid_port, chest)
        if sent != len(chest):
            raise Failure("storescu sent %d of %d chest CT files to the de-identifying receiver:\n%s" % (sent, len(chest), out[-600:]))
        total = 3 + len(chest)
        got = self.wait_held(total, tenant=TENANT, timeout=240)
        if got != total:
            raise Failure("the catalog holds %d of %d instances sent" % (got, total))
        # A file the de-identifying receiver cannot clear of burned-in text without a template is held in quarantine.
        doc = os.path.join(self.work, "by-device.json")
        with open(doc, "w") as f:
            f.write('{"bases": ["annex-e/basic:2026d"], "pixelRules": [{"name": "by-device", "redactByTemplate": {}}]}')
        self.m("profile", "create", TENANT, "bydevice", "--document", doc, "--note", "fills by the template of the device")
        self.m("receiver", "update", TENANT, "deid", "--profile", "bydevice@1", "--force", "--force-reason", "a screenshot installation, not patient data")
        self.wait_receivers(receivers=("deid",), tenant=TENANT)
        sent, out = self.storescu(self.deid_port, [held_file(src, os.path.join(self.work, "held"))])
        if sent != 1:
            raise Failure("storescu sent %d of 1 file to the de-identifying receiver:\n%s" % (sent, out[-600:]))
        self.quarantine_id = self.wait_held_file()
        self.config = os.path.join(self.work, "contexts.json")
        # Both hold the operator role, which reads the quarantine as well as the catalog, so that what one is refused and the other
        # is answered is the masking and not the role.
        self.save_context(PLAIN, self.make_key("reviewer", "--role", "operator", "--tenant", TENANT))
        self.save_context(MASKED, self.make_key("assistant", "--role", "operator", "--tenant", TENANT, "--masked"))
        rows = self.mj("catalog", "series", TENANT).get("series", [])
        self.names = showstable.real_names(rows)
        self.values = {}
        for r in rows:
            which = "CHEST" if str(r.get("instanceCount")) == "65" else "RAW"
            self.values[which + "_PATIENT"], self.values[which + "_STUDY"], self.values[which + "_SERIES"] = r["patientLabel"], r["studyLabel"], r["label"]
        self.values["RAW_STUDY_PATH"] = "%s/%s" % (self.values["RAW_PATIENT"], self.values["RAW_STUDY"])
        self.values["QID"] = self.quarantine_id
        self.values["MASKED_ID"], self.values["PLAIN_ID"] = self.key_ids[MASKED], self.key_ids[PLAIN]

    def wait_held_file(self, timeout=90):
        """Waits until the file the receiver cannot clear is held in quarantine; returns its id."""
        deadline = time.time() + timeout
        while time.time() < deadline:
            status, answer = self.call("nopacs.v1.QuarantineService/ListQuarantinedFiles", {"tenant": TENANT, "state": "QUARANTINE_STATE_HELD"})
            if status == 200 and answer.get("files"):
                return answer["files"][0].get("id", "")
            time.sleep(0.5)
        raise Failure("no file was held in quarantine within %d s" % timeout)


# What a masked key's answers must never hold: the invented identifying values of the two files, and the values of the study that
# the catalog withholds from a masked key.
FORBIDDEN = SEEDED + SEEDED_HELD + (STUDY_DESCRIPTION, "Seeded sagittal series", STUDY_DATE)
MCP_NAME = "mcp-session"
# The width of a picture whose scene names none ("cols"): the widest table the scenes print fits, and a longer line of JSON wraps at a space.
COLS = 140


def names():
    """The names of the pictures and transcripts this installation makes."""
    return [s["name"] for s in docscenes.SHOWCASE] + [MCP_NAME]


def fill(arg, values):
    """arg with every {NAME} replaced by the value this run gave NAME."""
    return re.sub(r"\{([A-Z_]+)\}", lambda m: values.get(m.group(1), m.group(0)), arg)


def leaked(text):
    """The forbidden values found in text."""
    return [v for v in FORBIDDEN if v in text]


def step_lines(inst, step, stable):
    """Runs one step of a scene (retrying until its wanted answer when it says to wait); returns the lines it shows, or [] for a hidden one."""
    args = [fill(a, inst.values) for a in step["args"]]
    context = step.get("as", "")
    want_exit = step.get("exit", 0)
    until = step.get("until")
    deadline = time.time() + step.get("wait", 0)
    while True:
        p = inst.run_as(context, *args)
        out = p.stdout + p.stderr
        if p.returncode == want_exit and (not until or re.search(until, out)):
            break
        if time.time() >= deadline:
            raise Failure("%s: exit %d (wanted %d)%s:\n%s" % (" ".join(args), p.returncode, want_exit, "; no answer matching %r" % until if until else "", out[-800:]))
        time.sleep(1)
    if context == MASKED and leaked(out):
        raise Failure("a masked key was answered %s by `nopacs %s`:\n%s" % (leaked(out), " ".join(args), out[-800:]))
    if step.get("hidden"):
        return []
    shown = "nopacs" + (" --context " + context if context else "") + " " + " ".join(shlex.quote(a) for a in args)
    lines = [("cmd", stable.apply(shown))]
    body = stable.apply(p.stdout).rstrip("\n").split("\n") if p.stdout.strip() else []
    if step.get("head") and len(body) > step["head"]:
        body = body[:step["head"]] + ["... (%d more lines)" % (len(body) - step["head"])]
    lines += [("out", t) for t in body]
    if p.stderr.strip():
        lines += [("out", t) for t in stable.apply(p.stderr).rstrip("\n").split("\n")]
    if p.returncode:
        lines.append(("out", "[exit status %d]" % p.returncode))
    return lines


def scene_lines(inst, scene):
    """The lines of a scene's picture: every step's command and what it printed; Failure when a wanted word is not there."""
    stable = showstable.Stable(inst)
    lines = []
    for step in scene["steps"]:
        lines += step_lines(inst, step, stable)
    text = "\n".join(t for _, t in lines)
    lacking = [w for w in scene["words"] if w not in text]
    if lacking:
        raise Failure("scene %s lacks %s; it reads:\n%s" % (scene["name"], ", ".join(repr(w) for w in lacking), text))
    return lines


def compare(path, text):
    """None when the file at path holds text, else a sentence naming the first line that differs."""
    if not os.path.exists(path):
        return "%s does not exist; run make docs-screens" % path
    with open(path, encoding="utf-8") as f:
        old = f.read()
    if old == text:
        return None
    a, b = old.split("\n"), text.split("\n")
    n = next((i for i in range(min(len(a), len(b))) if a[i] != b[i]), min(len(a), len(b)))
    return "%s differs from what the program prints now, first at line %d:\n  committed: %s\n  now:       %s" % (
        path, n + 1, (a[n] if n < len(a) else "(end)")[:200], (b[n] if n < len(b) else "(end)")[:200])


def emit(name, title, lines, out_dir, compare_dir, failures, text_too=False, cols=COLS):
    """Writes the picture of lines (and its text) to out_dir, or compares them with compare_dir's; a difference is appended to failures."""
    screen = screensvg.Transcript(lines, cols=cols)
    files = {name + ".svg": screensvg.render(screen, title=title)}
    if text_too:
        files[name + ".txt"] = screen.text() + "\n"
    for fname, content in files.items():
        if out_dir:
            os.makedirs(out_dir, exist_ok=True)
            with open(os.path.join(out_dir, fname), "w", encoding="utf-8") as f:
                f.write(content)
            print("wrote %s (%d bytes)" % (os.path.join(out_dir, fname), len(content.encode())), flush=True)
            continue
        why = compare(os.path.join(compare_dir, fname), content)
        if why:
            failures.append("%s: %s" % (name, why))
            print("FAIL  %s" % name, flush=True)
        else:
            print("ok    %s" % fname, flush=True)


def run(args, out_dir, compare_dir, only=()):
    """Makes the installation, runs every scene and the assistant's session (or those named in only); returns the list of failures.

    With out_dir the pictures are written there; without it each is compared byte for byte with the file of the same name in compare_dir.
    """
    failures = []
    inst = Showcase(args)
    try:
        print("== setting up the installation of the AI pictures", flush=True)
        inst.populate()
        for scene in docscenes.SHOWCASE:
            if only and scene["name"] not in only:
                continue
            try:
                lines = scene_lines(inst, scene)
            except Failure as why:
                failures.append("scene %s: %s" % (scene["name"], why.message))
                print("FAIL  %s" % scene["name"], flush=True)
                continue
            emit(scene["name"], scene["title"], lines, out_dir, compare_dir, failures, cols=scene.get("cols", COLS))
        if not only or MCP_NAME in only:
            try:
                lines, raw = mcptranscript.record(inst, MASKED, lambda: showstable.Stable(inst))
                bad = leaked("\n".join(raw))
                if bad:
                    raise Failure("the assistant's session holds %s" % bad)
            except Failure as why:
                failures.append("transcript %s: %s" % (MCP_NAME, why.message))
                print("FAIL  %s" % MCP_NAME, flush=True)
            else:
                emit(MCP_NAME, "an assistant's session with nopacs mcp, as a masked key", lines, out_dir, compare_dir, failures, text_too=True)
    finally:
        inst.close()
    return failures
