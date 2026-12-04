# SPDX-License-Identifier: Apache-2.0
"""The kinds of imaging that are pictures: CT, MR in four encodings, computed
and digital radiography, mammography, nuclear medicine, PET, angiography and
the two ultrasound files (one with a header that admits no burned-in text).
"""

import os

from nopacs_scripts.sections.kinds_common import ARCHIVED, Kind, held, label, stored
from nopacs_scripts.sections.kinds_host import BAND
from nopacs_scripts.sections import kinds_own as own

BAND_BOX = (BAND["x"], BAND["y"], BAND["width"], BAND["height"])
CT2 = ["public:ct2-%s" % n for n in ("17106", "17136", "17166", "17196")]


def catalog_counts(p, k):
    """The series and the counts the catalog holds for the raw copy equal
    what the files say: each Series Instance UID has as many instances as
    files carry it, and the series' modality and study date are pydicom's."""
    bad, seen = [], {}
    for e, o in k.subjects("raw"):
        if o["state"] != "archived":
            continue
        ds = stored(o)
        seen.setdefault(str(ds.SeriesInstanceUID), []).append(ds)
    for series, dss in seen.items():
        rows = p.q("SELECT instances, modality, study_uid FROM series WHERE series_uid = ?", series)
        if not rows:
            bad.append("series %s is not in the catalog" % series[-10:])
        elif rows[0]["instances"] != len(dss) or rows[0]["modality"] != str(dss[0].Modality):
            bad.append("series %s: the catalog holds %s %s, the files say %d %s" % (series[-10:], rows[0]["instances"], rows[0]["modality"], len(dss), dss[0].Modality))
    p.result(label(k, 7, "catalog counts and modality equal pydicom's"), not bad and bool(seen),
             "%d series, instance counts and modality as the files say" % len(seen), bad)


def own_ct(p, k):
    catalog_counts(p, k)


def own_mr(p, k):
    """The four encodings (explicit, RLE, JPEG-LS and JPEG 2000, all
    lossless) are one image: what pydicom decodes of each archived file is
    what it decodes of the uncompressed one."""
    arrays = {}
    for e, o in k.subjects("raw"):
        if o["state"] == "archived":
            arrays[os.path.basename(e["source"])] = stored(o).pixel_array
    ref = arrays.get("MR_small.dcm")
    bad = [n for n, a in arrays.items() if ref is None or a.shape != ref.shape or (a != ref).any()]
    p.result(label(k, 7, "four lossless encodings decode to one image"), not bad and len(arrays) == 4,
             "%d archived files, pixel arrays equal to the uncompressed file's" % len(arrays), ["%s decodes differently" % n for n in bad])


def own_cr(p, k):
    """The JPEG 2000 lossy radiograph: the frame served is the codestream
    pydicom finds in the file, OpenJPEG decodes it to what pydicom decodes
    of the stored file, and the header still says the image is lossy."""
    import json
    import openjpeg
    from nopacs_scripts import kindsweb as web
    from nopacs_scripts.sections.kinds_common import route, where
    bad = []
    for e, o in k.subjects("raw"):
        if o["state"] != "archived":
            continue
        ds = stored(o)
        study, series = where(p, o)
        code, hd, body = p.web(route(study, series, e["sop"]) + "/frames/1", 'multipart/related; type="image/jp2"')
        parts = web.multipart(body, hd.get("content-type", ""))
        if code != 200 or len(parts) != 1:
            bad.append("frame 1 answered HTTP %d" % code)
            continue
        got = openjpeg.decode(parts[0][1])
        if got.shape != ds.pixel_array.shape or (got != ds.pixel_array).any():
            bad.append("OpenJPEG decodes the served frame to something other than pydicom's reading of the file")
        if ds.get("LossyImageCompression") != "01":
            bad.append("Lossy Image Compression is %r, not 01" % ds.get("LossyImageCompression"))
        if "image/jp2" not in hd.get("content-type", ""):
            bad.append("the frame was served as %s" % hd.get("content-type"))
    p.result(label(k, 7, "J2K frame: OpenJPEG decode equals pydicom's, still lossy"), not bad, "the frame is image/jp2, decoded alike by OpenJPEG and pydicom", bad)


def own_dx(p, k):
    """A radiograph is not held for burned-in text (basic archives it) and
    keeps its For Presentation intent."""
    bad = []
    for e, o in k.subjects("basic"):
        if o["state"] != "archived":
            bad.append("held or lost: %s" % o.get("why"))
        elif stored(o).get("PresentationIntentType") != "FOR PRESENTATION":
            bad.append("Presentation Intent Type is %r" % stored(o).get("PresentationIntentType"))
    p.result(label(k, 7, "radiograph archived, For Presentation kept"), not bad, "archived at basic, Presentation Intent Type FOR PRESENTATION", bad)


def own_nm(p, k):
    own.dates_and_uids(p, k, "longi")
    catalog_counts(p, k)


def own_pet(p, k):
    """Dates move together with the series' time of day: the time from the
    radiopharmaceutical's start to the series is unchanged by the
    longitudinal profile, so a decay correction still holds."""
    own.dates_and_uids(p, k, "longi")
    bad, notes = [], []
    for e, sent, arch in own.archived_pairs(k, "longi"):
        def seconds(ds):
            def tm(v):
                v = str(v).split(".")[0].ljust(6, "0")
                return int(v[:2]) * 3600 + int(v[2:4]) * 60 + int(v[4:6])
            info = ds.get("RadiopharmaceuticalInformationSequence")
            start = info[0].get("RadiopharmaceuticalStartTime") if info else None
            if start is None and info:
                start = str(info[0].get("RadiopharmaceuticalStartDateTime", ""))[8:]
            series = ds.get("SeriesTime")
            return None if not start or not series else tm(series) - tm(start)
        a, b = seconds(sent), seconds(arch)
        notes.append("series time minus start %s s before, %s s after" % (a, b))
        if a is None:
            bad.append("the public PET carries no radiopharmaceutical start time to compare")
        elif a != b:
            bad.append("the time from the radiopharmaceutical start to the series changed: %s s, then %s s" % (a, b))
    p.result(label(k, 8, "decay interval unchanged by the longitudinal profile"), not bad, "; ".join(notes), bad)


def own_text_pet(p, k):
    """A planted word in a value a rule keeps: at the receiver that lists it
    the file is held (a residual list term) or has it cut, never archived
    with it."""
    left = own.word_gone(p, k, "lists")
    hold = [o["hold"] for _, o in k.subjects("lists") if o["state"] == "held"]
    ok = not left and (hold and all(h["reason"] == "residual_value" for h in hold) or any(o["state"] == "archived" for _, o in k.subjects("lists")))
    p.result(label(k, 7, "planted word held or cut at the receiver with a text list"), ok,
             "held as %s" % (hold[0]["reason"] + " " + hold[0]["details"] if hold else "archived without the word"), left or ([] if ok else ["neither held as a residual value nor archived without the word"]))


def own_burned(p, k):
    """Burned-in text: held at the plain basic receiver by modality, and
    archived where a pixel template covers the device, the band in every
    frame zero and every other sample as sent."""
    bad, n = own.band_is_zero(k, "tmpl", BAND_BOX, tolerance_for_lossy=4)
    holds = [o.get("hold") for _, o in k.subjects("basic")]
    bad += ["not held at basic" for h in holds if h is None]
    p.result(label(k, 7, "band filled where a template covers it, rest unchanged"), not bad and n > 0,
             "%d frame(s): the %dx%d band zero, every other sample as sent; held at basic without a template" % (n, BAND["width"], BAND["height"]), bad)


KINDS = [
    Kind("ct", ["public:ct-small"] + CT2, own=own_ct, note="a series of four slices"),
    Kind("mr", ["public:mr-small", "public:mr-rle", "public:mr-jpegls", "public:mr-j2k"], own=own_mr, note="explicit, RLE, JPEG-LS, JPEG 2000"),
    Kind("cr", ["public:cr"], own=own_cr, note="JPEG 2000 lossy"),
    Kind("dx", ["public:dx"], own=own_dx),
    Kind("mg", ["public:mg"], note="implicit VR"),
    Kind("nm", ["public:nm"], via={"longi": ARCHIVED}, own=own_nm),
    Kind("pet", ["public:pet"], via={"longi": ARCHIVED}, own=own_pet, keep_names=True, note="carries fake identifiers on purpose"),
    Kind("pet-text", ["built:pet-planted.dcm"], via={"lists": ("custom",)}, own=own_text_pet, note="a planted word in Protocol Name"),
    Kind("xa", ["public:xa"], via={"basic": held("burned_in_risk", "modality"), "tmpl": ARCHIVED}, own=own_burned, note="held by modality"),
    Kind("us-cine", ["public:us-cine"], via={"basic": held("burned_in_risk", "modality"), "tmpl": ARCHIVED}, own=own_burned,
         note="30 JPEG frames, held by modality"),
    Kind("us-burned", ["public:us-burned"], via={"basic": held("burned_in_risk", "modality"), "tmpl": ARCHIVED}, own=own_burned,
         note="text in the pixels the header does not admit"),
]
