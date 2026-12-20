# SPDX-License-Identifier: Apache-2.0
"""The public files every product is sent, and how what came out of one is
compared with what went in.

Each file becomes a study of its own, of a patient of its own: the same
picture stands in the corpus in several transfer syntaxes under one SOP
Instance UID, which an archive would take for one instance sent again, and an
archive that keeps one set of patient attributes would otherwise be seen to
change a file only because another file of the patient said something else.

pydicom judges: two data sets are equal when every element has the same value
representation and value. When the transfer syntax differs, the pixels are
decoded from both and compared instead of the bytes.
"""

import collections
import os

import numpy
from pydicom import dcmread
from pydicom.data import get_testdata_file
from pydicom.uid import UID, generate_uid

from nopacs_scripts import corpus
from nopacs_scripts.report import Failure

# What each file is called in the results, and where it is: an id of the
# corpus manifest (make fetch-corpus), or a file pydicom itself installs.
SOURCES = [
    ("CT", "ct-small"), ("MR", "mr-small"), ("MR enhanced", "emr"), ("CR, JPEG 2000", "cr"), ("DX", "dx"), ("MG, implicit VR", "mg"),
    ("US, implicit VR", "us-burned"), ("US multi-frame, JPEG baseline", "us-cine"), ("US palette color", "examples_palette.dcm"), ("XA multi-frame", "xa"),
    ("NM", "nm"), ("PET, implicit VR", "pet"), ("ECG waveform", "waveform_ecg.dcm"),
    ("SEG of a CT, implicit VR", "seg"), ("SEG, one bit", "seg-liver"), ("SEG, big endian", "liver_expb_1frame.dcm"),
    ("SR comprehensive", "sr"), ("SR measurements", "sr-rider"), ("SR basic text", "reportsi.dcm"),
    ("Key object selection", "kos"), ("Presentation state", "gsps"), ("PDF, implicit VR", "pdf"),
    ("RT structure set", "rtstruct"), ("RT plan, implicit VR", "rtplan"), ("RT dose, implicit VR", "rtdose"), ("RT dose, RLE", "rtdose_rle.dcm"),
    ("Whole slide", "wsi"), ("Whole slide, JPEG baseline", "wsi-ohif"),
    ("MR, RLE", "mr-rle"), ("MR, JPEG-LS lossless", "mr-jpegls"), ("MR, JPEG 2000 lossless", "mr-j2k"), ("MR, implicit VR", "MR_small_implicit.dcm"),
    ("MR, big endian", "MR_small_bigendian.dcm"), ("CT, JPEG 2000 lossless, Japanese", "J2K_pixelrep_mismatch.dcm"), ("SC, deflated", "image_dfl.dcm"),
    ("SC, JPEG extended", "JPGExtended.dcm"), ("SC, JPEG lossless", "SC_rgb_jpeg_gdcm.dcm"), ("SC, JPEG baseline", "SC_rgb_jpeg_dcmtk.dcm"),
    ("SC, JPEG-LS near-lossless", "SC_rgb_jls_lossy_sample.dcm"), ("SC, HTJ2K lossless", "htj2k-lossless"), ("SC, HTJ2K", "htj2k"),
]

TRAILING_PADDING = 0xFFFCFFFC  # Data Set Trailing Padding holds nothing (PS3.10 7.2)
PIXELS = {0x00280002, 0x00280004, 0x00280006, 0x7FE00001, 0x7FE00002, 0x7FE00010}  # what tells how pixels are stored, and the pixels

File = collections.namedtuple("File", "name path study series sop cls syntax patient")


def source(where):
    """The path of a source: the corpus cache's copy of an id, or the file of
    the installed pydicom, which never downloads one."""
    if not where.endswith(".dcm"):
        return corpus.path(where)
    path = get_testdata_file(where, download=False)
    if not path:
        raise Failure("pydicom does not install %s" % where)
    return path


def prepare(out):
    """Writes every file as a study of its own; returns them as File."""
    os.makedirs(out)
    files = []
    for i, (name, where) in enumerate(SOURCES):
        ds = dcmread(source(where))
        ds.StudyInstanceUID, ds.SeriesInstanceUID = generate_uid(), generate_uid()
        ds.SOPInstanceUID = ds.file_meta.MediaStorageSOPInstanceUID = generate_uid()
        ds.PatientID = "COMPAT-%02d" % i
        if not ds.get("PatientName"):
            ds.PatientName = "Compat^%02d" % i
        path = os.path.join(out, "%02d.dcm" % i)
        ds.save_as(path, enforce_file_format=True)
        files.append(File(name, path, str(ds.StudyInstanceUID), str(ds.SeriesInstanceUID), str(ds.SOPInstanceUID), str(ds.SOPClassUID),
                          str(ds.file_meta.TransferSyntaxUID), ds.PatientID))
    return files


def syntax_name(uid):
    """A transfer syntax by its name in pydicom's dictionary."""
    return UID(uid).name


def plain(element):
    """An element's value as it compares: items of a sequence one by one,
    padding at the end of text and bytes left out (PS3.5 6.2)."""
    if element.VR == "SQ":
        return [{e.tag: (e.VR, plain(e)) for e in item} for item in element.value]
    if isinstance(element.value, bytes):
        return element.value.rstrip(b"\0")
    return element.value


def attributes(a, b, without=()):
    """The attributes two data sets differ in, as "Name" with "added",
    "removed" or "changed" after it."""
    skip = {TRAILING_PADDING, *without}
    one, two = ({e.tag: e for e in ds if e.tag not in skip} for ds in (a, b))
    out = []
    for tag in sorted(set(one) | set(two)):
        e = one.get(tag) or two.get(tag)
        name = e.keyword or str(tag)
        if tag not in two:
            out.append(name + " removed")
        elif tag not in one:
            out.append(name + " added")
        elif one[tag].VR != two[tag].VR:
            out.append("%s VR %s to %s" % (name, one[tag].VR, two[tag].VR))
        elif plain(one[tag]) != plain(two[tag]):
            out.append(name + " changed")
    return out


def same_pixels(a, b):
    """Whether the decoded values of both could be compared, and how they
    differ, "" when they do not."""
    if "PixelData" not in a and "PixelData" not in b:
        return True, ""
    try:
        one, two = a.pixel_array, b.pixel_array
    except Exception as e:  # noqa: BLE001 - a syntax no installed coder decodes is the answer.
        return False, "pixels not decoded: %s" % str(e).splitlines()[0][:120]
    if one.shape == two.shape and numpy.array_equal(one, two):
        return True, ""
    if one.shape != two.shape:
        return False, "pixels of another shape"
    return True, "pixel values differ by at most %d" % int(numpy.abs(one.astype("int64") - two.astype("int64")).max())


def compare(sent, got):
    """What became of a file: ("equal", ""); ("changed", the differences)
    under the transfer syntax it was sent in; or ("converted", the new syntax
    and the differences), its pixels compared as decoded."""
    a, b = dcmread(sent), dcmread(got)
    if a.file_meta.TransferSyntaxUID == b.file_meta.TransferSyntaxUID:
        wrong = attributes(a, b)
        return ("changed", ", ".join(wrong)) if wrong else ("equal", "")
    compared, why = same_pixels(a, b)
    wrong = attributes(a, b, PIXELS if compared else ()) + ([why] if why else [])
    return "converted", ", ".join(["to " + syntax_name(b.file_meta.TransferSyntaxUID)] + wrong)
