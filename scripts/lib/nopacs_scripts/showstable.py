# SPDX-License-Identifier: Apache-2.0
"""What a picture or a transcript of the demonstration installation shows in place of what differs from run to run.

A label, an id, a UID, a key's public id, a request id, a time, a port and the
build's version are made fresh by every installation; the documentation shows
fixed ones of the same length, so a table keeps its columns and the same
installation always gives the same bytes. Labels and ids of the two series the
installation holds are replaced by fixed values everywhere; the rest (UIDs,
digests, request ids, tokens) by values taken in the order they first appear,
which is stable because the commands are run in a fixed order.
"""

import hashlib
import re

STAMP = r"\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z| ?[+-]\d{2}:\d{2})?"
SHOWN_PORT = "8443"
SHOWN_CLIENT = "127.0.0.1:52100"
# The key ids the pictures show, by the name of the context; the same length as a real id (12).
SHOWN_KEY_IDS = {"reviewer": "r6Ty3GnBq2Xf", "assistant": "k8Zp2QvXn5Rt"}
SHOWN_QUARANTINE = "q" + "3f9a1c7e5b2d8046" * 2 + "e1c7b5a3"
# Fixed labels and ids for the two series of the installation: the chest CT archived de-identified, and the study archived as received.
FIXED = {
    "chest": {"patient": "pat-7hqzmc3vd8n2xk4r", "patient_id": "pat_x3k9mq7wc2dh5vna", "study": "stu-e5tbw9jgy2ap6ufs",
              "study_id": "stu_f8n2rq6xk4vc9thj", "series": "ser-q8dkv3nhx7c4zr2m", "series_id": "ser_h5c9wt2xmj7dq4nb"},
    "raw": {"patient": "pat-b2xw6fjn9tq5cm8e", "patient_id": "pat_n6c4kv8xq3rt9wjd", "study": "stu-k7rd4yzg3hv9pa2x",
            "study_id": "stu_w9m3hq5xd7tn2kcf", "series": "ser-m3cs8tw5jq6nb9ye", "series_id": "ser_t4v8xk2qn6hc7dwm"},
}


def shown_time(m):
    """The fixed moment, written in the form of the time it replaces (its separator, whether it has a fraction of a second, and its zone).

    A fraction is shown at six digits whatever the clock gave: Linux gives nanoseconds and macOS microseconds,
    so its length is the machine's, not the program's."""
    t = m.group(0)
    rest = t[19:]
    if rest.startswith("."):
        rest = ".000000" + re.sub(r"^\.\d+", "", rest)
    return "2026-12-04" + t[10] + "09:00:00" + rest


def _digits(seed, n):
    """n decimal digits derived from seed."""
    out = ""
    i = 0
    while len(out) < n:
        out += str(int(hashlib.sha256(("%s-%d" % (seed, i)).encode()).hexdigest(), 16))
        i += 1
    return out[:n]


def real_names(series_rows):
    """{real: fixed} for the labels and ids of the series rows of `catalog series --json`: the 65-image series is the chest CT."""
    names = {}
    for r in series_rows:
        fixed = FIXED["chest" if str(r.get("instanceCount")) == "65" else "raw"]
        for real, key in ((r["patientLabel"], "patient"), (r["studyLabel"], "study"), (r["label"], "series"),
                          (r["patientId"], "patient_id"), (r["studyId"], "study_id"), (r["id"], "series_id")):
            names[real] = fixed[key]
    return names


class Stable:
    """Replaces, in the text it is given, what differs from run to run. One per picture or transcript: the order of first appearance is its own."""

    def __init__(self, inst):
        self.inst = inst
        self.fixed = dict(inst.names)
        for name, real in inst.key_ids.items():
            self.fixed[real] = SHOWN_KEY_IDS[name]
        if inst.quarantine_id:
            self.fixed[inst.quarantine_id] = SHOWN_QUARANTINE
        self.seen = {}

    def _seq(self, kind, value, make):
        """The replacement for value of this kind: the n-th distinct one seen gets make(n)."""
        table = self.seen.setdefault(kind, {})
        if value not in table:
            table[value] = make(len(table))
        return table[value]

    def apply(self, text):
        """The text as the documentation shows it."""
        inst = self.inst
        text = text.replace(inst.work, "/var/lib/nopacs-demo")
        for real in sorted(self.fixed, key=len, reverse=True):
            text = text.replace(real, self.fixed[real])
        text = re.sub(r"127\.0\.0\.1:\d{4,5}", SHOWN_CLIENT, text)
        text = re.sub(r"(?<=:)%d(?!\d)" % inst.api_port, SHOWN_PORT, text)
        text = re.sub(STAMP, shown_time, text)
        text = re.sub(r"v\d+\.\d+\.\d+-[0-9A-Za-z.-]*[0-9a-f]{12}(?:\+dirty)?", "v0.0.0-dev", text)
        # A 2.25 UID is a random number written without leading zeros, so its length varies from run to run;
        # every one is shown at 39 digits.
        text = re.sub(r"2\.25\.\d{20,}", lambda m: self._seq("uid", m.group(0), lambda n: "2.25." + _digits("uid%d" % n, 39)), text)
        text = re.sub(r"\b[0-9a-f]{32}\b", lambda m: self._seq("id32", m.group(0), lambda n: hashlib.sha256(("id32-%d" % n).encode()).hexdigest()[:32]), text)
        text = re.sub(r"\b[0-9a-f]{64}\b",lambda m: self._seq("sha", m.group(0), lambda n: hashlib.sha256(("sha%d" % n).encode()).hexdigest()), text)
        # A request id (16 letters and digits) is named after "request id", in a table's column after the outcome, or as a field.
        for pattern in (r"(?<=request id )[a-z0-9]{16}", r"(?<=\"requestId\": \")[a-z0-9]{16}",
                        r"(?<=done {2})[a-z0-9]{16}", r"(?<=refused {2})[a-z0-9]{16}", r"(?<=failed {2})[a-z0-9]{16}"):
            text = re.sub(pattern, lambda m: self._seq("request", m.group(0), lambda n: hashlib.sha256(("req%d" % n).encode()).hexdigest()[:16].translate(
                str.maketrans("0123456789", "ghjkmnpqrs"))), text)
        text = re.sub(r"(?<=\"id\": \")[a-z2-7]{26}(?=\")", lambda m: self._seq("entry", m.group(0), lambda n: hashlib.sha256(("entry%d" % n).encode()).hexdigest()[:26].translate(
            str.maketrans("0189", "abcd"))), text)
        # A de-identified file's size moves by a few bytes from run to run (its new UIDs are random, and
        # their length varies), and any rounding of it can fall either side of a step; so each size past a
        # megabyte is shown as a fixed stand-in, the same size the same stand-in, in the order first seen.
        text = re.sub(r"(?<=\"sizeBytes\": \")\d{7,}(?=\")", lambda m: self._seq("size", m.group(0), lambda n: str(34184832 + 4096 * (n - 1))), text)
        text = re.sub(r"(?<=confirm_token\": \")[^\"]+|(?<=confirmToken\": \")[^\"]+", lambda m: self._seq("token", m.group(0), lambda n: ("ct_" + hashlib.sha256(("tok%d" % n).encode()).hexdigest()).ljust(len(m.group(0)), "0")[:len(m.group(0))]), text)
        return text
