# SPDX-License-Identifier: Apache-2.0
"""Radiation therapy objects and segmentations: a structure set (with and
without a file meta group), a plan, a dose grid of 32-bit samples, and two
segmentations whose references to the images must be remapped with them."""

from nopacs_scripts.sections.kinds_common import ARCHIVED, Kind, held, label, stored
from nopacs_scripts.sections.kinds_images import CT2
from nopacs_scripts.sections import kinds_own as own


def own_seg(p, k):
    own.references_resolve(p, k, "basic")
    own.references_resolve(p, k, "longi")
    own.dates_and_uids(p, k, "longi")


def own_dose(p, k):
    """A dose grid is 32 bits a sample: stored as received and served as
    stored, which common checks 1 and 4 prove; here the header says so."""
    bad = [("Bits Allocated is %s" % stored(o).BitsAllocated) for _, o in k.subjects("raw") if o["state"] == "archived" and stored(o).BitsAllocated != 32]
    p.result(label(k, 7, "the dose grid is 32 bits a sample"), not bad, "Bits Allocated 32, 15 frames stored and served whole", bad)


def own_nometa(p, k):
    """A structure set stored as a bare data set (no Part 10 header): the
    archive holds a file with a file meta group written for it, naming one
    of the uncompressed little endian syntaxes the sender negotiated."""
    bad = []
    for e, o in k.subjects("raw"):
        if o["state"] != "archived":
            continue
        ds = stored(o)
        if "TransferSyntaxUID" not in ds.file_meta or str(ds.file_meta.TransferSyntaxUID) not in ("1.2.840.10008.1.2", "1.2.840.10008.1.2.1"):
            bad.append("the archived file's meta group names %s" % ds.file_meta.get("TransferSyntaxUID"))
        if e["meta"]:
            bad.append("the copy sent had a file meta group: the check is not testing a bare data set")
    p.result(label(k, 7, "a bare data set is archived with a file meta group"), not bad, "sent without a Part 10 header, archived as Part 10 in an uncompressed little endian syntax", bad)


KINDS = [
    Kind("rtstruct-bare", ["public:rtstruct-nometa"], frames="none", own=own_nometa, note="no file meta group"),
    Kind("rtstruct", ["public:rtstruct"], frames="none"),
    # Held at basic, rightly: the Institution Name of its beam (in the Beam
    # Sequence), which the basic profile removes, is "Here", and its top
    # level's Manufacturer, which it keeps, is
    # "Manufacturer name here". An institution's name of one word is matched
    # as a whole word, and no list of common words is kept (an institution
    # or a person may be named by one), so the check cannot tell it apart.
    Kind("rtplan", ["public:rtplan"], frames="none", via={"basic": held("residual_value", "identifier", key="kind")},
         note="its institution's name is a word its kept Manufacturer holds"),
    Kind("rtdose", ["public:rtdose"], own=own_dose, note="32-bit grid, 15 frames"),
    Kind("seg", ["public:seg"], support=CT2, via={"longi": ARCHIVED}, own=own_seg, note="three binary frames over a CT series"),
    Kind("seg-liver", ["public:seg-liver"]),
]
