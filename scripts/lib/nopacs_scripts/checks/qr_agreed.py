# SPDX-License-Identifier: Apache-2.0
"""Check what a DIMSE receiver's C-FIND agrees to by Extended Negotiation
(PS3.4 C.5.1.1), asked by pynetdicom and compared with a reference filter over
the files the tenant holds: relational queries, by keys of any level; a date
and a time range as one period; and fuzzy matching of names. qr_viewers runs
it with its own spec and records.
"""
import unicodedata

import pydicom
from pynetdicom import AE
from pynetdicom.pdu_primitives import SOPClassExtendedNegotiation
from pynetdicom.sop_class import (
    StudyRootQueryRetrieveInformationModelFind as FIND,
    StudyRootQueryRetrieveInformationModelMove as MOVE,
)

from nopacs_scripts.checks.qr_scu import text

RELATIONAL, COMBINED, FUZZY = b"\x01", b"\x00\x01", b"\x00\x00\x01"


def item(sop_class, proposed):
    """A SOP Class Extended Negotiation item proposing the bytes."""
    it = SOPClassExtendedNegotiation()
    it.sop_class_uid = sop_class
    it.service_class_application_information = proposed
    return it


def answered(spec, sop_class, proposed):
    """The bytes the receiver answers a proposal with; None for no answer."""
    ae = AE(ae_title=spec["callers"]["pynetdicom"])
    ae.add_requested_context(sop_class)
    assoc = ae.associate(spec["host"], spec["port"], ae_title=spec["aet"], ext_neg=[item(sop_class, proposed)])
    if not assoc.is_established:
        return None
    got = assoc.acceptor.sop_class_extended.get(sop_class)
    assoc.release()
    return got


def components(name):
    """A name's component groups, each its first two components, folded: no
    case and no accents."""
    s = "".join(c for c in unicodedata.normalize("NFD", name.casefold()) if not unicodedata.combining(c))
    return [(g.split("^") + [""])[:2] for g in s.split("=")]


def fuzzy(query, name):
    """Whether a name matches by the rules the archive states: each component
    of the query begins the name's, family and given name in either order."""
    return any(all(a.startswith(b) for a, b in zip(stored, q)) or all(a.startswith(b) for a, b in zip(stored[::-1], q))
               for q in components(query) for stored in components(name))


def check_agreed(spec, recs, ident, find, check):
    """Runs the checks: ident builds an identifier, find sends it, check
    reports one result."""
    got = answered(spec, FIND, b"\x01" * 7)
    check("agreed: relational, combined, fuzzy and empty value; no more", got == b"\x01\x01\x01\x00\x00\x01\x00", repr(got))
    got = answered(spec, FIND, b"\x01")
    check("agreed: an answer as long as its proposal", got == b"\x01", repr(got))
    got = answered(spec, MOVE, b"\x01")
    check("agreed: no relational retrieval", got in (None, b"\x00"), repr(got))

    def asked(name, proposed, level, unique, keep, status=0xFF00, **keys):
        want = sorted({r[unique] for r in recs if keep(r)})
        res = find(spec, ident(level, **{unique: "", **keys}), ext_neg=[item(FIND, proposed)])
        if res is None:
            check(name, False, "the association was not made")
            return []
        answers, final, comment, statuses = res
        found = sorted(text(a, unique) for a in answers)
        check(name, final == 0x0000 and found == want and bool(want) and all(s == status for s in statuses[:-1]),
              "found %s, the reference %s, final %s %r, statuses %s" % (found, want, hex(final or 0), comment, {hex(s) for s in statuses}))
        return answers

    one = next(r for r in recs if r["StudyDate"] and r["StudyTime"] and "^" in r["PatientName"])
    asked("relational: series by modality, without their study", RELATIONAL, "SERIES", "SeriesInstanceUID",
          lambda r: r["Modality"] == one["Modality"], Modality=one["Modality"])
    answers = asked("relational: series by the patient's name and the study's date", RELATIONAL, "SERIES", "SeriesInstanceUID",
                    lambda r: r["PatientName"].lower() == one["PatientName"].lower() and r["StudyDate"] == one["StudyDate"],
                    PatientName=one["PatientName"], StudyDate=one["StudyDate"])
    check("relational: each series answers the name and the date asked",
          all(text(a, "PatientName").lower() == one["PatientName"].lower() and text(a, "StudyDate") == one["StudyDate"] for a in answers))
    answers = asked("relational: an image by its SOP Instance UID alone", RELATIONAL, "IMAGE", "SOPInstanceUID",
                    lambda r: r["SOPInstanceUID"] == one["SOPInstanceUID"], SOPInstanceUID=one["SOPInstanceUID"],
                    StudyInstanceUID="", SeriesInstanceUID="", PatientName="")
    check("relational: the image answers its study, its series and its patient's name",
          all(text(a, k) == one[k] for a in answers for k in ("StudyInstanceUID", "SeriesInstanceUID", "PatientName")),
          str([(text(a, "StudyInstanceUID"), text(a, "PatientName")) for a in answers]))
    asked("relational: images of a patient by modality", RELATIONAL, "IMAGE", "SOPInstanceUID",
          lambda r: r["PatientID"] == one["PatientID"] and r["Modality"] == one["Modality"],
          PatientID=one["PatientID"], Modality=one["Modality"])
    answers = asked("relational: the study of an image", RELATIONAL, "STUDY", "StudyInstanceUID",
                    lambda r: r["SOPInstanceUID"] == one["SOPInstanceUID"], SOPInstanceUID=one["SOPInstanceUID"])
    check("relational: a key below the level is answered empty", all("SOPInstanceUID" in a and text(a, "SOPInstanceUID") == "" for a in answers))
    asked("relational: studies with a series of a modality and a number", RELATIONAL, "STUDY", "StudyInstanceUID",
          lambda r: r["Modality"] == one["Modality"] and r["SeriesNumber"] == one["SeriesNumber"],
          ModalitiesInStudy="", Modality=one["Modality"], SeriesNumber=one["SeriesNumber"])
    # Modality is one series' with the description beside it: not a series of
    # each, which any study with both somewhere has.
    described = [(r, text(pydicom.dcmread(p, stop_before_pixels=True), "SeriesDescription")) for p, r in zip(spec["files"], recs)]
    studies = lambda keep: {r["StudyInstanceUID"] for r, d in described if keep(r["Modality"], d)}
    for modality, words in sorted({(r["Modality"], d) for r, d in described if d}):
        both = studies(lambda m, d: (m, d) == (modality, words))
        if studies(lambda m, _: m == modality) & studies(lambda _, d: d == words) - both:
            asked("relational: a modality and a description of one series, no study key asked", RELATIONAL, "STUDY", "StudyInstanceUID",
                  lambda r: r["StudyInstanceUID"] in both, Modality=modality, SeriesDescription=words)
            break
    else:
        check("relational: a study holds a modality and a description in two series", False, "none of the files does")
    numbered = next(r for r in recs if r["InstanceNumber"])
    asked("relational: images by class and number", RELATIONAL, "IMAGE", "SOPInstanceUID",
          lambda r: r["InstanceNumber"] == numbered["InstanceNumber"] and r["SOPClassUID"] == numbered["SOPClassUID"],
          InstanceNumber="0" + numbered["InstanceNumber"], SOPClassUID=numbered["SOPClassUID"])
    asked("relational: a key below the archive does not hold is not matched (FF01)", RELATIONAL, "STUDY", "StudyInstanceUID",
          lambda r: True, status=0xFF01, NumberOfSeriesRelatedInstances="1")

    def moment(r):
        return r["StudyDate"] + r["StudyTime"].replace(":", "")[:6].ljust(6, "0")

    # A period whose first time of day is after its last, as a viewer's "last
    # hours" is across midnight: no time of day is in both ranges alone.
    dated = sorted({moment(r) for r in recs if r["StudyDate"] and r["StudyTime"]})
    pairs = [(a, b) for a in dated for b in dated if a[:8] < b[:8] and a[8:] > b[8:]]
    if not pairs:
        check("combined: the files hold a period across midnight", False, "moments %s" % dated)
        return
    a, b = pairs[0]
    asked("combined: a date and a time range are one period", COMBINED, "STUDY", "StudyInstanceUID",
          lambda r: r["StudyDate"] and r["StudyTime"] and a <= moment(r) <= b, StudyDate=a[:8] + "-" + b[:8], StudyTime=a[8:] + "-" + b[8:])
    res = find(spec, ident("STUDY", StudyInstanceUID="", StudyDate=a[:8] + "-" + b[:8], StudyTime=a[8:] + "-" + b[8:]))
    check("combined: not proposed, each range is matched alone and none is in both", res is not None and res[1] == 0 and not res[0], str(res and len(res[0])))

    def refused(name, proposed, status, says, **keys):
        res = find(spec, ident("STUDY", StudyInstanceUID="", **keys), ext_neg=[item(FIND, proposed)])
        check(name, res is not None and not res[0] and res[1] == status and says in res[2], str(res and res[1:3]))

    for times in ("1-2", "220-230", "xx-yy"):
        refused("combined: the time range %s is refused" % times, COMBINED, 0xA900, "StudyTime", StudyDate="20240101-20240102", StudyTime=times)
    for name, proposed in (("fuzzy", FUZZY), ("plain", b"\x00")):
        refused("%s: 70 names are refused, and why is said" % name, proposed, 0xC000, "more than 64 values",
                PatientName=["Roe^Ann%d" % i for i in range(70)])

    family, given = one["PatientName"].split("^")[:2]
    for name, key in (("the beginnings of both names", family[:3] + "^" + given[:2]), ("given name first", given + "^" + family),
                      ("one name alone", given[:3]), ("in capitals", one["PatientName"].upper())):
        asked("fuzzy: " + name, FUZZY, "STUDY", "StudyInstanceUID", lambda r, key=key: r["PatientName"] and fuzzy(key, r["PatientName"]),
              PatientName=key)
    asked("fuzzy: both names typed with a space", FUZZY, "STUDY", "StudyInstanceUID",
          lambda r: r["PatientName"] and fuzzy(given + "^" + family, r["PatientName"]), PatientName=given + " " + family)
