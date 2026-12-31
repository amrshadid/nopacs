# SPDX-License-Identifier: Apache-2.0
"""List the content items of structured reports, read by pydicom, and check
that texts given are in none of them.

A structured report's content (PS3.3 C.17.3) is a tree of content items in
Content Sequence (0040,A730), each with a concept name and a value of its
value type. De-identification treats each item by its concept (PS3.15
E.3.4, Table E.3.4-1), so what a reader needs to see of the result is the
tree: which concepts stayed, and what each holds. This script reads each
file with pydicom alone, nothing of nopacs', and prints one line per item:

    <file> <path> <code value>^<coding scheme> <value type> <value>

where the path is the item's indexes from the top ("0.2.1"), the value is
the item's text, name, date, time, UID, numbers or code meaning, and "-"
for a container or an item of no value. A concept written with a Coding
Scheme Version (0008,0103) shows it as PS3.16 does, "53^NCDR [2.0b]". Run as

    sr-items.py <file>... [--absent TEXT]...

it exits with status 1, naming each, when a text given after --absent is in
an item's value or anywhere in a file's bytes.
"""

import pydicom

from nopacs_scripts.report import failing

fail = failing("sr-items: ")

# The element that holds the value of each value type with a value of one
# element (PS3.3 Table C.17-5).
VALUE_KEYWORDS = {
    "TEXT": "TextValue",
    "PNAME": "PersonName",
    "DATE": "Date",
    "TIME": "Time",
    "DATETIME": "DateTime",
    "UIDREF": "UID",
}


def concept(item):
    """The item's concept name as "<code value>^<coding scheme>", its Coding
    Scheme Version after it in brackets where it has one, "-" for none."""
    seq = item.get("ConceptNameCodeSequence")
    if not seq:
        return "-"
    code = seq[0]
    version = code.get("CodingSchemeVersion", "")
    return "%s^%s%s" % (code.get("CodeValue", ""), code.get("CodingSchemeDesignator", ""), " [%s]" % version if version else "")


def value(item, vt):
    """The item's value as text, "-" for none."""
    if vt in VALUE_KEYWORDS:
        v = item.get(VALUE_KEYWORDS[vt])
        return "-" if v is None else str(v)
    if vt == "NUM":
        mv = item.get("MeasuredValueSequence")
        return str(mv[0].get("NumericValue", "-")) if mv else "-"
    if vt == "CODE":
        cc = item.get("ConceptCodeSequence")
        return str(cc[0].get("CodeMeaning", "-")) if cc else "-"
    return "-"


def items(ds, path=""):
    """Each content item of ds's Content Sequence, at any depth, as
    (path, concept, value type, value)."""
    out = []
    for i, item in enumerate(ds.get("ContentSequence", [])):
        at = "%s%d" % (path, i)
        vt = str(item.get("ValueType", "-"))
        out.append((at, concept(item), vt, value(item, vt)))
        out.extend(items(item, at + "."))
    return out


def main(argv):
    """Prints the items of each file and checks the texts after --absent."""
    files, absent = [], []
    args = iter(argv)
    for a in args:
        if a == "--absent":
            absent.append(next(args, ""))
        else:
            files.append(a)
    if not files:
        fail("usage: sr-items.py <file>... [--absent TEXT]...")
    problems = []
    for f in files:
        ds = pydicom.dcmread(f)
        found = items(ds)
        if not found:
            problems.append("%s: no content item" % f)
        for at, name, vt, v in found:
            print("%s %s %s %s %s" % (f, at, name, vt, v))
        with open(f, "rb") as fh:
            raw = fh.read()
        for text in absent:
            if text and (text.encode() in raw or any(text in v for _, _, _, v in found)):
                problems.append("%s: %r is in the file" % (f, text))
    if problems:
        fail("\n".join(problems))
    return 0
