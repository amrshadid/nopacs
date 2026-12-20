# SPDX-License-Identifier: Apache-2.0
"""Every difference the check has seen, and its cause. A difference, a refusal
or an answer that is not here fails the check: a new version of a product, or
a change of nopacs, that behaves in another way is looked at by a person before
it is written down.
"""

import re

# The ways, each as (its table, its name there).
IN, OUT, RETRIEVED = "Into nopacs", "Sent by nopacs", "Retrieved from nopacs"
INTO_DCMTK, INTO_PYNETDICOM = (IN, "dcmtk `storescu`, C-STORE"), (IN, "pynetdicom, C-STORE")
INTO_ORTHANC, INTO_DCM4CHEE = (IN, "Orthanc, C-STORE"), (IN, "dcm4chee-arc, C-STORE")
INTO_ORTHANC_WEB, INTO_WEB_CLIENT = (IN, "Orthanc, STOW-RS"), (IN, "dicomweb-client, STOW-RS")
TO_DCMTK, TO_PYNETDICOM = (OUT, "dcmtk `storescp`, C-STORE"), (OUT, "pynetdicom, C-STORE")
TO_ORTHANC, TO_DCM4CHEE = (OUT, "Orthanc, C-STORE"), (OUT, "dcm4chee-arc, C-STORE")
TO_ORTHANC_WEB, TO_DCM4CHEE_WEB = (OUT, "Orthanc, STOW-RS"), (OUT, "dcm4chee-arc, STOW-RS")
MOVESCU, GETSCU = (RETRIEVED, "dcmtk `movescu`, C-MOVE"), (RETRIEVED, "dcmtk `getscu`, C-GET")
PYNETDICOM_MOVE, PYNETDICOM_GET = (RETRIEVED, "pynetdicom, C-MOVE"), (RETRIEVED, "pynetdicom, C-GET")
ORTHANC_MOVE, ORTHANC_GET = (RETRIEVED, "Orthanc, C-MOVE"), (RETRIEVED, "Orthanc, C-GET")
ORTHANC_WADO, WEB_CLIENT_WADO = (RETRIEVED, "Orthanc, WADO-RS"), (RETRIEVED, "dicomweb-client, WADO-RS")

BY_DCMTK = {INTO_DCMTK, INTO_ORTHANC, TO_ORTHANC, ORTHANC_MOVE, ORTHANC_GET}
DCMTK_RETRIEVES = {MOVESCU, GETSCU}

# (the ways, "refused", "changed" or "converted", the difference as a pattern,
# its cause). The causes are numbered on the page in this order.
DIFFERENCES = [
    (BY_DCMTK, "changed", r"PixelData VR OW to OB",
     "dcmtk, and Orthanc, which sends and receives with dcmtk, write compressed Pixel Data as OB, which PS3.5 A.4 asks for; these files hold it as OW. The bytes of the "
     "pixels are the same, and nopacs keeps and sends what it is given"),
    ({INTO_DCMTK}, "refused", r"not sent: dcmtk proposes no such transfer syntax",
     "`storescu` has no option to propose High-Throughput JPEG 2000, so the two files are not sent"),
    ({INTO_DCM4CHEE}, "refused", r"not sent: dcm4chee-arc does not hold it",
     "dcm4chee-arc as delivered does not accept big endian or deflated files, nor an RT dose in RLE, so it has none of these four to send"),
    ({INTO_DCM4CHEE}, "changed", r"IssuerOfPatientID added",
     "dcm4chee-arc adds the Issuer of Patient ID it made for a patient that came without one to what it sends; nopacs archives it as it came"),
    ({INTO_DCM4CHEE}, "changed", r"ReferringPhysicianName changed",
     "dcm4chee-arc writes the name of one file without the line feed at its end"),
    ({TO_DCM4CHEE}, "converted", r"to Explicit VR Little Endian",
     "nopacs converts what the peer does not accept to a transfer syntax it does accept, without loss: the four files dcm4chee-arc does not take as they are"),
    (DCMTK_RETRIEVES, "converted", r"to Explicit VR Little Endian",
     "`movescu` and `getscu` propose uncompressed transfer syntaxes only unless told otherwise, so nopacs decodes the file for them"),
    (DCMTK_RETRIEVES | {TO_DCM4CHEE}, "converted", r"SpecificCharacterSet changed",
     "A converted copy is written in UTF-8 (`ISO_IR 192`); its text reads the same"),
    (DCMTK_RETRIEVES, "converted", r"pixel values differ by at most [123]",
     "A lossy image is decoded by nopacs on one side and by pydicom's decoders on the other, whose rounding differs by 1, or by up to 3 where the color is converted too"),
    (DCMTK_RETRIEVES, "converted", r"LossyImageCompression(Method)? added",
     "A decoded copy of a lossy image says that it was compressed with loss (PS3.3 C.7.6.1.1.5), which the file did not"),
    ({ORTHANC_GET}, "refused", r"C-GET status A900H",
     "Orthanc sends the Accession Number in the identifier of a C-GET. An identifier of a retrieve holds unique keys only (PS3.4 C.4.3.1.3), and nopacs refuses the others with "
     "`A900`. Orthanc's C-MOVE sends none and works: set the modality's `RetrieveMethod` to `C-MOVE`"),
]

# What each archive answers for, by question: nopacs, dcm4chee-arc.
COMMITMENTS = {
    "two instances it holds": ("2 committed, 0 failed", "2 committed, 0 failed"),
    "an instance it does not hold": ("1 committed, 1 failed (0112H)", "1 committed, 1 failed (0112H)"),
    "an instance named with another SOP class": ("1 committed, 1 failed (0119H)", "1 committed, 1 failed (0119H)"),
}
REQUESTED = {"Orthanc": "success, 1 committed, 0 failed", "dcm4chee-arc": "completed, 1 requested, 0 failed"}
AGAIN = "0000H, hidden, held in quarantine (was_rejected)"
REJECTIONS = {
    "113001, Rejected for Quality Reasons": ("0000H, hidden", "0000H, hidden"),
    "113001, the instance sent again": (AGAIN, "0000H, hidden"),
    "113037, Rejected for Patient Safety Reasons": ("0000H, hidden", "0000H, hidden"),
    "113037, the instance sent again": (AGAIN, "A771H, hidden"),
    "113038, Incorrect Modality Worklist Entry": ("0000H, hidden", "0000H, hidden"),
    "113038, the instance sent again": (AGAIN, "A771H, hidden"),
    "113039, Data Retention Policy Expired": ("0000H, hidden", "0000H, hidden"),
    "113039, the instance sent again": (AGAIN, "0000H, shown"),
    "131360, Rejection Withdrawn": ("0000H, shown", "0000H, hidden"),
}


def causes(way, kind, what):
    """The numbers of the causes of an outcome, and the parts of it that have
    none."""
    numbers, unknown = set(), []
    for part in what.split(", ") if kind != "refused" else [what]:
        found = {i for i, (ways, k, pattern, _) in enumerate(DIFFERENCES, 1) if way in ways and k == kind and re.fullmatch(pattern, part)}
        numbers |= found
        if not found:
            unknown.append(part)
    return numbers, unknown
