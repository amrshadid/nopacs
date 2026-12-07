# SPDX-License-Identifier: Apache-2.0
"""The scene every scenario of the interactive program's real-server check runs in.

A Scene is the installation of nopacs_scripts.whole (a real nopacs-server on a
short /tmp directory, tenant "lab" with a directory storage and the receivers
"raw" and "deid") with the public corpus sent into it by dcmtk, and the
program started under a pseudo-terminal against its local socket. A scenario
is a module beside this one, named scenario_*.py, with run(scene).
"""

import os
import re
import shutil
import subprocess

from nopacs_scripts.ptyterm import Study
from nopacs_scripts.report import Failure
from nopacs_scripts.whole import Proof, make_study

# What the server must not hand the program from the caller's own shell: the
# program reaches the server through its data directory's socket.
DROP = ("NOPACS_SERVER", "NOPACS_KEY", "NO_COLOR")


class Check(Failure):
    """A failed expectation; the message carries the screen text."""


class Scene(Proof):
    """The installation, the files sent into it and the programs started on it."""

    def __init__(self, args):
        super().__init__(args, prefix="nopacs-tui.")
        self.counts["skip"] = 0
        self.sent = {}       # patient id -> {"files": [paths], "study": uid, "series": uid}
        self.studies = []    # one dict per study sent
        self.terminals = []  # every Study started, to be ended in close()
        self.peers = []      # every peer started, stopped in close()

    # ---- the installation ----

    def seed(self):
        """Sends two studies of two patients, as received, and waits until the catalog holds them.

        Patient TUI-A has one study with one series of three MR files; patient
        TUI-B one study with one CT file. Each file has its own SOP Instance UID.
        """
        out = os.path.join(self.work, "corpus")
        a = make_study(self.args.pydicom_corpus, out, "Tui^Alpha", "TUI-A", ["MR_small.dcm", "MR_small_implicit.dcm", "MR_small_padded.dcm"])
        b = make_study(self.args.pydicom_corpus, out, "Tui^Beta", "TUI-B", ["CT_small.dcm"])
        for pid, files in (("TUI-A", a), ("TUI-B", b)):
            sent, output = self.storescu(self.raw_port, files)
            if sent != len(files):
                raise Failure("storescu sent %d of %d files for %s:\n%s" % (sent, len(files), pid, output[-800:]))
            self.sent[pid] = files
        total = len(a) + len(b)
        got = self.wait_held(total)
        if got != total:
            raise Failure("the catalog holds %d of %d instances sent" % (got, total))

    def build(self):
        """Builds the two binaries (or copies those given); a failed build is a failure with its reason."""
        try:
            super().build()
        except subprocess.CalledProcessError as e:
            raise Failure("building %s failed with status %d" % (e.cmd[-1], e.returncode))

    # ---- the program ----

    def program(self, cols=120, rows=40):
        """Starts the program on a pseudo-terminal of the size given, against this installation."""
        s = Study(self.bin, self.data, cols=cols, rows=rows, env_drop=DROP, cwd=self.work)
        self.terminals.append(s)
        return s

    def choose(self, s, place, tab=False, timeout=0.3):
        """On a screen whose places are an arrow list (the tenant's): moves the selection to the place named, down and then up, and presses enter on it.

        A screen is worked by the arrows and enter, so a scenario names the
        action by the words the screen draws beside it; with tab, the menu tab
        opens over a list's row is opened first.
        """
        if tab:
            s.press("\t")
        marker = "\u203a " + place
        for key in ["\x1b[B"] * 40 + ["\x1b[A"] * 40:
            if s.wait_for(marker, timeout):
                s.press("\r")
                return
            s.press(key)
        raise Check("the screen offers no place %r:\n%s" % (place, s.screen.text()))

    def expect(self, s, text, what, timeout=20.0):
        """Waits for text on s's screen; on failure raises Check with what was expected and the screen."""
        if s.wait_for(text, timeout):
            print("ok    " + what, flush=True)
            return
        raise Check("FAIL  %s: waited for %r; the screen reads:\n%s" % (what, text, screen_box(s)))

    def require(self, ok, what, s=None):
        """Records one assertion; a false one raises Check, with s's screen when given."""
        if ok:
            print("ok    " + what, flush=True)
            return
        raise Check("FAIL  %s%s" % (what, ("; the screen reads:\n" + screen_box(s)) if s else ""))

    def select_row(self, s, pattern, what):
        """Moves the list's cursor (the row marked "> ") to the first row matching the regular expression pattern, by the down and up arrows.

        The labels the archive gives patients, studies and series are random,
        so a scenario finds a row by what it holds, not by its place.
        """
        s.read(0.2)
        rows = s.screen.text().split("\n")
        here = next((i for i, r in enumerate(rows) if r.startswith("> ")), None)
        there = next((i for i, r in enumerate(rows) if r[:2] in ("> ", "  ") and re.search(pattern, r)), None)
        self.require(here is not None and there is not None, "%s: a row of the list matches %r" % (what, pattern), s)
        s.press(("\x1b[B" if there > here else "\x1b[A") * abs(there - here))
        s.read(0.3)
        self.require(re.search(pattern, rows_marked(s)) is not None, "%s: the cursor is on it" % what, s)

    def quit(self, s, how="q"):
        """Quits the program with the key given and requires status 0 and a restored terminal."""
        s.press(how)
        code = s.finish()
        self.require(code == 0, "%s ends the program with status 0 (got %r)" % (repr(how), code))
        self.require(s.restored(), "the alternate screen was left and the cursor shown again")

    # ---- the end ----

    def close(self):
        """Ends every process this scene started and removes its directory by its full name."""
        for s in self.terminals:
            if s.proc.poll() is None:
                s.proc.kill()
                s.proc.wait()
                try:
                    os.close(s.master)
                except OSError:
                    pass
        for p in self.peers:
            p.stop()
        self.stop()
        shutil.rmtree(self.work, ignore_errors=True)


def screen_box(s):
    """The screen's text with its rows numbered, for a failure's message."""
    s.read(0.2)
    return "\n".join("%2d| %s" % (i, row) for i, row in enumerate(s.screen.text().split("\n")))


def rows_marked(s):
    """The row of the screen the list's cursor ("> ") is on, or ''."""
    return next((r for r in s.screen.text().split("\n") if r.startswith("> ")), "")
