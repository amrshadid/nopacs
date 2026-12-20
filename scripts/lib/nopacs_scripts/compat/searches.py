# SPDX-License-Identifier: Apache-2.0
"""The same questions asked of NoPACs by each product that can ask: C-FIND by
dcmtk, pynetdicom and Orthanc, QIDO-RS by Orthanc's plugin and
dicomweb-client. The right answer is worked out from the files themselves,
read by pydicom (checks.qr_scu holds that filter), not from another archive.
"""

from dicomweb_client.api import DICOMwebClient
from pynetdicom.sop_class import StudyRootQueryRetrieveInformationModelFind

from nopacs_scripts.checks.qr_scu import answers_agree, findscu, pynetdicom_find, records, reference, text
from nopacs_scripts.compat.host import MAIN

UNIQUE = {"STUDY": "StudyInstanceUID", "SERIES": "SeriesInstanceUID", "IMAGE": "SOPInstanceUID"}


def questions(recs):
    """(level, keys): what a person at another archive or a viewer asks."""
    mr, ko = (next(r for r in recs if r["Modality"] == m) for m in ("MR", "KO"))
    return [
        ("STUDY", {}),
        ("STUDY", {"StudyInstanceUID": mr["StudyInstanceUID"]}),
        ("STUDY", {"PatientID": mr["PatientID"]}),
        ("STUDY", {"PatientName": mr["PatientName"][:3] + "*"}),
        # The key object's header is so long that the archive does not keep it beside the file.
        ("STUDY", {"PatientName": ko["PatientName"]}),
        ("STUDY", {"StudyDate": "20000101-20091231"}),
        ("STUDY", {"ModalitiesInStudy": "MR"}),
        ("SERIES", {"StudyInstanceUID": mr["StudyInstanceUID"]}),
        ("IMAGE", {"StudyInstanceUID": mr["StudyInstanceUID"], "SeriesInstanceUID": mr["SeriesInstanceUID"]}),
    ]


def by_findscu(args, p, work):
    """dcmtk's findscu: (the unique keys found, what its answers get wrong)."""
    spec = {"host": "127.0.0.1", "port": p.ports[MAIN], "aet": "NOPACS", "dcmtk": args.dcmtk, "work": work}

    def ask(recs, level, keys):
        _, _, answers = findscu(spec, "-S", level, keys, "STORESCU")
        return [text(a, UNIQUE[level]) for a in answers], answers_agree(recs, level, answers)
    return ask


def by_pynetdicom(p):
    """pynetdicom's C-FIND."""
    spec = {"host": "127.0.0.1", "port": p.ports[MAIN], "aet": "NOPACS", "callers": {"pynetdicom": "PYNET"}}

    def ask(recs, level, keys):
        _, answers, wrong = pynetdicom_find(spec, StudyRootQueryRetrieveInformationModelFind, level, keys)
        return [text(a, UNIQUE[level]) for a in answers], wrong + answers_agree(recs, level, answers)
    return ask


def by_orthanc(orthanc):
    """Orthanc's C-FIND, asked of its REST API."""
    def ask(recs, level, keys):
        query = {**{UNIQUE[level]: ""}, **keys}
        ok, made = orthanc.ask("POST", "/modalities/nopacs/query", {"Level": "Instance" if level == "IMAGE" else level.capitalize(), "Query": query})
        if not ok:
            return [], [made]
        return [a[UNIQUE[level]] for a in orthanc.json("/queries/%s/answers?expand&simplify" % made["ID"])], []
    return ask


def path_of(level, keys):
    """A QIDO-RS search's resource and its other keys (PS3.18 10.6.1.1)."""
    rest = dict(keys)
    path = "/studies"
    if level != "STUDY":
        path += "/%s/series" % rest.pop("StudyInstanceUID")
    if level == "IMAGE":
        path += "/%s/instances" % rest.pop("SeriesInstanceUID")
    return path, rest


def by_orthanc_web(orthanc):
    """QIDO-RS by Orthanc's DICOMweb plugin."""
    def ask(recs, level, keys):
        path, rest = path_of(level, keys)
        ok, rows = orthanc.ask("POST", "/dicom-web/servers/nopacs/qido", {"Uri": path, "Arguments": rest})
        tag = {"STUDY": "0020000D", "SERIES": "0020000E", "IMAGE": "00080018"}[level]
        return ([r[tag]["Value"] for r in rows], []) if ok else ([], [rows])
    return ask


def by_web_client(url, key):
    """QIDO-RS by dicomweb-client."""
    client = DICOMwebClient(url=url, headers={"Authorization": "Bearer " + key})

    def ask(recs, level, keys):
        rest, tag = dict(keys), {"STUDY": "0020000D", "SERIES": "0020000E", "IMAGE": "00080018"}[level]
        if level == "STUDY":
            rows = client.search_for_studies(search_filters=rest)
        elif level == "SERIES":
            rows = client.search_for_series(rest.pop("StudyInstanceUID"), search_filters=rest)
        else:
            rows = client.search_for_instances(rest.pop("StudyInstanceUID"), rest.pop("SeriesInstanceUID"), search_filters=rest)
        return [r[tag]["Value"][0] for r in rows], []
    return ask


def run(ask, paths, labels):
    """Asks every question; returns (how many, [what was answered wrong])."""
    recs, wrong = records(paths, labels), []
    asked = questions(recs)
    for level, keys in asked:
        found, bad = ask(recs, level, keys)
        want = reference(recs, level, keys)
        if sorted(found) != want:
            bad = ["%d rows, the files say %d" % (len(found), len(want)), *bad]
        wrong += ["%s %s: %s" % (level, ",".join(sorted(keys)) or "all", b) for b in bad]
    return len(asked), wrong
