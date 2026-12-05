# SPDX-License-Identifier: Apache-2.0
"""A pseudo-terminal and a small terminal emulator, to drive the interactive
program the way a person does.

Python's pty module (not NoPACs' code) gives the program a real terminal;
Screen applies what the program draws to a grid of cells so a check can read
the screen; Study runs a binary on that terminal, presses keys, waits for text
on the screen and reports what the terminal was left in. Linux and macOS only:
Windows has no pty module. Standard library only.
"""

import codecs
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
from collections import namedtuple

ENTER_ALT = b"\x1b[?1049h"
LEAVE_ALT = b"\x1b[?1049l"
SHOW_CURSOR = b"\x1b[?25h"

# The escape sequences of a terminal's output, removed so text can be looked
# for in what the program drew. Cursor movement is dropped, so words on
# different lines are not told apart by position; the checks look for words.
ANSI = re.compile(rb"\x1b\[[0-9;?<>=]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()][A-Za-z0-9]|\x1b[=>]")


class Style(namedtuple("Style", "fg bg bold reverse faint", defaults=(False,))):
    """The look of one cell: foreground and background (None for the terminal's own, an index 0-255, or an (r, g, b) tuple), bold, reverse and faint."""


PLAIN = Style(None, None, False, False, False)


class Screen:
    """A small terminal emulator: what the program drew, as a person sees it.

    Bubble Tea redraws by differences (it moves the cursor, writes only the
    cells that changed, and may use insert mode), so the stream of bytes does
    not hold a frame's text in one piece. This applies the sequences the
    renderer uses to a grid of cells, so a check can read the screen. It
    handles what the program emits (cursor movement, erase, insert and delete,
    repeat, insert mode, carriage return and line feed) and keeps the colors
    and the bold and reverse attributes of each cell (sty, parallel to grid:
    a Style per cell); other modes are ignored.
    """

    def __init__(self, cols, rows):
        self.resize(cols, rows)
        self.pending = ""
        self.decoder = codecs.getincrementaldecoder("utf-8")("replace")

    def resize(self, cols, rows):
        """Clear the screen for a new size; the program redraws on a resize."""
        self.cols, self.rows = cols, rows
        self.grid = [[" "] * cols for _ in range(rows)]
        self.sty = [[PLAIN] * cols for _ in range(rows)]
        self.cur = PLAIN
        self.saved = (0, 0)
        self.top, self.bot = 0, rows - 1  # the scroll region, first and last row
        self.r = self.c = 0
        self.insert = False
        self.last = " "

    def text(self):
        """The screen's rows, without trailing spaces, one per line."""
        return "\n".join("".join(row).rstrip() for row in self.grid)

    def put(self, ch):
        row, sty = self.grid[self.r], self.sty[self.r]
        if self.insert:
            row.insert(self.c, ch)
            del row[self.cols:]
            sty.insert(self.c, self.cur)
            del sty[self.cols:]
        else:
            row[self.c] = ch
            sty[self.c] = self.cur
        self.last = ch
        self.c = min(self.c + 1, self.cols - 1)

    def feed(self, data):
        """Apply bytes the program wrote."""
        text = self.pending + self.decoder.decode(data)
        self.pending = ""
        # An escape sequence or a character cut at the end waits for more.
        cut = text.rfind("\x1b")
        if cut >= 0 and not re.match(r"\x1b(\[[0-9;?<>=]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|[^\[\]])", text[cut:]):
            self.pending = text[cut:]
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
                self.esc(text[i + 1:i + 2])
                i += 2  # ESC and one more character: an index, a saved cursor, a charset or a keypad mode
                continue
            i += 1
            if ch == "\r":
                self.c = 0
            elif ch == "\n":
                if self.r == self.bot:
                    # A line feed on the last row of the scroll region scrolls it up, as a terminal does.
                    self.scroll(self.top, -1, PLAIN)
                else:
                    self.r = min(self.r + 1, self.rows - 1)
            elif ch == "\b":
                self.c = max(self.c - 1, 0)
            elif ch == "\t":
                self.c = min((self.c // 8 + 1) * 8, self.cols - 1)
            elif ch >= " ":
                self.put(ch)

    def esc(self, ch):
        """Apply a two-character escape: index, reverse index, next line, save and restore the cursor; others are ignored."""
        if ch == "M":
            if self.r == self.top:
                self.scroll(self.top, 1, PLAIN)
            else:
                self.r = max(self.r - 1, 0)
        elif ch in ("D", "E"):
            if ch == "E":
                self.c = 0
            if self.r == self.bot:
                self.scroll(self.top, -1, PLAIN)
            else:
                self.r = min(self.r + 1, self.rows - 1)
        elif ch == "7":
            self.saved = (self.r, self.c)
        elif ch == "8":
            self.r, self.c = self.saved

    def scroll(self, first, n, blank):
        """Move the rows from first to the region's last row down by n (up when n is negative), filling the gap with blank cells."""
        for _ in range(abs(n)):
            if n > 0:
                del self.grid[self.bot], self.sty[self.bot]
                self.grid.insert(first, [" "] * self.cols)
                self.sty.insert(first, [blank] * self.cols)
            else:
                del self.grid[first], self.sty[first]
                self.grid.insert(self.bot, [" "] * self.cols)
                self.sty.insert(self.bot, [blank] * self.cols)

    def wipe(self, r, start, end, blank):
        """Erase the cells of row r from start up to end."""
        for k in range(start, end):
            self.grid[r][k] = " "
            self.sty[r][k] = blank

    def sgr(self, nums):
        """Apply a select-graphic-rendition list: the 16, 256 and true colors, bold, reverse and their resets."""
        fg, bg, bold, rev, faint = self.cur
        i = 0
        while i < len(nums):
            v = nums[i]
            i += 1
            if v == 0:
                fg, bg, bold, rev, faint = None, None, False, False, False
            elif v == 1:
                bold = True
            elif v == 2:
                faint = True
            elif v == 22:
                bold = faint = False
            elif v == 7:
                rev = True
            elif v == 27:
                rev = False
            elif 30 <= v <= 37:
                fg = v - 30
            elif 90 <= v <= 97:
                fg = v - 90 + 8
            elif v == 39:
                fg = None
            elif 40 <= v <= 47:
                bg = v - 40
            elif 100 <= v <= 107:
                bg = v - 100 + 8
            elif v == 49:
                bg = None
            elif v in (38, 48) and i < len(nums):
                kind = nums[i]
                if kind == 5 and i + 1 < len(nums):
                    color, i = nums[i + 1], i + 2
                elif kind == 2 and i + 3 < len(nums):
                    color, i = (nums[i + 1], nums[i + 2], nums[i + 3]), i + 4
                else:
                    break
                if v == 38:
                    fg = color
                else:
                    bg = color
        self.cur = Style(fg, bg, bold, rev, faint)

    def csi(self, params, _inter, final):
        """Apply one control sequence."""
        if params and params[0] in "?<>=":
            return
        nums = [int(x) if x else 0 for x in params.split(";")] if params else []
        n = nums[0] if nums and nums[0] else 1
        row, sty = self.grid[self.r], self.sty[self.r]
        blank = Style(None, self.cur.bg, False, False, False)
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
                self.wipe(self.r, self.c, self.cols, blank)
                for k in range(self.r + 1, self.rows):
                    self.wipe(k, 0, self.cols, blank)
            elif mode == 1:
                self.wipe(self.r, 0, self.c + 1, blank)
                for k in range(self.r):
                    self.wipe(k, 0, self.cols, blank)
            else:
                for k in range(self.rows):
                    self.wipe(k, 0, self.cols, blank)
        elif final == "K":
            mode = nums[0] if nums else 0
            if mode == 0:
                self.wipe(self.r, self.c, self.cols, blank)
            elif mode == 1:
                self.wipe(self.r, 0, self.c + 1, blank)
            else:
                self.wipe(self.r, 0, self.cols, blank)
        elif final == "@":
            row[self.c:self.c] = [" "] * n
            del row[self.cols:]
            sty[self.c:self.c] = [blank] * n
            del sty[self.cols:]
        elif final == "P":
            del row[self.c:self.c + n]
            row.extend([" "] * (self.cols - len(row)))
            del sty[self.c:self.c + n]
            sty.extend([blank] * (self.cols - len(sty)))
        elif final == "X":
            self.wipe(self.r, self.c, min(self.c + n, self.cols), blank)
        elif final == "L":
            if self.top <= self.r <= self.bot:
                self.scroll(self.r, n, blank)
        elif final == "M":
            if self.top <= self.r <= self.bot:
                self.scroll(self.r, -n, blank)
        elif final == "S":
            self.scroll(self.top, -n, blank)
        elif final == "T":
            self.scroll(self.top, n, blank)
        elif final == "r":
            top = (nums[0] if nums and nums[0] else 1) - 1
            bot = (nums[1] if len(nums) > 1 and nums[1] else self.rows) - 1
            if 0 <= top < bot < self.rows:
                self.top, self.bot = top, bot
                self.r = self.c = 0
        elif final == "m":
            self.sgr(nums or [0])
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

    def wait_until(self, ready, timeout=20.0):
        """Read until ready() is true; False when it never is.

        ready is called with no arguments after each read, so it may look at
        the screen or ask something outside (the fake server's call count). The
        timeout is a guard against a hang, not an expected duration: a loaded
        machine only makes the wait longer.
        """
        end = time.time() + timeout
        while True:
            self.read(0.05)
            if ready():
                return True
            if time.time() >= end:
                return False
            if self.proc.poll() is not None:
                self.read(0.2)
                return bool(ready())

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
