# SPDX-License-Identifier: Apache-2.0
"""The multi-frame kinds with functional groups: enhanced MR and breast
tomosynthesis, whose dates and UIDs inside per-frame items must move and be
remapped like the top level's, and whose frames are counted as frames."""

from nopacs_scripts.sections.kinds_common import ARCHIVED, Kind, label, stored
from nopacs_scripts.sections import kinds_own as own


def frames_counted(p, k, expect):
    """The search answers Number Of Frames for each raw instance, equal to
    the file's, and the catalog counts the file as one instance."""
    bad = []
    for e, o in k.subjects("raw"):
        if o["state"] != "archived":
            continue
        got = own.qido_frames(p, e["sop"])
        if str(got) != str(expect):
            bad.append("%s: QIDO-RS Number Of Frames is %r, the file has %s" % (e["source"].rsplit("/", 1)[-1], got, expect))
        n = p.q("SELECT instances FROM series WHERE label = ?", o["row"]["series"])[0]["instances"]
        if n != 1:
            bad.append("the series holds %d instances for one multi-frame file" % n)
    p.result(label(k, 7, "frames are frames, not instances"), not bad, "Number Of Frames %s in the search answer, one instance in the series" % expect, bad)


def own_emr(p, k):
    own.dates_and_uids(p, k, "longi", nested_min=10)
    frames_counted(p, k, 10)


def own_bto(p, k):
    own.dates_and_uids(p, k, "longi", nested_min=1)
    frames_counted(p, k, 6)


def own_bto_large(p, k):
    frames_counted(p, k, 29)


KINDS = [
    Kind("enhanced-mr", ["public:emr"], via={"longi": ARCHIVED}, own=own_emr,
         note="no functional groups in the public file: a per-frame group with dates and a source image is planted"),
    Kind("bto", ["public:bto"], via={"longi": ARCHIVED}, own=own_bto, note="6 frames of 1359x614, groups with dates"),
    Kind("bto-large", ["public:bto-large"], own=own_bto_large, needs=("the optional 48 MB volume",), note="29 frames, 48 MB"),
]
