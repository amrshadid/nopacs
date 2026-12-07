# SPDX-License-Identifier: Apache-2.0
"""Check NoPACs' DICOM audit messages against the standard's own schema.

A message that only the code that wrote it reads proves nothing about its
format. The schema is PS3.15 A.5.1.1's RELAX NG Compact text, fetched from
the standard (nopacs_scripts.auditschema). Every message is validated with
jing, and, converted to RELAX NG XML with trang, with `xmllint --relaxng`, a
second implementation that shares no code with the first. A message of a
wrong shape is also given to both, to show they would refuse it. Last, no
message may hold any line of forbidden.txt: the original identifiers, names,
secrets and paths the synthetic entries were made with.

    audit-dicom.py <dir> <jing> <trang> <xmllint> <cache>

<dir> holds messages/*.xml and forbidden.txt; <jing> and <trang> are the
commands of the jingtrang package (or `java -jar` lines are not accepted:
name one program each); <cache> is where the schema is kept. Prints
"valid <n>" per validator and exits 1 with a reason on any disagreement.
"""

import glob
import os
import subprocess
import tempfile

from nopacs_scripts import auditschema
from nopacs_scripts.report import failing

fail = failing("check-audit-dicom: ")


def run(args):
    p = subprocess.run(args, capture_output=True, text=True, timeout=300)
    return p.returncode, (p.stdout + p.stderr).strip()


def main(argv):
    if len(argv) != 5:
        fail("usage: audit-dicom.py <dir> <jing> <trang> <xmllint> <cache>")
    directory, jing, trang, xmllint, cache = argv
    files = sorted(glob.glob(os.path.join(directory, "messages", "*.xml")))
    if not files:
        fail("no message in %s/messages" % directory)
    rnc = auditschema.load(cache)
    with tempfile.TemporaryDirectory() as tmp:
        rng = os.path.join(tmp, "audit.rng")
        code, out = run([trang, "-I", "rnc", "-O", "rng", rnc, rng])
        if code != 0:
            fail("trang could not convert the schema: " + out)

        for f in files:
            code, out = run([jing, "-c", rnc, f])
            if code != 0:
                fail("jing refuses %s: %s" % (os.path.basename(f), out))
            code, out = run([xmllint, "--noout", "--relaxng", rng, f])
            if code != 0:
                fail("xmllint refuses %s: %s" % (os.path.basename(f), out))
        print("valid %d jing" % len(files))
        print("valid %d xmllint" % len(files))

        # The validators must notice a wrong message.
        with open(files[0], encoding="utf-8") as f:
            good = f.read()
        for name, bad in (("no event", good.replace("<EventIdentification", "<EventIdentificationX").replace("</EventIdentification>", "</EventIdentificationX>")),
                          ("no outcome", good.replace(" EventOutcomeIndicator=", " Outcome="))):
            if bad == good:
                fail("the wrong message %r is the right one: the check cannot show it notices" % name)
            path = os.path.join(tmp, "bad.xml")
            with open(path, "w", encoding="utf-8") as f:
                f.write(bad)
            if run([jing, "-c", rnc, path])[0] == 0:
                fail("jing accepted the message with %s" % name)
            if run([xmllint, "--noout", "--relaxng", rng, path])[0] == 0:
                fail("xmllint accepted the message with %s" % name)
        print("refused 2 wrong messages")

    with open(os.path.join(directory, "forbidden.txt"), encoding="utf-8") as f:
        forbidden = [line.rstrip("\n") for line in f if line.strip()]
    if not forbidden:
        fail("forbidden.txt is empty: nothing to search for")
    for f in files:
        with open(f, encoding="utf-8") as fh:
            text = fh.read()
        for s in forbidden:
            if s in text:
                fail("%s holds %r" % (os.path.basename(f), s))
    print("searched %d messages for %d original values: none found" % (len(files), len(forbidden)))
