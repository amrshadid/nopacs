# SPDX-License-Identifier: Apache-2.0
"""A terminal screen drawn as an SVG picture, for the documentation.

The picture holds the screen's text in a fixed grid, with the colors and the
bold, faint and reverse attributes the program drew, as a dark terminal shows
them: the default dark background and foreground of VS Code's integrated
terminal and the sixteen colors of its dark theme. The program decides every
color; nothing is remapped or deepened. Box-drawing lines and block characters
are drawn as shapes, not as glyphs, so a frame joins from row to row whatever
font the reader has, in the color of its own cell. The same screen always
gives the same bytes. Standard library only.
"""

import textwrap
from xml.sax.saxutils import escape

from nopacs_scripts.ptyterm import PLAIN, Style

# The terminal's own background and foreground: VS Code's dark theme
# (editor.background, editor.foreground).
BG = "#1e1e1e"
FG = "#d4d4d4"
# The window bar's text and its rule, and the dot in it.
BAR_RULE = "#3c3c3c"
# The site's red on a dark ground (website/app/global.css, --red in the dark
# theme): the window's mark is the site's accent, square like its frames.
BAR_MARK = "#8edd9b"
FONT = "Menlo, ui-monospace, SF Mono, Consolas, monospace"

# The sixteen terminal colors: the ANSI colors of VS Code's integrated terminal
# in its dark theme (terminal.ansiBlack ... terminal.ansiBrightWhite), which
# macOS Terminal's dark profiles and most other terminals closely follow.
# Like VS Code (terminal.integrated.drawBoldTextInBrightColors, on by default),
# bold text in colors 0-7 is drawn in the bright color 8-15.
PALETTE = [
    "#000000", "#cd3131", "#0dbc79", "#e5e510", "#2472c8", "#bc3fbc", "#11a8cd", "#e5e5e5",
    "#666666", "#f14c4c", "#23d18b", "#f5f543", "#3b8eea", "#d670d6", "#29b8db", "#e5e5e5",
]
CUBE = (0, 95, 135, 175, 215, 255)

CELL_W, CELL_H, FONT_SIZE = 8.4, 18.0, 14
PAD_X, PAD_Y, BAR_H = 18.0, 14.0, 34.0

# Box-drawing characters as (left, right, up, down) strokes: 0 none, 1 light, 2 double.
# Heavy lines are drawn light; rounded corners square.
BOX = {
    "─": (1, 1, 0, 0), "━": (1, 1, 0, 0), "│": (0, 0, 1, 1), "┃": (0, 0, 1, 1),
    "┌": (0, 1, 0, 1), "┐": (1, 0, 0, 1), "└": (0, 1, 1, 0), "┘": (1, 0, 1, 0),
    "╭": (0, 1, 0, 1), "╮": (1, 0, 0, 1), "╰": (0, 1, 1, 0), "╯": (1, 0, 1, 0),
    "├": (0, 1, 1, 1), "┤": (1, 0, 1, 1), "┬": (1, 1, 0, 1), "┴": (1, 1, 1, 0), "┼": (1, 1, 1, 1),
    "═": (2, 2, 0, 0), "║": (0, 0, 2, 2), "╔": (0, 2, 0, 2), "╗": (2, 0, 0, 2), "╚": (0, 2, 2, 0), "╝": (2, 0, 2, 0),
    "╠": (0, 2, 2, 2), "╣": (2, 0, 2, 2), "╦": (2, 2, 0, 2), "╩": (2, 2, 2, 0), "╬": (2, 2, 2, 2),
}
# Block characters as (x, y, width, height, opacity) fractions of the cell.
BLOCKS = {
    "█": (0, 0, 1, 1, 1), "▀": (0, 0, 1, .5, 1), "▄": (0, .5, 1, .5, 1), "▌": (0, 0, .5, 1, 1), "▐": (.5, 0, .5, 1, 1),
    "░": (0, 0, 1, 1, .25), "▒": (0, 0, 1, 1, .5), "▓": (0, 0, 1, 1, .75),
}


def _rgb(color):
    """A terminal color (an index 0-255 or an (r, g, b) tuple) as a '#rrggbb' string."""
    if isinstance(color, tuple):
        return "#%02x%02x%02x" % color
    if color < 16:
        return PALETTE[color]
    if color < 232:
        n = color - 16
        return "#%02x%02x%02x" % (CUBE[n // 36], CUBE[n // 6 % 6], CUBE[n % 6])
    g = 8 + 10 * (color - 232)
    return "#%02x%02x%02x" % (g, g, g)


def _mix(a, b, part):
    """The color part of the way from '#rrggbb' a to b."""
    return "#" + "".join("%02x" % round(int(a[i:i + 2], 16) * (1 - part) + int(b[i:i + 2], 16) * part) for i in (1, 3, 5))


def cell_colors(style):
    """(foreground, background) of a cell as '#rrggbb' strings; the background is None where it is the terminal's own.

    Bold brightens the colors 0-7 (see PALETTE); reverse swaps the two exactly,
    the default colors included; faint text is drawn halfway toward its
    background, as VS Code draws it.
    """
    fgc = style.fg
    if style.bold and isinstance(fgc, int) and fgc < 8:
        fgc += 8
    fg = _rgb(fgc) if fgc is not None else None
    bg = _rgb(style.bg) if style.bg is not None else None
    if style.reverse:
        fg, bg = bg or BG, fg or FG
    shown_bg = bg or BG
    fg = fg or FG
    if style.faint:
        fg = _mix(fg, shown_bg, 0.5)
    return fg, bg


def _runs(cells, keyfn):
    """Group a row's cells into (start, end, key) runs of equal key, skipping keys that are None."""
    out, start, cur = [], 0, None
    for i, cell in enumerate(cells + [None]):
        key = keyfn(cell) if cell is not None else None
        if key != cur:
            if cur is not None:
                out.append((start, i, cur))
            start, cur = i, key
    return out


def _n(v):
    """A coordinate with at most two decimals, so the same screen gives the same bytes."""
    return ("%.2f" % v).rstrip("0").rstrip(".")


def _strokes(ch, x, y):
    """The path commands that draw the box character ch in the cell at (x, y)."""
    left, right, up, down = BOX[ch]
    cx, cy = x + CELL_W / 2, y + CELL_H / 2
    gap = 1.6  # half the distance between the two lines of a double stroke
    d = []
    for kind, (x2, y2), horizontal in (
        (left, (x, cy), True), (right, (x + CELL_W, cy), True), (up, (cx, y), False), (down, (cx, y + CELL_H), False),
    ):
        offsets = {1: (0,), 2: (-gap, gap)}.get(kind, ())
        for off in offsets:
            if horizontal:
                d.append("M%s %sL%s %s" % (_n(cx), _n(cy + off), _n(x2), _n(cy + off)))
            else:
                d.append("M%s %sL%s %s" % (_n(cx + off), _n(cy), _n(cx + off), _n(y2)))
    return "".join(d)


def visible_rows(screen, rows=None):
    """The indexes of the screen's rows the picture shows: the first rows (default all), with each run of empty rows cut to one.

    A tall terminal leaves most of its height empty between a list and the key
    line at the bottom; the picture keeps the gap as one line so the reader
    sees the screen's shape without the blank page.
    """
    out, after_blank = [], False
    for r in range(min(rows or screen.rows, screen.rows)):
        blank = all(ch == " " and st.bg is None for ch, st in zip(screen.grid[r], screen.sty[r]))
        if not (blank and after_blank):
            out.append(r)
        after_blank = blank
    return out


def render(screen, title="", rows=None):
    """The SVG text of a screen (a ptyterm.Screen), titled in the window's bar.

    rows limits the picture to the first rows of the screen (default all);
    each run of empty rows is cut to one (see visible_rows).
    """
    shown = visible_rows(screen, rows)
    nrows = len(shown)
    width = screen.cols * CELL_W + 2 * PAD_X
    height = nrows * CELL_H + 2 * PAD_Y + BAR_H
    top = BAR_H + PAD_Y
    out = [
        '<svg xmlns="http://www.w3.org/2000/svg" width="%s" height="%s" viewBox="0 0 %s %s" role="img" aria-label="%s">'
        % (_n(width), _n(height), _n(width), _n(height), escape(title or "The program's screen", {'"': "&quot;"})),
        "<title>%s</title>" % escape(title or "The program's screen"),
        # Square corners: the documentation site draws every frame square,
        # images included, and a rounded frame inside its square border
        # leaves the page's background in the corners.
        '<rect x=".5" y=".5" width="%s" height="%s" fill="%s" stroke="%s"/>' % (_n(width - 1), _n(height - 1), BG, BAR_RULE),
        '<path d="M.5 %sH%s" stroke="%s"/>' % (_n(BAR_H), _n(width - .5), BAR_RULE),
        # The mark of the logo (docs/images/nopacs.svg), small.
        '<path transform="translate(%s %s) scale(.075)" fill="none" stroke="%s" stroke-width="18" stroke-linecap="round" '
        'stroke-linejoin="round" d="M128 36L212 89L128 141L44 89ZM45 130L128 181L211 130M45 169L128 220L211 169"/>' % (_n(9), _n(BAR_H / 2 - 9.6), BAR_MARK),
        '<text x="34" y="%s" fill="%s" font-family="%s" font-size="13" font-weight="700">%s</text>'
        % (_n(BAR_H / 2 + 4.5), FG, FONT, escape(title)),
    ]
    backs, lines, ink, texts = {}, {}, {}, []
    for slot, r in enumerate(shown):
        y = top + slot * CELL_H
        cells = list(zip(screen.grid[r], screen.sty[r]))
        for start, end, color in _runs(cells, lambda c: cell_colors(c[1])[1]):
            backs.setdefault(color, []).append("M%s %sh%sv%sh-%sz" % (_n(PAD_X + start * CELL_W), _n(y), _n((end - start) * CELL_W), _n(CELL_H), _n((end - start) * CELL_W)))
        for c, (ch, st) in enumerate(cells):
            x = PAD_X + c * CELL_W
            fg = cell_colors(st)[0]
            if ch in BOX:
                lines.setdefault(fg, []).append(_strokes(ch, x, y))
            elif ch in BLOCKS:
                bx, by, bw, bh, op = BLOCKS[ch]
                ink.setdefault((fg, op), []).append("M%s %sh%sv%sh-%sz" % (_n(x + bx * CELL_W), _n(y + by * CELL_H), _n(bw * CELL_W), _n(bh * CELL_H), _n(bw * CELL_W)))
        drawn = [(ch if ch not in BOX and ch not in BLOCKS else " ", st) for ch, st in cells]
        for start, end, (fg, bold) in _runs(drawn, lambda c: None if c[0] == " " else (cell_colors(c[1])[0], c[1].bold)):
            text = "".join(ch for ch, _ in drawn[start:end])
            texts.append('<text x="%s" y="%s" textLength="%s" lengthAdjust="spacing" fill="%s"%s>%s</text>' % (
                _n(PAD_X + start * CELL_W), _n(y + CELL_H - 5), _n((end - start) * CELL_W), fg,
                ' font-weight="700"' if bold else "", escape(text)))
    for color in sorted(backs):
        out.append('<path d="%s" fill="%s"/>' % ("".join(backs[color]), color))
    for (color, op), d in sorted(ink.items()):
        out.append('<path d="%s" fill="%s"%s/>' % ("".join(d), color, "" if op == 1 else ' fill-opacity="%s"' % op))
    for color in sorted(lines):
        out.append('<path d="%s" fill="none" stroke="%s" stroke-width="1"/>' % ("".join(lines[color]), color))
    out.append('<g font-family="%s" font-size="%d" xml:space="preserve">' % (FONT, FONT_SIZE))
    out.extend(texts)
    out.append("</g></svg>")
    return "\n".join(out) + "\n"


class Transcript:
    """A command transcript laid out as a screen of fixed width, so render() draws it in the same window as the program's screens.

    Each entry of lines is ("cmd", text), a line the person typed (drawn with
    a faint "$ " before it and the text in bold; a continuation line of the
    same command begins with two spaces), or ("out", text), a line the command
    printed. A line longer than cols is wrapped at a space.
    """

    def __init__(self, lines, cols=110):
        rows = []
        for kind, text in lines:
            prefix = "$ " if kind == "cmd" and not text.startswith("  ") else ""
            text = prefix + text
            chunks = textwrap.wrap(text, cols, replace_whitespace=False, drop_whitespace=False, break_long_words=True) or [""]
            rows.extend((kind, chunk, bool(prefix)) for chunk in chunks)
        self.cols, self.rows = cols, len(rows)
        self.grid = [list(chunk.ljust(cols)) for _, chunk, _ in rows]
        self.sty = []
        for kind, chunk, has_prompt in rows:
            cells = [PLAIN] * cols
            if kind == "cmd":
                cells = [Style(None, None, True, False, False)] * cols
                if has_prompt:
                    cells[0] = Style(None, None, False, False, True)
            self.sty.append(cells)

    def text(self):
        """The transcript's rows without trailing spaces, one per line, as ptyterm.Screen.text() gives a screen's."""
        return "\n".join("".join(row).rstrip() for row in self.grid)
