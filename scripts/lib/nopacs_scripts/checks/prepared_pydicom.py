# SPDX-License-Identifier: Apache-2.0
"""Write a synthetic file of a prepared study with pydicom, and read what the
archive holds of it.

  prepared-pydicom.py write <Study Instance UID> <file>

    Writes a small synthetic MR image of the study, every value of it made
    here, as an application would that was given the study's UID before it had
    a file.

  prepared-pydicom.py check <file written> <file archived>

    pydicom reads both. The archived file's Study, Series and SOP Instance
    UIDs, its transfer syntax, every element and its pixel data must be those
    written: a study prepared for a UID is archived under that UID, and the
    labels given are in the archive's paths, never in the file.

Exit status 0 when all of it holds; the differences are printed otherwise.
"""

import pydicom
from pydicom.dataset import Dataset, FileMetaDataset
from pydicom.uid import ExplicitVRLittleEndian, MRImageStorage, generate_uid


def write(study_uid, path):
    """Writes the synthetic image of the study to path."""
    meta = FileMetaDataset()
    meta.MediaStorageSOPClassUID = MRImageStorage
    meta.MediaStorageSOPInstanceUID = generate_uid(prefix="2.25.")
    meta.TransferSyntaxUID = ExplicitVRLittleEndian
    ds = Dataset()
    ds.file_meta = meta
    ds.SOPClassUID = MRImageStorage
    ds.SOPInstanceUID = meta.MediaStorageSOPInstanceUID
    ds.StudyInstanceUID = study_uid
    ds.SeriesInstanceUID = generate_uid(prefix="2.25.")
    ds.PatientID = "SYNTHETIC-1"
    ds.PatientName = "Synthetic^One"
    ds.StudyDate = "20250101"
    ds.Modality = "MR"
    ds.SeriesNumber = 1
    ds.InstanceNumber = 1
    ds.Rows = ds.Columns = 16
    ds.SamplesPerPixel = 1
    ds.PhotometricInterpretation = "MONOCHROME2"
    ds.BitsAllocated = ds.BitsStored = 16
    ds.HighBit = 15
    ds.PixelRepresentation = 0
    ds.PixelData = b"".join((i * 7).to_bytes(2, "little") for i in range(256))
    ds.save_as(path, enforce_file_format=True)


def check(written, archived):
    """The differences between the two files, an empty list when they agree."""
    a, b = pydicom.dcmread(written), pydicom.dcmread(archived)
    problems = [
        f"{what} differs"
        for what, x, y in (
            ("Study Instance UID", a.StudyInstanceUID, b.StudyInstanceUID),
            ("Series Instance UID", a.SeriesInstanceUID, b.SeriesInstanceUID),
            ("SOP Instance UID", a.SOPInstanceUID, b.SOPInstanceUID),
            ("the transfer syntax", a.file_meta.TransferSyntaxUID, b.file_meta.TransferSyntaxUID),
            ("Pixel Data", a.PixelData, b.PixelData),
        )
        if x != y
    ]
    if a != b:
        problems.append("the data sets differ")
    return problems


def main(args):
    if len(args) != 3 or args[0] not in ("write", "check"):
        print(__doc__)
        return 2
    if args[0] == "write":
        write(args[1], args[2])
        return 0
    problems = check(args[1], args[2])
    for p in problems:
        print("DIFFERS " + p)
    print(f"prepared study's file: {len(problems)} differences (pydicom {pydicom.__version__})")
    return 1 if problems else 0
