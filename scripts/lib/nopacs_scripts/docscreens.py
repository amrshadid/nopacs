# SPDX-License-Identifier: Apache-2.0
"""The documentation's screenshots of the interactive program, made by script.

An installation is built the way the real-server check of the program builds
one (a real nopacs-server on a short /tmp directory, a tenant with a directory
storage, two receivers and a key), public corpus files are sent into it with
dcmtk, and one file is held in quarantine for want of a pixel template. The
program is then run on a pseudo-terminal through the scenes of
nopacs_scripts.docscenes: each presses keys from the home screen and names the
words the screen must show. generate() writes one SVG per scene; check() runs
the same scenes and writes nothing, so a screen the documentation shows that
the program no longer draws is found by the words it lacks. Labels, times and
ports differ from run to run, which is why the check reads words, not bytes.

Linux and macOS only: Windows has no pty module.
"""

import os
import re
import subprocess
import time

from pydicom import dcmread

from nopacs_scripts import doccalls, docshowcase, screensvg
from nopacs_scripts.checks.tui_real.scene import Scene
from nopacs_scripts.docscenes import SCENES, TRANSCRIPTS
from nopacs_scripts.ptyterm import Study
from nopacs_scripts.report import Failure
from nopacs_scripts.whole import make_study

KEYS = {
    "up": "\x1b[A", "down": "\x1b[B", "right": "\x1b[C", "left": "\x1b[D", "enter": "\r", "esc": "\x1b", "tab": "\t",
    "space": " ", "pgdown": "\x1b[6~", "pgup": "\x1b[5~",
}
MAKER, MODEL, STATION = "Imaging Co", "Scan 7", "ST-7"
# What the pictures must not carry from this machine: the run's directory, and the build's version string.
REDACT = (
    (r"/tmp/nopacs-tui\.\w+/data/run/nopacs\.sock", "/var/lib/nopacs/run/nopacs.sock"),
    (r"http://127\.0\.0\.1:\d+", "http://127.0.0.1:8443"),
    (r"v\d+\.\d+\.\d+-\d+-[0-9a-f]+(?:\+dirty)?", "v0.0.0-dev"),
)


class Installation(Scene):
    """The scene of the program's real-server check, with the two studies it seeds and one file held in quarantine."""

    def m(self, *args):
        """Runs a command of the program; the key the base setup makes is held by a name that reads well in a picture."""
        return super().m(*("API client" if a == "whole proof" else a for a in args))

    def url(self):
        """The server's address on the loopback, which serves plain HTTP for a trial."""
        return "http://127.0.0.1:%d" % self.api_port

    def clean_env(self):
        """The process environment without what would point a command at another server."""
        return {k: v for k, v in os.environ.items() if k not in ("NOPACS_SERVER", "NOPACS_KEY", "NOPACS_DATA_DIR", "NOPACS_CONFIG", "NOPACS_CONTEXT")}

    def populate(self):
        """The installation, its two studies, and a CT image the de-identifying receiver holds for want of a pixel template."""
        self.setup()
        self.wait_receivers()  # a study sent as the receivers bind can find no one listening
        self.seed()
        out = os.path.join(self.work, "corpus-held")
        files = make_study(self.args.pydicom_corpus, out, "Held^Patient", "HELD-1", ["CT_small.dcm"])
        ds = dcmread(files[0])
        ds.Manufacturer, ds.ManufacturerModelName, ds.StationName = MAKER, MODEL, STATION
        ds.BurnedInAnnotation = "YES"
        ds.save_as(files[0], write_like_original=False)
        doc = os.path.join(self.work, "by-device.json")
        with open(doc, "w") as f:
            f.write('{"bases": ["annex-e/basic:2026d"], "pixelRules": [{"name": "by-device", "redactByTemplate": {}}]}')
        self.m("profile", "create", "lab", "bydevice", "--document", doc, "--note", "fills by the template of the device")
        self.m("receiver", "update", "lab", "deid", "--profile", "bydevice@1", "--force", "--force-reason", "a screenshot installation, not patient data")
        self.role_keys = {}  # role -> the key made for it, to start the program or a client as that role
        for holder, role in (("export job", "reader"), ("viewer app", "writer"), ("on-call", "operator")):
            self.role_keys[role] = self.m("key", "create", "--holder", holder, "--role", role, "--tenant", "lab").splitlines()[0].strip()
        # A saved context, as a person who was given the reader's key file would have made it.
        self.config = os.path.join(self.work, "contexts.json")
        keyfile = os.path.join(self.work, "reader.key")
        with open(keyfile, "w") as f:
            f.write(self.role_keys["reader"] + "\n")
        os.chmod(keyfile, 0o600)
        made = subprocess.run([self.bin, "context", "add", "lab1", "--server", self.url(), "--key-file", keyfile, "--tenant", "lab"],
                              capture_output=True, text=True, env=dict(self.clean_env(), NOPACS_CONFIG=self.config), timeout=120)
        if made.returncode != 0:
            raise Failure("context add: %s" % made.stderr.strip())
        self.wait_receivers(receivers=("deid",))
        sent, output = self.storescu(self.deid_port, files)
        if sent != 1:
            raise Failure("storescu sent %d of 1 file to the de-identifying receiver:\n%s" % (sent, output[-600:]))
        deadline = time.time() + 90
        while time.time() < deadline:
            status, answer = self.call("nopacs.v1.QuarantineService/ListQuarantinedFiles", {"tenant": "lab", "state": "QUARANTINE_STATE_HELD"})
            if status == 200 and answer.get("files"):
                return
            time.sleep(0.5)
        raise Failure("no file was held in quarantine within 90 s")


def settle(s, quiet=0.45, limit=12.0):
    """Reads until the screen has stopped changing for quiet seconds and no longer says it waits for the server.

    The program takes keys written together as one paste and answers some
    keys by asking the server, so each key is given time to show its effect
    before the next.
    """
    end = time.time() + limit
    last, since = None, time.time()
    while time.time() < end:
        s.read(0.1)
        text = s.screen.text()
        if text != last:
            last, since = text, time.time()
        elif time.time() - since >= quiet and "waiting for the server" not in text:
            return


def choose(s, place):
    """Moves the menu's selection ("› ") to the place named and presses enter on it."""
    marker = "\u203a " + place
    for key in [KEYS["down"]] * 40 + [KEYS["up"]] * 40:
        if marker in s.screen.text():
            s.press(KEYS["enter"])
            settle(s)
            return
        s.press(key)
        settle(s, quiet=0.15)
    raise Failure("the screen offers no place %r:\n%s" % (place, s.screen.text()))


def drive(s, steps):
    """Press each step on the program: a key's name (KEYS), 'KEY*N' (the key N times), 'choose:PLACE', 'type:TEXT', or a single character; the screen settles after each."""
    for step in steps:
        key, _, times = step.partition("*")
        if times.isdigit() and key in KEYS:
            for _ in range(int(times)):
                s.press(KEYS[key])
                settle(s, quiet=0.12)
            settle(s)
            continue
        if step.startswith("choose:"):
            choose(s, step[len("choose:"):])
            continue
        if step.startswith("type:"):
            for ch in step[len("type:"):]:
                s.press(ch)
                settle(s, quiet=0.2)
        elif step in KEYS:
            s.press(KEYS[step])
        elif len(step) == 1:
            s.press(step)
        else:
            raise Failure("unknown step %r" % step)
        settle(s)


def masked(screen, work):
    """Overwrite, in the screen's cells, what names this machine (see REDACT), keeping every other cell where it is."""
    rows = []
    for r, row in enumerate(screen.grid):
        text = "".join(row)
        for pattern, repl in REDACT:
            text = re.sub(pattern, lambda m, repl=repl: repl.ljust(len(m.group(0)))[:len(m.group(0))], text)
        screen.grid[r][:] = list(text)
        rows.append(text)
    if any(work in t for t in rows):
        raise Failure("the screen still names the run's directory %s:\n%s" % (work, "\n".join(rows)))


def run_scene(inst, scene):
    """Runs one scene on a fresh program; returns (the screen's Screen, the words it lacks)."""
    cols, rows = scene.get("size", (110, 32))
    # A scene "as" a role starts the program the way that role's holder does: over the network address with the key
    # made for the role, not on the server machine's local socket; the context file is the installation's own.
    extra = {"NOPACS_CONFIG": inst.config}
    if scene.get("as"):
        extra.update({"NOPACS_SERVER": inst.url(), "NOPACS_KEY": inst.role_keys[scene["as"]], "NOPACS_DATA_DIR": ""})
    s = Study(inst.bin, inst.data, cols=cols, rows=rows, env_extra=extra, env_drop=("NOPACS_SERVER", "NOPACS_KEY", "NOPACS_CONTEXT", "NO_COLOR"), cwd=inst.work)
    inst.terminals.append(s)
    try:
        if not s.wait_for("Tenants", 30):
            raise Failure("scene %s: the home screen never drew:\n%s" % (scene["name"], s.screen.text()))
        settle(s)
        drive(s, scene["keys"])
        text = s.screen.text()
        lacking = [w for w in scene["words"] if w not in text]
        masked(s.screen, inst.work)
        return s.screen, lacking
    finally:
        if s.proc.poll() is None:
            s.proc.kill()
            s.proc.wait()
        try:
            os.close(s.master)
        except OSError:
            pass


def run(args, out_dir, compare_dir=None):
    """Makes the installations and runs every scene and transcript (or those named in args.only); writes each as out_dir/NAME.svg unless out_dir is None.

    Returns the list of failures: each names the scene and the words missing.
    A transcript whose tool is not on this machine is skipped, with the reason printed, and is not a failure.
    The pictures of the AI features (nopacs_scripts.docshowcase) are made on an installation of their own, after the program's
    screens; without out_dir each is compared byte for byte with the file of the same name in compare_dir.
    """
    only = [n for n in args.only.split(",") if n]
    program = {sc["name"] for sc in SCENES} | {sc["name"] for sc in TRANSCRIPTS}
    known = program | set(docshowcase.names())
    if set(only) - known:
        raise Failure("no scene %s; scenes are %s" % (sorted(set(only) - known), ", ".join(sorted(known))))
    failures = []
    if not only or set(only) & program:
        failures += run_program(args, out_dir, only)
    if not only or set(only) & set(docshowcase.names()):
        failures += docshowcase.run(args, out_dir, compare_dir, only)
    return failures


def run_program(args, out_dir, only):
    """The program's screens and the API transcripts, on one installation; returns the failures."""
    inst = Installation(args)
    failures = []

    def finish(name, title, screen, lacking, height=None):
        """Records one result: a failure naming the words missing, or the picture written (or the scene's pass in a check)."""
        if args.dump:
            print("---- %s\n%s" % (name, screen.text()))
        if lacking:
            failures.append("scene %s: the screen lacks %s; it reads:\n%s" % (name, ", ".join(repr(w) for w in lacking), screen.text()))
            print("FAIL  %s" % name, flush=True)
        elif out_dir:
            svg = screensvg.render(screen, title=title, rows=height)
            path = os.path.join(out_dir, name + ".svg")
            with open(path, "w", encoding="utf-8") as f:
                f.write(svg)
            print("wrote %s (%d bytes)" % (path, len(svg.encode())), flush=True)
        else:
            print("ok    %s" % name, flush=True)

    try:
        print("== setting up the installation", flush=True)
        inst.populate()
        if out_dir:
            os.makedirs(out_dir, exist_ok=True)
        for scene in SCENES:
            if only and scene["name"] not in only:
                continue
            screen, lacking = run_scene(inst, scene)
            finish(scene["name"], scene["title"], screen, lacking, scene.get("height"))
        for call in TRANSCRIPTS:
            if only and call["name"] not in only:
                continue
            try:
                lines = doccalls.capture(inst, call, args)
            except doccalls.Skip as why:
                print("skip  %s: %s" % (call["name"], why), flush=True)
                continue
            screen = screensvg.Transcript(lines)
            text = screen.text()
            finish(call["name"], call["title"], screen, [w for w in call["words"] if w not in text])
    finally:
        inst.close()
    return failures
