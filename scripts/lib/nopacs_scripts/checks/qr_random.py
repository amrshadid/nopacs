# SPDX-License-Identifier: Apache-2.0
"""Compare a DIMSE receiver's C-FIND with a reference filter over the files
the tenant holds, query after query drawn at random: every level, every
behavior a requestor may agree to by Extended Negotiation (PS3.4 C.5.1.1), one
to four keys of any level the query may hold, their values taken from the files
or made from them (a range that begins or ends at, just before or just after a
study's time, a pattern, a name typed with a space). Each query's rows, and
each answer's value of every key asked, must be the reference's. The draw is
seeded, so a difference is printed with the query that shows it and comes back
on the next run. qr_viewers runs it with its own spec and records.
"""
import random

import pydicom

from nopacs_scripts.checks.qr_agreed import FIND, fuzzy, item
from nopacs_scripts.checks.qr_scu import text

SEED, QUERIES = 20240101, 400
UNIQUE = {"STUDY": "StudyInstanceUID", "SERIES": "SeriesInstanceUID", "IMAGE": "SOPInstanceUID"}
OF_STUDY = ["PatientName", "PatientID", "StudyDate", "StudyTime", "AccessionNumber", "StudyID", "StudyDescription", "StudyInstanceUID"]
OF_SERIES = ["Modality", "SeriesNumber", "SeriesDescription", "SeriesInstanceUID"]
OF_IMAGE = ["InstanceNumber", "SOPClassUID", "SOPInstanceUID"]


def described(spec, recs):
    """The records with the two descriptions the other checks do not read."""
    out = []
    for path, r in zip(spec["files"], recs):
        ds = pydicom.dcmread(path, stop_before_pixels=True)
        out.append({**r, "StudyDescription": text(ds, "StudyDescription"), "SeriesDescription": text(ds, "SeriesDescription")})
    return out


def micros(clock, last=False):
    """A TM value as microseconds of the day: the parts it leaves out are
    zero, or with last the greatest they can be, the end of a range; a
    fraction is the time it writes (PS3.5 6.2)."""
    whole, dot, fraction = clock.replace(":", "").partition(".")
    whole += "235959"[len(whole):] if last else "000000"[len(whole):]
    us = int(fraction.ljust(6, "0")[:6]) if dot else 999999 if last else 0
    return (int(whole[:2]) * 3600 + int(whole[2:4]) * 60 + int(whole[4:6])) * 1000000 + us


def clock_of(us):
    """Microseconds of the day as a TM value, its fraction without the zeros
    at its end."""
    s, f = divmod(us, 1000000)
    out = "%02d%02d%02d" % (s // 3600, s // 60 % 60, s % 60)
    return out + (".%06d" % f).rstrip("0") if f else out


def in_range(value, query, low, high):
    """Whether a value is in a range "a-b", "a-" or "-b", each end read by
    its own function."""
    a, b = query.split("-")
    return (not a or low(a) <= value) and (not b or value <= high(b))


def holds(kw, query, stored, agreed):
    """Whether a stored value matches one key."""
    if query == "":
        return True
    if not stored:
        return False
    if kw == "PatientName":
        q, v = query.lower(), stored.lower()
        if "fuzzy" in agreed:
            return any(fuzzy(x, stored) for x in {q, "^".join(q.split())} | {q} if x)
        return pattern(q.replace(" ", "?"), v)
    if kw == "StudyDate" and "-" in query:
        return in_range(stored, query, str, str)
    if kw == "StudyTime":
        v = micros(stored)
        if "-" in query:
            return in_range(v, query, micros, lambda b: micros(b, True))
        return micros(query) <= v <= (micros(query) if "." in query else micros(query, True))
    if kw in ("SeriesNumber", "InstanceNumber"):
        return int(stored) == int(query)
    return pattern(query, stored)


def pattern(query, value):
    """Wildcard matching (PS3.4 C.2.2.2.4), by dynamic programming rather
    than a regular expression, so the reference shares nothing with what it
    checks."""
    row = [True] + [False] * len(value)
    for q in query:
        if q == "*":
            for i in range(1, len(row)):
                row[i] = row[i] or row[i - 1]
        else:
            row = [False] + [row[i] and q in ("?", value[i]) for i in range(len(value))]
    return row[-1]


def wanted(recs, level, keys, agreed):
    """The unique keys of the rows the reference finds: a file holds for every
    key at once, so keys below a study are of one series and one image."""
    paired = "combined" in agreed and "-" in keys.get("StudyDate", "") and "-" in keys.get("StudyTime", "")
    if paired:
        d, t = keys["StudyDate"].split("-"), keys["StudyTime"].split("-")
        paired = [bool(x) for x in d] == [bool(x) for x in t]
    out = set()
    for r in recs:
        rest = keys
        if paired:
            rest = {k: v for k, v in keys.items() if k not in ("StudyDate", "StudyTime")}
            if not r["StudyDate"] or not r["StudyTime"]:
                continue
            at = (r["StudyDate"], micros(r["StudyTime"]))
            if d[0] and at < (d[0], micros(t[0])) or d[1] and at > (d[1], micros(t[1], True)):
                continue
        if all(holds(k, v, r[k], agreed) for k, v in rest.items()):
            out.add(r[UNIQUE[level]])
    return sorted(out)


def draw_value(rnd, kw, r, agreed):
    """A value for a key, from a file's own."""
    v = r[kw]
    if not v or rnd.random() < 0.25:
        return ""
    if kw == "StudyTime":
        def end(x, off):
            us = max(0, min(86399999999, micros(x) + off))
            return rnd.choice([clock_of(us), clock_of(us), clock_of(us)[:6]])
        off = rnd.choice([0, 0, 1, -1, 29000, -29000])
        return rnd.choice([end(v, off) + "-", "-" + end(v, off), end(v, off) + "-" + end(v, rnd.choice([0, 1, 4000000])), clock_of(micros(v))])
    if kw == "StudyDate":
        return rnd.choice([v, v + "-", "-" + v, v + "-" + v, v + "-20991231"])
    if kw == "PatientName":
        parts = (v.split("=")[0].split("^") + [""])[:2]
        typed = " ".join(p for p in parts if p)
        return rnd.choice([v.split("=")[0].upper(), typed, parts[0][:3] + "^" + parts[1][:2] if "fuzzy" in agreed else parts[0][:3] + "*",
                           parts[1] + "^" + parts[0] if "fuzzy" in agreed else "*" + parts[1]])
    if kw in ("StudyDescription", "SeriesDescription"):
        # A backslash or a wildcard of the value itself would be read as one
        # of the key's.
        return rnd.choice([v, v[:3] + "*", "*" + v[2:5] + "*", "?" + v[1:]])
    return v


def draw(rnd, recs):
    """One query: its level, what is agreed, and its keys."""
    level = rnd.choice(["STUDY", "SERIES", "IMAGE"])
    agreed = {a for a in ("relational", "combined", "fuzzy") if rnd.random() < 0.5}
    r = rnd.choice(recs)
    pool, keys = list(OF_STUDY), {}
    if level != "STUDY" or "relational" in agreed:
        pool += OF_SERIES
    if level == "IMAGE" or "relational" in agreed:
        pool += OF_IMAGE
    if "relational" not in agreed:
        # The unique keys above are the standard's to ask (C.4.1.2.2).
        if level != "STUDY":
            keys["StudyInstanceUID"] = r["StudyInstanceUID"]
        if level == "IMAGE":
            keys["SeriesInstanceUID"] = r["SeriesInstanceUID"]
    for kw in rnd.sample(pool, rnd.randint(1, 4)):
        # Mostly one file's values, so a query of several keys finds rows.
        keys.setdefault(kw, draw_value(rnd, kw, r if rnd.random() < 0.85 else rnd.choice(recs), agreed))
    if "combined" in agreed and rnd.random() < 0.5 and r["StudyDate"] and r["StudyTime"]:
        keys["StudyDate"], keys["StudyTime"] = rnd.choice([
            (r["StudyDate"] + "-", clock_of(micros(r["StudyTime"]) + rnd.choice([0, 1, 29000, -1])) + "-"),
            ("-" + r["StudyDate"], "-" + clock_of(max(0, micros(r["StudyTime"]) + rnd.choice([0, 1, -1000, -1])))),
            ("20000101-" + r["StudyDate"], "235959-" + clock_of(micros(r["StudyTime"]))[:rnd.choice([4, 6, 13])])])
    keys.setdefault(UNIQUE[level], "")
    return level, agreed, keys


def same(kw, answered, held):
    """Whether an answered value is the file's: a time is the same time."""
    if kw == "StudyTime" and answered and held:
        return micros(answered) == micros(held)
    return answered == held


def check_random(spec, recs, ident, find, check):
    """Runs the comparison: ident builds an identifier, find sends it, check
    reports one result."""
    recs = described(spec, recs)
    by = {level: {r[kw]: r for r in recs} for level, kw in UNIQUE.items()}
    below = {"STUDY": OF_SERIES + OF_IMAGE, "SERIES": OF_IMAGE, "IMAGE": []}
    rnd, rows, empty, differ = random.Random(SEED), 0, 0, []
    for n in range(QUERIES):
        level, agreed, keys = draw(rnd, recs)
        bits = bytes([1 if a in agreed else 0 for a in ("relational", "combined", "fuzzy")])
        res = find(spec, ident(level, **keys), ext_neg=[item(FIND, bits)] if agreed else None)
        want = wanted(recs, level, keys, agreed)
        rows, empty = rows + len(want), empty + (not want)
        what = "query %d: %s %s %s" % (n, level, sorted(agreed), keys)
        if res is None:
            differ.append(what + ": the association was not made")
            continue
        answers, final, comment, _ = res
        found = sorted(text(a, UNIQUE[level]) for a in answers)
        if final != 0x0000 or found != want:
            differ.append("%s: found %s, the reference %s, final %s %r" % (what, found, want, hex(final or 0), comment))
            continue
        for a in answers:
            row = by[level][text(a, UNIQUE[level])]
            for kw in keys:
                held = "" if kw in below[level] else row[kw]
                if not same(kw, text(a, kw), held):
                    differ.append("%s: %s answered %r, the file holds %r" % (what, kw, text(a, kw), held))
    for d in differ:
        print("DIFFER", d)
    check("random: %d queries, %d rows, %d of them finding none" % (QUERIES, rows, empty), not differ and rows > QUERIES and empty < QUERIES // 2,
          "%d differences" % len(differ))
