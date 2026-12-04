# SPDX-License-Identifier: Apache-2.0
"""Whole slide images: a tiled volume, a label image, one of a slide's levels
that names a concatenation, and the two halves of a real concatenation
(PS3.3 C.7.6.16.2.2.4): two instances that are one image, whose Concatenation
UID and source UID must stay equal when remapped."""

import os

from nopacs_scripts.sections.kinds_common import ARCHIVED, Kind, held, label, stored
from nopacs_scripts.sections import kinds_own as own


def own_specimen(p, k):
    """Specimen and container identifiers name a case: a profile over the
    basic profile does not leave the identifiers the file came with. Read at
    the longitudinal receiver, whose profile removes the Issuer of Accession
    Number Sequence the basic profile keeps (and is held for at basic)."""
    bad = []
    pairs = own.archived_pairs(k, "longi")
    if not pairs:
        # A check of no archived copy would pass on nothing: fail, never skip.
        p.result(label(k, 7, "specimen and container identifiers do not survive"), False,
                 "", ["no copy was archived at the longitudinal receiver"])
        return
    for e, sent, arch in pairs:
        for seq in ("SpecimenDescriptionSequence",):
            a = [str(i.get("SpecimenIdentifier", "")) for i in sent.get(seq, [])]
            b = [str(i.get("SpecimenIdentifier", "")) for i in arch.get(seq, [])]
            bad += ["specimen identifier %r kept" % x for x in a if x and x in b]
        if sent.get("ContainerIdentifier") and sent.ContainerIdentifier == arch.get("ContainerIdentifier"):
            bad.append("the container identifier %r was kept" % sent.ContainerIdentifier)
    p.result(label(k, 7, "specimen and container identifiers do not survive"), not bad, "no identifier of the slide's specimen or container left", bad)


def own_concat(p, k):
    """Two parts of one image: archived in one series, each remapped to the
    same Concatenation UID and the same source UID, the frame offsets and
    part numbers as sent, at the receiver as received and at basic."""
    bad = []
    for tag in ("raw", "basic"):
        got = [(stored(o), e) for e, o in k.subjects(tag) if o["state"] == "archived"]
        if len(got) != 2:
            bad.append("%s: %d of 2 parts archived" % (tag, len(got)))
            continue
        cat = {str(ds.get("ConcatenationUID")) for ds, _ in got}
        src = {str(ds.get("SOPInstanceUIDOfConcatenationSource")) for ds, _ in got}
        series = {str(ds.SeriesInstanceUID) for ds, _ in got}
        if len(cat) != 1 or "None" in cat:
            bad.append("%s: the parts' Concatenation UIDs are %s" % (tag, sorted(cat)))
        if len(src) != 1 or "None" in src:
            bad.append("%s: the parts' source UIDs are %s" % (tag, sorted(src)))
        if len(series) != 1:
            bad.append("%s: the parts are in %d series" % (tag, len(series)))
        numbers = sorted((int(ds.InConcatenationNumber), int(ds.ConcatenationFrameOffsetNumber), int(ds.InConcatenationTotalNumber)) for ds, _ in got)
        if numbers != [(1, 0, 2), (2, 2, 2)]:
            bad.append("%s: part numbers, frame offsets and totals are %s, not (1, 0, 2) and (2, 2, 2)" % (tag, numbers))
    p.result(label(k, 7, "both parts: one remapped Concatenation UID and source UID, offsets kept"), not bad,
             "two parts in one series, equal Concatenation UID and source UID, offsets 0 and 2, as received and at basic", bad)


KINDS = [
    # Held at basic, rightly: the issuer of its container and specimen
    # identifiers ("http://test.org/specimens/2019"), which the basic profile
    # empties (Table E.1-1, Z), is also the issuer in its Issuer of Accession
    # Number Sequence, which no row of the table names and so is kept; the
    # file still names the issuing site. Archived at the longitudinal
    # receiver, whose profile removes that sequence.
    Kind("wsi", ["public:wsi"], via={"basic": held("residual_value", "identifier", key="kind"), "longi": ARCHIVED}, own=own_specimen,
         note="tiled volume, 25 frames; an issuer the basic profile keeps"),
    Kind("wsi-label", ["built:wsi-label.dcm"], via={"basic": held("burned_in_risk", "slide_label")}, note="a slide label image: at risk of burned-in text"),
    Kind("wsi-ohif", ["public:wsi-ohif"], note="names a concatenation of one part"),
    Kind("wsi-concat", ["built:wsi-concat-1.dcm", "built:wsi-concat-2.dcm"], own=own_concat, note="two parts of one image"),
]
