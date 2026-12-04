# SPDX-License-Identifier: Apache-2.0
"""A pseudo-terminal and a small terminal emulator, to drive the interactive
program the way a person does.

Python's pty module (not NoPACs' code) gives the program a real terminal;
Screen applies what the program draws to a grid of cells so a check can read
the screen; Study runs a binary on that terminal, presses keys, waits for text
on the screen and reports what the terminal was left in. Linux and macOS only:
Windows has no pty module. Standard library only.
"""

import fcntl
import os
import pty
import re
import select
import signal
import struct
import subprocess
import termios
import time

ENTER_ALT = b"\x1b[?1049h"
LEAVE_ALT = b"\x1b[?1049l"
SHOW_CURSOR = b"\x1b[?25h"

# The escape sequences of a terminal's output, removed so text can be looked
# for in what the program drew. Cursor movement is dropped, so words on
# different lines are not told apart by position; the checks look for words.
ANSI = re.compile(rb"\x1b\[[0-9;?<>=]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()][A-Za-z0-9]|\x1b[=>]")


class Screen:
    """A small terminal emulator: what the program drew, as a person sees it.

    Bubble Tea redraws by differences (it moves the cursor, writes only the
    cells that changed, and may use insert mode), so the stream of bytes does
    not hold a frame's text in one piece. This applies the sequences the
    renderer uses to a grid of cells, so a check can read the screen. It
    handles what the program emits (cursor movement, erase, insert and delete,
    repeat, insert mode, carriage return and line feed) and ignores colors,
    modes and anything else.
    """

    def __init__(self, cols, rows):
        self.resize(cols, rows)
        self.pending = b""

    def resize(self, cols, rows):
        """Clear the screen for a new size; the program redraws on a resize."""
        self.cols, self.rows = cols, rows
        self.grid = [[" "] * cols for _ in range(rows)]
        self.r = self.c = 0
        self.insert = False
        self.last = " "

    def text(self):
        """The screen's rows, without trailing spaces, one per line."""
        return "\n".join("".join(row).rstrip() for row in self.grid)

    def put(self, ch):
        row = self.grid[self.r]
        if self.insert:
            row.insert(self.c, ch)
            del row[self.cols:]
        else:
            row[self.c] = ch
        self.last = ch
        self.c = min(self.c + 1, self.cols - 1)

    def feed(self, data):
        """Apply bytes the program wrote."""
        data = self.pending + data
        self.pending = b""
        text = data.decode("utf-8", "ignore")
        # An escape sequence or a character cut at the end waits for more.
        cut = text.rfind("\x1b")
        if cut >= 0 and not re.match(r"\x1b(\[[0-9;?<>=]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|[^\[\]])", text[cut:]):
            self.pending = text[cut:].encode()
            text = text[:cut]
        i = 0
        while i < len(text):
            ch = text[i]
            if ch == "\x1b":
                m = re.match(r"\x1b\[([0-9;?<>=]*)([ -/]*)([@-~])", text[i:])
                if m:
                    self.csi(m.group(1), m.group(2), m.group(3))
                    i += m.end()
                    continue
                m = re.match(r"\x1b\][^\x07\x1b]*(\x07|\x1b\\)", text[i:])
                if m:
                    i += m.end()
                    continue
                i += 2  # ESC and one more character: a charset or a keypad mode
                continue
            i += 1
            if ch == "\r":
                self.c = 0
            elif ch == "\n":
                self.r = min(self.r + 1, self.rows - 1)
            elif ch == "\b":
                self.c = max(self.c - 1, 0)
            elif ch == "\t":
                self.c = min((self.c // 8 + 1) * 8, self.cols - 1)
            elif ch >= " ":
                self.put(ch)

    def csi(self, params, _inter, final):
        """Apply one control sequence."""
        if params and params[0] in "?<>=":
            return
        nums = [int(x) if x else 0 for x in params.split(";")] if params else []
        n = nums[0] if nums and nums[0] else 1
        row = self.grid[self.r]
        if final in "Hf":
            r = (nums[0] if nums and nums[0] else 1) - 1
            c = (nums[1] if len(nums) > 1 and nums[1] else 1) - 1
            self.r, self.c = min(r, self.rows - 1), min(c, self.cols - 1)
        elif final == "A":
            self.r = max(self.r - n, 0)
        elif final in "Be":
            self.r = min(self.r + n, self.rows - 1)
        elif final in "Ca":
            self.c = min(self.c + n, self.cols - 1)
        elif final == "D":
            self.c = max(self.c - n, 0)
        elif final == "E":
            self.r, self.c = min(self.r + n, self.rows - 1), 0
        elif final == "F":
            self.r, self.c = max(self.r - n, 0), 0
        elif final in "G`":
            self.c = min(n - 1, self.cols - 1)
        elif final == "d":
            self.r = min(n - 1, self.rows - 1)
        elif final == "J":
            mode = nums[0] if nums else 0
            if mode == 0:
                row[self.c:] = [" "] * (self.cols - self.c)
                for k in range(self.r + 1, self.rows):
                    self.grid[k] = [" "] * self.cols
            elif mode == 1:
                row[: self.c + 1] = [" "] * (self.c + 1)
                for k in range(self.r):
                    self.grid[k] = [" "] * self.cols
            else:
                self.grid = [[" "] * self.cols for _ in range(self.rows)]
        elif final == "K":
            mode = nums[0] if nums else 0
            if mode == 0:
                row[self.c:] = [" "] * (self.cols - self.c)
            elif mode == 1:
                row[: self.c + 1] = [" "] * (self.c + 1)
            else:
                self.grid[self.r] = [" "] * self.cols
        elif final == "@":
            row[self.c:self.c] = [" "] * n
            del row[self.cols:]
        elif final == "P":
            del row[self.c:self.c + n]
            row.extend([" "] * (self.cols - len(row)))
        elif final == "X":
            for k in range(self.c, min(self.c + n, self.cols)):
                row[k] = " "
        elif final == "L":
            for _ in range(n):
                self.grid.insert(self.r, [" "] * self.cols)
                del self.grid[self.rows:]
        elif final == "M":
            for _ in range(n):
                del self.grid[self.r]
                self.grid.append([" "] * self.cols)
        elif final == "b":
            for _ in range(n):
                self.put(self.last)
        elif final in "hl" and params == "4":
            self.insert = final == "h"


def text_of(raw):
    """What a person would read in raw terminal output."""
    return ANSI.sub(b"", raw).decode("utf-8", "replace")


class Study:
    """The binary running on a pseudo-terminal of a given size."""

    def __init__(self, binary, datadir, cols=80, rows=24, env_extra=None, env_drop=(), cwd=None):
        master, slave = pty.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))
        env = dict(os.environ)
        env.pop("NO_COLOR", None)
        for name in env_drop:
            env.pop(name, None)
        env.update({"TERM": "xterm-256color", "NOPACS_DATA_DIR": datadir})
        env.update(env_extra or {})
        self.proc = subprocess.Popen(
            [binary], stdin=slave, stdout=slave, stderr=slave, env=env,
            start_new_session=True, close_fds=True, cwd=cwd,
            preexec_fn=lambda: fcntl.ioctl(0, termios.TIOCSCTTY, 0),
        )
        os.close(slave)
        self.master = master
        self.raw = b""
        self.screen = Screen(cols, rows)

    def read(self, timeout=0.2):
        """Read what is available for up to timeout seconds."""
        end = time.time() + timeout
        while time.time() < end:
            ready, _, _ = select.select([self.master], [], [], max(end - time.time(), 0))
            if not ready:
                break
            try:
                chunk = os.read(self.master, 65536)
            except OSError:
                break
            if not chunk:
                break
            self.raw += chunk
            self.screen.feed(chunk)

    def wait_for(self, text, timeout=20.0):
        """Read until the screen shows text; False when it never does."""
        end = time.time() + timeout
        while time.time() < end:
            self.read(0.1)
            if text in self.screen.text():
                return True
            if self.proc.poll() is not None:
                self.read(0.2)
                return text in self.screen.text()
        return False

    def resize(self, cols, rows):
        """Resize the terminal and tell the program."""
        fcntl.ioctl(self.master, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))
        self.screen.resize(cols, rows)
        os.kill(self.proc.pid, signal.SIGWINCH)

    def press(self, keys):
        """Type keys, as bytes, into the terminal."""
        os.write(self.master, keys if isinstance(keys, bytes) else keys.encode())

    def finish(self, timeout=20.0):
        """Wait for the program to end; returns its status, or None on a hang."""
        end = time.time() + timeout
        while time.time() < end:
            self.read(0.1)
            code = self.proc.poll()
            if code is not None:
                self.read(0.3)
                os.close(self.master)
                return code
        self.proc.kill()
        self.proc.wait()
        os.close(self.master)
        return None

    def restored(self):
        """True when the terminal was left as found: the alternate screen
        entered and then left last, and the cursor shown after the last enter."""
        i, j = self.raw.rfind(ENTER_ALT), self.raw.rfind(LEAVE_ALT)
        return i >= 0 and j > i and SHOW_CURSOR in self.raw[i:]
