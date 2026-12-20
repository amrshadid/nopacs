# SPDX-License-Identifier: Apache-2.0
"""The results as the page shows them: the tables between the two marks of
docs/reference/compatibility.md are what a run prints, word for word, and
nothing in them is written by hand.
"""

from nopacs_scripts.compat.explained import DIFFERENCES, IN, OUT, RETRIEVED
from nopacs_scripts.report import Failure

BEGIN, END = "<!-- results: written by make check-compatibility -->", "<!-- end of the results -->"
DATED = "Run on "  # how the line of the date and the versions begins: it differs between runs that saw the same
HEADINGS = {IN: ("Into nopacs", "Sent by"), OUT: ("Out of nopacs: senders", "Sent to"), RETRIEVED: ("Out of nopacs: retrieves", "Retrieved by")}


def table(head, rows):
    """A Markdown table."""
    return "\n".join("| %s |" % " | ".join(map(str, r)) for r in [head, ["---"] * len(head), *rows])


def transfers(rows, files):
    """The tables of the files moved, one for each direction. rows are (way,
    counts of each outcome, the numbers of the causes)."""
    out = []
    for group, (heading, first) in HEADINGS.items():
        lines = [[name, n["equal"], n["converted"] or "-", n["changed"] or "-", n["refused"] or "-", ", ".join(map(str, sorted(causes))) or "-"]
                 for (of, name), n, causes in rows if of == group]
        out += ["## " + heading, "", table([first, "Equal", "Converted", "Changed", "Not moved", "Why"], lines), ""]
    used = sorted({c for _, _, causes in rows for c in causes})
    out += ["The numbers under \"Why\":", ""] + ["- **%d.** %s." % (i, DIFFERENCES[i - 1][3]) for i in used] + [""]
    return out


def answers(title, results, names):
    """A table of a question a row and an archive a column."""
    return ["## " + title, "", table(["Asked", *names], [[q, *(got[n] for n in names)] for q, got in results.items()]), ""]


def block(dated, files, rows, queries, commitments, requested, rejections):
    """Everything between the marks."""
    both = ("nopacs", "dcm4chee-arc")
    out = [DATED + dated, "", "%d files, each a study of its own." % len(files), "", *transfers(rows, files)]
    out += ["## Queries", "", table(["Asked by", "Questions", "Answered as the files say"], [[n, asked, right] for n, asked, right in queries]), ""]
    out += answers("Storage commitment", {"pynetdicom asks about " + q: a for q, a in commitments.items()}, both)
    out += [table(["nopacs is asked by", "Its report"], list(requested.items())), ""]
    out += answers("Rejection notes", rejections, both)
    return "\n".join(out).strip() + "\n"


def split(path):
    """The page before its marks, between them and after them."""
    with open(path, encoding="utf-8") as f:
        text = f.read()
    if text.count(BEGIN) != 1 or text.count(END) != 1:
        raise Failure("%s does not hold the two marks of the results" % path)
    before, rest = text.split(BEGIN)
    middle, after = rest.split(END)
    return before, middle.strip() + "\n", after


def same(one, two):
    """Whether two blocks say the same but for the day and the versions."""
    def undated(text):
        return [x for x in text.splitlines() if not x.startswith(DATED)]
    return undated(one) == undated(two)


def write(path, text):
    """Puts the results on the page."""
    before, _, after = split(path)
    with open(path, "w", encoding="utf-8") as f:
        f.write("%s%s\n\n%s\n%s%s" % (before, BEGIN, text, END, after))
