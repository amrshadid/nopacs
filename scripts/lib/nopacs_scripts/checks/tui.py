# SPDX-License-Identifier: Apache-2.0
"""Run the built nopacs binary's interactive program under a pseudo-terminal.

This is the outside check of internal/tui: a tool that is not NoPACs' own
code (Python's pty module, a real pseudo-terminal) starts the real binary against
the in-process fake server (internal/testkit/cmd/ptyserve), presses keys, reads what the
program draws, quits, and asserts what the terminal was left in. It uses only
the standard library, so it runs wherever python3 does.

The screen is read through a small terminal emulator (class Screen in
nopacs_scripts.ptyterm): Bubble Tea redraws by differences, so a word that changed can be split
by cursor movements in the raw bytes and is whole only on the screen.

It shows, on the built binary and not on a test double:

  * the program opens on a terminal with no arguments and draws its screens;
  * a quit key ends it with status 0, and the terminal is restored: the
    alternate screen entered, then left, and the cursor shown again after;
  * a SIGTERM sent mid-study ends it with status 0 and the same restoration;
    a SIGINT sent mid-study ends it with status 130 and the same;
  * the list of tenants asks the server for a page at a time (the helper counts
    the calls the server really answered);
  * a batch delete form shows its preview and deletes nothing until the tenant's
    name is typed;
  * the arrows and enter alone walk from home to a series, through a tenant
    and its catalog;
  * "/" opens the bar, which offers a place by the words typed, and an
    action, without asking the server; enter lands on the place with the
    path through its tenant, and esc goes back to the tenant;
  * with no server named anywhere it opens on a screen that asks for one
    (the address and a key file) instead of ending with a usage error, and
    esc quits it;
  * with output that is not a terminal, or with any argument, it does not open:
    the usage line and exit status 2, as before.

Usage: tui.py --binary PATH --helper PATH
Linux and macOS only: Windows has no pty module.
"""

import argparse
import os
import pty
import signal
import subprocess
import tempfile

from nopacs_scripts.ptyterm import ENTER_ALT, Study
from nopacs_scripts.report import Failure

failures = []


def check(ok, what):
    """Record one assertion and print its result."""
    print(("ok    " if ok else "FAIL  ") + what)
    if not ok:
        failures.append(what)


def line_reads(line, first, last):
    """Whether a screen line, borders and padding aside, begins with first and ends with last."""
    words = line.strip().rstrip("│").strip()
    return words.startswith(first) and words.endswith(last)


def helper_stats(helper):
    """Ask the helper how many calls each method has had."""
    helper.stdin.write(b"stats\n")
    helper.stdin.flush()
    line = helper.stdout.readline().decode()
    return dict((k, int(v)) for k, v in (p.split("=") for p in line.split()[1:]))


def start_helper(path, *args):
    """Start the fake server helper and return it with its data directory."""
    helper = subprocess.Popen([path, *args], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
    line = helper.stdout.readline().decode().strip()
    if not line.startswith("DATADIR="):
        raise Failure("the helper did not start: %r" % line)
    return helper, line[len("DATADIR="):]


def stop_helper(helper):
    helper.stdin.close()
    try:
        helper.wait(timeout=5)
    except subprocess.TimeoutExpired:
        helper.kill()


def scenario_quit(binary, helper_path):
    print("-- quit with q")
    helper, datadir = start_helper(helper_path)
    try:
        s = Study(binary, datadir)
        check(s.wait_for("local operator"), "the header says who is connected")
        check(s.wait_for("Audit log"), "the menu is drawn")
        # The frame's second line holds the screen's title at the left and who
        # is connected at the right; read whole off the emulated screen, it
        # proves the redraw by differences put every cell where it belongs.
        check(any(line_reads(l, "Home", "local operator (user 501)") for l in s.screen.text().splitlines()),
              "the header line reads whole on the screen")
        s.press("1")
        check(s.wait_for("t000"), "the tenant list is drawn after a key")
        # The row's state is cut to leave the creation time whole at 80
        # columns; the note under the list says the reason in full for the row
        # the cursor is on.
        s.press("\x1b[B")
        check(s.wait_for("is unreachable: connection refused"), "a tenant that is not ready shows its reason")
        s.press("q")
        code = s.finish()
        check(code == 0, "q ends the program with status 0 (got %r)" % code)
        check(s.restored(), "the alternate screen was left and the cursor shown")
        check(ENTER_ALT in s.raw, "the program used the alternate screen")
    finally:
        stop_helper(helper)


def scenario_signal(binary, helper_path, sig, expect_code, name):
    print("-- %s mid-study" % name)
    helper, datadir = start_helper(helper_path)
    try:
        s = Study(binary, datadir)
        check(s.wait_for("local operator"), "the program is up")
        s.press("1")
        check(s.wait_for("t000"), "the list is on screen when the signal arrives")
        os.kill(s.proc.pid, sig)
        code = s.finish()
        check(code == expect_code, "%s ends the program with status %d (got %r)" % (name, expect_code, code))
        check(s.restored(), "after %s the alternate screen was left and the cursor shown" % name)
    finally:
        stop_helper(helper)


def scenario_paging(binary, helper_path):
    print("-- paging on demand, 250 tenants")
    helper, datadir = start_helper(helper_path, "-tenants", "250")
    try:
        s = Study(binary, datadir)
        check(s.wait_for("local operator"), "the program is up")
        s.press("1")
        check(s.wait_for("[100+ rows]"), "the list says 100+ rows after the first page")
        # The list also fetches its first page again every few seconds by
        # itself, so a total of calls depends on how long the check took. The
        # helper counts apart the requests that carry a page token: those are
        # the pages after the first, and only scrolling asks for them.
        stats = helper_stats(helper)
        check(stats.get("ListTenants", 0) >= 1 and not stats.get("ListTenantsNext"), "the first page was fetched when the list opened, and no other")
        for _ in range(60):
            s.press("\x1b[B")
        # An absent call cannot be waited for: this dwell can only let a wrong
        # fetch show, never fail a right program.
        s.read(0.5)
        check(not helper_stats(helper).get("ListTenantsNext"), "60 rows down, still one page")
        for _ in range(40):
            s.press("\x1b[B")
        # The screen is drawn as differences, so one changed digit is not a
        # word to look for; the server's own count of the page calls it
        # answered is the proof.
        calls = 0

        def second_page_fetched():
            nonlocal calls
            calls = helper_stats(helper).get("ListTenantsNext", 0)
            return calls >= 1

        s.wait_until(second_page_fetched)
        check(calls == 1, "near the end of the first page the second is fetched (%d page calls)" % calls)
        check(s.wait_for("[200+ rows]"), "the screen then says 200+ rows")
        s.read(0.3)
        check(helper_stats(helper).get("ListTenantsNext") == 1, "exactly two pages fetched, not the third")
        s.press("q")
        check(s.finish() == 0, "q ends the program")
    finally:
        stop_helper(helper)


def scenario_small_and_resize(binary, helper_path):
    print("-- resize")
    helper, datadir = start_helper(helper_path)
    try:
        s = Study(binary, datadir, cols=80, rows=24)
        check(s.wait_for("local operator"), "the program is up at 80 by 24")
        s.resize(30, 30)
        check(s.wait_for("terminal too small"), "a terminal too small says so after a resize")
        s.resize(200, 50)
        s.press("2")
        check(s.wait_for("nightly export"), "after resizing back the screens draw again")
        s.press("q")
        check(s.finish() == 0, "q ends the program")
    finally:
        stop_helper(helper)


def choose(s, words, tab=False, timeout=5.0):
    """Does the action named by its words, by the arrows and enter, as a person does.

    With tab, the menu tab opens over a list's row is opened first. The
    selection moves down, and turns at the end of the menu, until the screen
    marks the action, then enter does it. False when the screen never marks it.

    Every key is followed by waiting for the screen to change: the next key is
    pressed only when the program has drawn the last one's effect, so a slow
    machine cannot make the selection run past the action. A key that changes
    nothing for that long means the selection is at an end of the menu, so
    the timeout is generous: a slow machine draws late, never in seconds.
    """
    marker = "\u203a " + words

    def pressed(key):
        before = s.screen.text()
        s.press(key)
        return s.wait_until(lambda: s.screen.text() != before, timeout)

    if tab and not pressed("\t"):
        return False
    key, turns = "\x1b[B", 0
    for _ in range(80):
        if s.wait_for(marker, 0.2):
            s.press("\r")
            return True
        if not pressed(key):
            turns += 1
            if turns > 2:
                return False
            key = "\x1b[A" if key == "\x1b[B" else "\x1b[B"
    return False


def scenario_batch_delete_preview(binary, helper_path):
    print("-- a batch delete shows its preview and deletes nothing until confirmed")
    helper, datadir = start_helper(helper_path)
    try:
        s = Study(binary, datadir, cols=120, rows=40)
        check(s.wait_for("local operator"), "the program is up")
        s.press("1")
        check(s.wait_for("t000"), "the tenant list is drawn")
        s.press("\r")
        check(s.wait_for("Tenant t000"), "the tenant's screen is drawn")
        s.press("\r")
        check(s.wait_for("Patients of t000"), "the catalog is listed")
        s.press(" ")
        check(s.wait_for("[x]"), "space marks the patient")
        check(choose(s, "view the selection", tab=True) and s.wait_for("Selection of t000"), "choosing view the selection shows it")
        check(choose(s, "batch delete", tab=True) and s.wait_for("Delete a batch in t000"), "the batch form is drawn, its targets the selection")
        s.press("\tduplicates of an earlier import\r")
        check(s.wait_for("Confirm token"), "the preview shows the token the batch must carry")
        # The token's label is drawn before the rest of the preview: wait for
        # the whole of what is checked, not for the first of its words.
        def preview_whole():
            text = s.screen.text()
            return ("pat-a" in text and any(line_reads(l, "│ Targets", "1") for l in text.splitlines())
                    and "fake-batch." in text)

        check(s.wait_until(preview_whole), "the preview names the target and its totals")
        stats = helper_stats(helper)
        check(stats.get("DeleteBatch") == 1, "one call was made, the preview (got %r)" % stats.get("DeleteBatch"))
        check(choose(s, "confirm") and s.wait_for("deletes each target in turn"), "the confirmation asks for the tenant's name")
        s.press("t00\r")
        check(s.wait_for("type t000 exactly"), "a half-typed name is refused")
        stats = helper_stats(helper)
        check(stats.get("DeleteBatch") == 1 and not stats.get("ListJobs"), "nothing was deleted: still the one preview call")
        s.press("\x03")
        code = s.finish()
        check(code == 0, "ctrl+c ends the program with status 0 (got %r)" % code)
        check(s.restored(), "the alternate screen was left and the cursor shown")
    finally:
        stop_helper(helper)


def scenario_walk_by_arrows(binary, helper_path):
    print("-- walk to a series by arrows and enter only")
    helper, datadir = start_helper(helper_path)
    try:
        s = Study(binary, datadir, cols=120, rows=40)
        check(s.wait_for("Audit log"), "the program is up")
        s.press("\r")
        check(s.wait_for("t000"), "enter on home opens the selected place, the tenants")
        s.press("\r")
        check(s.wait_for("Tenant t000") and s.wait_for("› catalog"), "enter opens the tenant, its catalog selected")
        s.press("\x1b[B")
        check(s.wait_for("› nodes"), "down moves the selection to the next place")
        s.press("\x1b[A")
        check(s.wait_for("› catalog"), "up moves it back")
        s.press("\r")
        check(s.wait_for("Patients of t000") and s.wait_for("pat-a"), "enter opens the catalog")
        s.press("\r")
        check(s.wait_for("Studies of pat-a") and s.wait_for("stu-1"), "enter opens the patient's studies")
        s.press("\r")
        check(s.wait_for("Series of pat-a/stu-1") and s.wait_for("ser-1"), "enter opens the study's series")
        s.press("\r")
        check(s.wait_for("Instances of ser-1"), "enter opens the series")
        first = s.screen.text().splitlines()[0]
        check("t000" in first and "Tenants" in first, "the path names the tenant the walk went through: %r" % first)
        s.press("q")
        check(s.finish() == 0, "q ends the program")
    finally:
        stop_helper(helper)


def scenario_jump_with_bar(binary, helper_path):
    print("-- jump to a place with the bar")
    helper, datadir = start_helper(helper_path)
    try:
        s = Study(binary, datadir, cols=120, rows=40)
        check(s.wait_for("Audit log"), "the program is up")
        # The caller's name in the header is the answer to the program's first
        # call: with it drawn, no start-up call is still on its way.
        check(s.wait_for("local operator"), "the caller is known")
        before = helper_stats(helper)
        s.press("/")
        s.press("t000 sto")
        check(s.wait_for("Storages of t000"), "the bar offers the storages of t000 for \"t000 sto\"")
        check(s.wait_for("add storage to t000"), "the bar offers the action that adds a storage")
        # Typing matches names already known; it asks the server nothing. The
        # home screen's own summary (GetStatus) is read again every few
        # seconds whatever is typed, so it is left out of the count: every
        # other call is one the typing could have caused.
        after = helper_stats(helper)
        asked = {k: v - before.get(k, 0) for k, v in after.items() if v != before.get(k, 0) and k != "GetStatus"}
        check(not asked, "typing in the bar asked nothing new: %r" % asked)
        s.press("\r")
        check(s.wait_for("Storages of t000"), "enter goes to the storages")
        # The bar's own list already shows these words: the path on the first
        # line is what proves the jump happened.
        s.wait_until(lambda: "Tenants › t000 › storages" in s.screen.text().splitlines()[0].replace("Storages", "storages"))
        first = s.screen.text().splitlines()[0]
        check("Tenants › t000 › storages" in first.replace("Storages", "storages"), "the path goes through the tenant: %r" % first)
        s.press("\x1b")
        check(s.wait_for("Tenant t000"), "esc goes back to the tenant, not to where the bar was opened")
        s.press("q")
        check(s.finish() == 0, "q ends the program")
    finally:
        stop_helper(helper)


def scenario_first_run(binary):
    print("-- first run: no server is known, the program opens on the connect screen")
    with tempfile.TemporaryDirectory() as home:
        # No data directory, no server, no key and a file of contexts that is
        # not there: nothing names a server.
        s = Study(binary, "", env_extra={"NOPACS_CONFIG": os.path.join(home, "contexts.json"), "HOME": home},
                  env_drop=("NOPACS_SERVER", "NOPACS_KEY", "NOPACS_CONTEXT"), rows=40)
        check(s.wait_for("Connect to a server"), "the connect screen is drawn instead of a usage error")
        check(s.wait_for("No server is known yet"), "it says that no server is known")
        check(s.wait_for("Key file"), "it asks for the key as a file")
        s.press("\x1b")
        code = s.finish()
        check(code == 0, "esc quits from the first screen with status 0 (got %r)" % code)
        check(s.restored(), "the alternate screen was left and the cursor shown")
        check(not os.path.exists(os.path.join(home, "contexts.json")), "nothing was saved")


def scenario_not_a_terminal(binary, helper_path):
    print("-- no terminal, or an argument: it does not open")
    helper, datadir = start_helper(helper_path)
    try:
        env = dict(os.environ, NOPACS_DATA_DIR=datadir)
        want = b'nopacs: no command (usage: nopacs <noun> <verb> [flags], for example nopacs tenant list); try "nopacs --help"\n'
        # After the usage line, the commands by task, so a first run from a
        # script or a pipe still shows where to start.
        def usage(err):
            return err.startswith(want) and b"The commands, by task:" in err
        # Standard output is a pipe; standard input is the null device, which
        # is a character device and must not be taken for a terminal.
        with open(os.devnull) as null:
            r = subprocess.run([binary], stdin=null, stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=env, timeout=10)
        check(r.returncode == 2 and usage(r.stderr) and r.stdout == b"", "output a pipe: usage line and the commands, exit 2")
        # Standard input a terminal, standard output a pipe.
        master, slave = pty.openpty()
        r = subprocess.run([binary], stdin=slave, stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=env, timeout=10)
        os.close(master)
        os.close(slave)
        check(r.returncode == 2 and usage(r.stderr), "input a terminal, output a pipe: usage line and the commands, exit 2")
        # Standard output a terminal, standard input a pipe.
        master, slave = pty.openpty()
        r = subprocess.run([binary], stdin=subprocess.DEVNULL, stdout=slave, stderr=subprocess.PIPE, env=env, timeout=10)
        os.close(master)
        os.close(slave)
        check(r.returncode == 2 and usage(r.stderr), "output a terminal, input not: usage line and the commands, exit 2")
        # An argument, on a terminal.
        master, slave = pty.openpty()
        r = subprocess.run([binary, "tenant", "list"], stdin=slave, stdout=slave, stderr=subprocess.PIPE, env=env, timeout=10)
        out = os.read(master, 65536)
        os.close(master)
        os.close(slave)
        check(r.returncode == 0 and ENTER_ALT not in out and b"t000" in out, "an argument on a terminal runs the command, not the program")
    finally:
        stop_helper(helper)


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--binary", required=True, help="the built nopacs binary")
    ap.add_argument("--helper", required=True, help="the built ptyserve helper")
    args = ap.parse_args(argv)

    scenario_quit(args.binary, args.helper)
    scenario_signal(args.binary, args.helper, signal.SIGTERM, 0, "SIGTERM")
    scenario_signal(args.binary, args.helper, signal.SIGINT, 130, "SIGINT")
    scenario_paging(args.binary, args.helper)
    scenario_small_and_resize(args.binary, args.helper)
    scenario_batch_delete_preview(args.binary, args.helper)
    scenario_walk_by_arrows(args.binary, args.helper)
    scenario_jump_with_bar(args.binary, args.helper)
    scenario_first_run(args.binary)
    scenario_not_a_terminal(args.binary, args.helper)

    if failures:
        print("\n%d check(s) failed" % len(failures))
        return 1
    print("\nall checks passed")

