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
import time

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
        check("connection refused" in s.screen.text(), "a tenant that is not ready shows its reason")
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
        check(helper_stats(helper).get("ListTenants") == 1, "one page was fetched when the list opened")
        for _ in range(60):
            s.press("j")
        s.read(0.5)
        check(helper_stats(helper).get("ListTenants") == 1, "60 rows down, still one page")
        for _ in range(40):
            s.press("j")
        # The screen is drawn as differences, so one changed digit is not a
        # word to look for; the server's own count of the calls it answered is
        # the proof, read soon, before the list's five-second refresh adds one.
        calls = 1
        end = time.time() + 3
        while calls < 2 and time.time() < end:
            time.sleep(0.05)
            calls = helper_stats(helper).get("ListTenants", 0)
        check(calls == 2, "near the end of the first page the second is fetched (%d calls)" % calls)
        check(s.wait_for("[200+ rows]"), "the screen then says 200+ rows")
        s.read(0.3)
        check(helper_stats(helper).get("ListTenants") == 2, "exactly two pages fetched, not the third")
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


def choose(s, words, tab=False, timeout=0.3):
    """Does the action named by its words, by the arrows and enter, as a person does.

    With tab, the menu tab opens over a list's row is opened first. The
    selection moves down and then up until the screen marks the action, then
    enter does it. False when the screen never marks it.
    """
    if tab:
        s.press("\t")
    marker = "\u203a " + words
    for key in ["\x1b[B"] * 30 + ["\x1b[A"] * 30:
        if s.wait_for(marker, timeout):
            s.press("\r")
            return True
        s.press(key)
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
        text = s.screen.text()
        check("pat-a" in text and any(line_reads(l, "│ Targets", "1") for l in text.splitlines())
              and "fake-batch." in text, "the preview names the target and its totals")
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
        s.read(0.3)
        before = helper_stats(helper)
        s.press("/")
        s.press("t000 sto")
        check(s.wait_for("Storages of t000"), "the bar offers the storages of t000 for \"t000 sto\"")
        check(s.wait_for("add storage to t000"), "the bar offers the action that adds a storage")
        # Typing matches names already known; it asks the server nothing.
        after = helper_stats(helper)
        asked = {k: v - before.get(k, 0) for k, v in after.items() if v != before.get(k, 0)}
        check(not asked, "typing in the bar asked nothing new: %r" % asked)
        s.press("\r")
        check(s.wait_for("Storages of t000"), "enter goes to the storages")
        s.read(0.3)
        first = s.screen.text().splitlines()[0]
        check("Tenants › t000 › storages" in first.replace("Storages", "storages"), "the path goes through the tenant: %r" % first)
        s.press("\x1b")
        check(s.wait_for("Tenant t000"), "esc goes back to the tenant, not to where the bar was opened")
        s.press("q")
        check(s.finish() == 0, "q ends the program")
    finally:
        stop_helper(helper)


def scenario_not_a_terminal(binary, helper_path):
    print("-- no terminal, or an argument: it does not open")
    helper, datadir = start_helper(helper_path)
    try:
        env = dict(os.environ, NOPACS_DATA_DIR=datadir)
        want = b'nopacs: no command (usage: nopacs <noun> <verb> [flags], for example nopacs tenant list); try "nopacs --help"\n'
        # Standard output is a pipe; standard input is the null device, which
        # is a character device and must not be taken for a terminal.
        with open(os.devnull) as null:
            r = subprocess.run([binary], stdin=null, stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=env, timeout=10)
        check(r.returncode == 2 and r.stderr == want and r.stdout == b"", "output a pipe: usage line, exit 2")
        # Standard input a terminal, standard output a pipe.
        master, slave = pty.openpty()
        r = subprocess.run([binary], stdin=slave, stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=env, timeout=10)
        os.close(master)
        os.close(slave)
        check(r.returncode == 2 and r.stderr == want, "input a terminal, output a pipe: usage line, exit 2")
        # Standard output a terminal, standard input a pipe.
        master, slave = pty.openpty()
        r = subprocess.run([binary], stdin=subprocess.DEVNULL, stdout=slave, stderr=subprocess.PIPE, env=env, timeout=10)
        os.close(master)
        os.close(slave)
        check(r.returncode == 2 and r.stderr == want, "output a terminal, input not: usage line, exit 2")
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
    scenario_not_a_terminal(args.binary, args.helper)

    if failures:
        print("\n%d check(s) failed" % len(failures))
        return 1
    print("\nall checks passed")

