# SPDX-License-Identifier: Apache-2.0
"""What the check of the runbooks uses that is not a check: the marked blocks
of a page, a host to run them on, and the comparison of what a command
printed with what the page shows. Nothing here imports nopacs' code.

A shell block of a runbook says in its fence what the check does with it:

  ```sh run             runs it; it must exit 0
  ```sh run spare       the same, on the second host
  ```sh run user        the same, as a person with a key on another computer: a
                        shell of its own, which knows no data directory
  ```sh check           runs it, and what it prints must be the ```text block
                        that follows; "check spare", "check user" as above
  ```sh undo            runs it after the last page, the last page's first
  ```sh by-hand         does not run it, and lists it in the report

A sh block with no such word is an error, so no command of a page is left out
unseen. In the text of a check, "…" stands for anything on the line and a line
of its own with "…" for any lines; runs of spaces count as one.

A host is a directory under /tmp that stands for the root of its disk. The
commands run as the page writes them, but for the names a test cannot have:
Host.words lists each one with what takes its place. Five programs are stand-ins
(Host.SHIMS): sudo runs the command as the same user; systemctl starts and
stops the server by the ExecStart and EnvironmentFile of the page's own unit
files; psql is the one in the Postgres container; install leaves out the owner.
"""

import os
import re
import select
import signal
import subprocess
import time

from nopacs_scripts.net import free_ports
from nopacs_scripts.paths import ROOT
from nopacs_scripts.report import Failure

PAGES = os.path.join(ROOT, "docs", "operate", "runbooks")
HEADINGS = ["Goal", "Before you start", "Steps", "Check it worked", "If it fails", "Undo"]
KINDS = ("run", "check", "undo", "by-hand")
_FENCE = re.compile(r"^```(\S*) ?(.*)$")


class Block:
    """One marked block: what to do with it, where, its text and, for a
    check, the text its output must be."""

    def __init__(self, page, line, kind, where, text):
        self.page, self.line, self.kind, self.where, self.text, self.want = page, line, kind, where, text, None

    def __str__(self):
        return "%s:%d" % (self.page, self.line)


def blocks(name, text):
    """The marked blocks of a page, in order. Raises Failure for a block that
    says nothing, or a check with no text to compare with."""
    out, fence, body, start = [], None, [], 0
    for n, line in enumerate(text.splitlines(), 1):
        m = _FENCE.match(line.strip()) if fence is None else None
        if m:
            fence, body, start = m.groups(), [], n
        elif fence is not None and line.strip() == "```":
            _close(name, start, fence, "\n".join(body) + "\n", out)
            fence = None
        elif fence is not None:
            body.append(line)
    if fence is not None:
        raise Failure("%s:%d: a block is never closed" % (name, start))
    for b in out:
        if b.kind == "check" and b.want is None:
            raise Failure("%s: a check with no text block after it" % b)
    if not any(b.kind == "check" for b in out):
        raise Failure("%s: no block is marked as the check" % name)
    return out


def _close(name, line, fence, text, out):
    language, words = fence[0], fence[1].split()
    if language == "text" and out and out[-1].kind == "check" and out[-1].want is None:
        out[-1].want = text
    elif language in ("sh", "bash"):
        if not words or words[0] not in KINDS or words[1:] not in ([], ["spare"], ["user"]):
            raise Failure("%s:%d: a shell block must be marked %s, then spare, user or nothing; it says %r" % (name, line, ", ".join(KINDS), " ".join(words)))
        out.append(Block(name, line, words[0], "".join(words[1:]), text))


def headings(name, text):
    """Raises Failure unless the page has the runbooks' headings, in order."""
    plain = re.sub(r"^```.*?^```$", "", text, flags=re.M | re.S)
    got = re.findall(r"^## (.+)$", plain, re.M)
    if got != HEADINGS:
        raise Failure("%s: its headings are %s, not %s" % (name, got, HEADINGS))


def pages():
    """{file name: text} of the numbered runbooks, in order."""
    out = {}
    for name in sorted(os.listdir(PAGES)):
        if re.match(r"\d\d-.*\.md$", name):
            with open(os.path.join(PAGES, name), encoding="utf-8") as f:
                out[name] = f.read()
            headings(name, out[name])
    return out


def _squeeze(line):
    return re.sub(r"\s+", " ", line).strip()


def differs(want, got):
    """Where what was printed is not the page's text: the first line of the
    page that is not met, or "" when all is as the page says."""
    want = [_squeeze(x) for x in want.splitlines() if x.strip()]
    got = [_squeeze(x) for x in got.splitlines() if x.strip()]
    at, skip = 0, False
    for line in want:
        if line == "…":
            skip = True
            continue
        pattern = re.compile(".*".join(re.escape(part) for part in line.split("…")) + r"\Z")
        while skip and at < len(got) and not pattern.match(got[at]):
            at += 1
        if at >= len(got):
            return "the page shows %r, and nothing more was printed" % line
        if not pattern.match(got[at]):
            return "the page shows %r, the command printed %r" % (line, got[at])
        at, skip = at + 1, False
    if at < len(got) and not skip:
        return "the command printed more than the page shows: %r" % got[at]
    return ""


class Host:
    """One machine of the runbooks: its disk, its ports, its Postgres and a
    shell that keeps its variables from one block to the next."""

    SHIMS = {
        # Options before the command name a user; there is one user here.
        "sudo": """while [ $# -gt 0 ]; do case "$1" in -u) shift 2 ;; -H) shift ;; *) break ;; esac; done
exec "$@"
""",
        "install": """args=()
while [ $# -gt 0 ]; do case "$1" in -o|-g) shift 2 ;; *) args+=("$1"); shift ;; esac; done
exec /usr/bin/install "${args[@]}"
""",
        "psql": """exec "$RUNBOOK_DOCKER" exec -i "$RUNBOOK_POSTGRES" psql -U postgres "$@"
""",
        "rsync": """exec /usr/bin/rsync "${@/#spare.example.org:/$(dirname "$RUNBOOK_ROOT")/spare}"
""",
        # The server by the page's own files: the environment file, then the
        # last ExecStart. A stop waits for the process to end, as systemd does.
        "systemctl": r"""units="$RUNBOOK_ROOT/etc/systemd/system"; pidfile="$RUNBOOK_ROOT/server.pid"
alive() { [ -f "$pidfile" ] && kill -0 "$(cat "$pidfile")" 2> /dev/null; }
stop() {
  alive || return 0
  kill -TERM "$(cat "$pidfile")"
  for _ in $(seq 600); do if ! alive; then rm -f "$pidfile"; return 0; fi; sleep 0.1; done
  echo "systemctl: the server did not stop in 60 seconds" >&2; exit 1
}
start() {
  if alive; then return 0; fi
  set -a; . "$RUNBOOK_ROOT/etc/nopacs/environment"; set +a
  line="$(cat "$units"/nopacs.service.d/*.conf | sed -e ':a' -e '/\\$/N; s/\\\n//; ta' | sed -n 's/^ExecStart=//p' | tail -1)"
  nohup $line >> "$RUNBOOK_ROOT/server.log" 2>&1 < /dev/null &
  echo $! > "$pidfile"
}
case "$1" in
  daemon-reload) ;;
  start) start ;;
  enable) [ "$2" = --now ] && start ;;
  stop) stop ;;
  restart) stop; start ;;
  is-active) if alive; then echo active; else echo inactive; exit 3; fi ;;
  *) echo "systemctl: the stand-in does not know $*" >&2; exit 1 ;;
esac
""",
    }

    def __init__(self, root, docker, postgres, postgres_port, s3_port, dcmtk):
        self.root, self.postgres, self.shell = root, postgres, None
        self.api, self.dicom = free_ports(2)
        bin_dir, shims = root + "/usr/local/bin", root + "/shims"
        for d in (bin_dir, shims, root + "/etc/nopacs", root + "/etc/systemd/system", root + "/var/lib", root + "/var/backups", root + "/srv", root + "/safe", root + "/tmp"):
            os.makedirs(d)
        for name, body in self.SHIMS.items():
            path = os.path.join(shims, name)
            with open(path, "w") as f:
                f.write("#!/bin/bash\nset -e\n" + body)
            os.chmod(path, 0o755)
        self.env = {k: v for k, v in os.environ.items() if not k.startswith(("NOPACS_", "PG"))}
        self.env.update(PATH=":".join([shims, bin_dir, dcmtk, os.environ["PATH"]]), RUNBOOK_ROOT=root, RUNBOOK_DOCKER=docker, RUNBOOK_POSTGRES=postgres,
                        HOME=root + "/tmp", LC_ALL="en_US.UTF-8", TZ="UTC")
        self.words = [
            (r"https://archive\.example\.org:8443", "https://127.0.0.1:%d" % self.api),
            (r"0\.0\.0\.0:8443", "127.0.0.1:%d" % self.api),
            (r"archive\.example\.org", "127.0.0.1"),
            (r"192\.0\.2\.10", "127.0.0.1"),
            (r"10\.20\.0\.0/24", "127.0.0.0/8"),
            (r"\b11112\b", str(self.dicom)),
            (r"https://s3\.example\.org private-address", "http://127.0.0.1:%d plain-http private-address" % s3_port),
            (r"https://s3\.example\.org", "http://127.0.0.1:%d" % s3_port),
            (r"db[12]\.example\.org", "127.0.0.1"),
            (r"PGPORT=5432", "PGPORT=%d" % postgres_port),
            (r"sslmode=verify-full", "sslmode=disable"),
            (r"(?<![\w./:-])/(?=(?:var/lib|var/backups|etc/nopacs|etc/systemd|srv|safe|usr/local/bin)\b)", root + "/"),
        ]

    def here(self, text):
        """A page's text with this host's names in place of the page's."""
        for pattern, word in self.words:
            text = re.sub(pattern, lambda _, word=word: word, text)
        return text

    def run(self, text, timeout=90):
        """Runs a block in the host's shell; returns (exit status, output)."""
        if self.shell is None:
            self.shell = subprocess.Popen(["/bin/bash", "--noprofile", "--norc"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                          env=self.env, cwd=self.root + "/tmp", start_new_session=True)
        path = os.path.join(self.root, "block.sh")
        with open(path, "w") as f:
            f.write("set -euo pipefail\n" + self.here(text))
        mark = "block-ended-%d" % time.time_ns()
        # The block runs in this shell so that its variables stay; a failed
        # command ends the shell, which is how the block is seen to fail.
        self.shell.stdin.write(("trap 'echo %s $?' EXIT\n. '%s' < /dev/null\necho %s 0\n" % (mark, path, mark)).encode())
        self.shell.stdin.flush()
        return self._until(mark, time.time() + timeout)

    def _until(self, mark, deadline):
        out, fd = b"", self.shell.stdout.fileno()
        while True:
            m = re.search(rb"(?:^|\n)?" + mark.encode() + rb" (\d+)\n", out)
            if m:
                if m.group(1) != b"0":
                    self.shell.wait(10)
                    self.shell = None
                return int(m.group(1)), out[:m.start()].decode("utf-8", "replace")
            if not select.select([fd], [], [], max(0, deadline - time.time()))[0]:
                self.end_shell()
                return -1, out.decode("utf-8", "replace") + "\n(the block did not end in time)"
            more = os.read(fd, 65536)
            if not more:
                return -1, out.decode("utf-8", "replace") + "\n(the shell ended)"
            out += more

    def end_shell(self):
        if self.shell is not None:
            try:
                os.killpg(self.shell.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            self.shell.wait(10)
            self.shell = None

    def server_log(self):
        """The last lines of the server's logs, for a failure's message.

        A server the systemctl stand-in starts writes to the host's root; one
        a page starts by hand (nohup ... > server.log) writes to the shell's
        own folder, tmp. Both are read, each line named by its file, so a
        block that waits for a server that never came up shows why."""
        out = []
        for name in ("server.log", os.path.join("tmp", "server.log")):
            path = os.path.join(self.root, name)
            if os.path.exists(path):
                with open(path, errors="replace") as f:
                    out += ["%s: %s" % (name, line) for line in f.read().splitlines()[-20:]]
        return out

    def close(self):
        """Ends the shell and the server."""
        self.end_shell()
        path = os.path.join(self.root, "server.pid")
        if os.path.exists(path):
            with open(path) as f:
                pid = int(f.read())
            for sig, wait in ((signal.SIGTERM, 20), (signal.SIGKILL, 5)):
                for _ in range(wait * 10):
                    try:
                        os.kill(pid, sig if _ == 0 else 0)
                    except ProcessLookupError:
                        return
                    time.sleep(0.1)
