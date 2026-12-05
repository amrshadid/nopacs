# SPDX-License-Identifier: Apache-2.0
"""DICOMweb answers as the proof of kinds of imaging reads them: multipart
bodies cut into parts, DICOM JSON compared with pydicom's, the frames
pydicom says a file holds, and the study and series a stored file is found
under. Plain functions; they judge with pydicom and the standard library
alone and import none of NoPACs' code.
"""

import re

from pydicom.encaps import generate_frames

BINARY_VRS = ("OB", "OW", "OD", "OF", "OL", "OV", "UN")
# Elements a DICOMweb answer carries that the file does not: the instance
# availability and the retrieve URL (PS3.18 Table 10.6.3-3).
SERVER_ONLY = {"00080056", "00081190", "00080054"}


def multipart(body, content_type):
    """The parts of a multipart/related body: [(header text, bytes)]."""
    m = re.search(r'boundary="?([^";\s]+)"?', content_type or "")
    if not m:
        return []
    boundary = ("--" + m.group(1)).encode()
    parts = []
    for chunk in body.split(boundary)[1:]:
        if chunk.startswith(b"--"):
            break
        head, _, data = chunk.partition(b"\r\n\r\n")
        if data.endswith(b"\r\n"):
            data = data[:-2]
        parts.append((head.decode("latin-1"), data))
    return parts


def json_of(ds):
    """pydicom's DICOM JSON of a data set, bulk data left to its element."""
    return ds.to_json_dict(bulk_data_threshold=1 << 40)


def _norm(v):
    """A DICOM JSON value as comparable text or number: numbers as floats
    (a decimal string and a number are the same value), the rest as given."""
    if isinstance(v, dict):
        return {k: _norm(x) for k, x in v.items()}
    if isinstance(v, bool):
        return v
    if isinstance(v, (int, float)):
        return float(v)
    if isinstance(v, str):
        try:
            return float(v)
        except ValueError:
            return v
    return v


def _ds_items(items):
    """Items of a sequence in DICOM JSON as normalized, sorted-key dicts."""
    return [meta_dict(i) for i in items]


def meta_dict(obj):
    """A DICOM JSON object without bulk data and group length elements,
    its values normalized, sequences compared item by item."""
    out = {}
    for tag, el in obj.items():
        if tag.endswith("0000") or tag.startswith("0002") or tag == "FFFCFFFC":
            continue
        vr = el.get("vr")
        if vr in BINARY_VRS:
            out[tag] = ("bulk", vr)
        elif vr == "SQ":
            out[tag] = ("SQ", _ds_items(el.get("Value", [])))
        else:
            out[tag] = (vr, [_norm(v) for v in el.get("Value", [])])
    return out


def metadata_differences(served, ds):
    """What differs between a served metadata object and pydicom's reading
    of the stored file: tags the file has and the answer lacks, tags the
    answer adds beyond the retrieve URL and availability, and values that
    differ. Returns a list of sentences."""
    a, b = meta_dict(served), meta_dict(json_of(ds))
    b.pop("7FE00010", None)
    a.pop("7FE00010", None)
    out = []
    for tag in sorted(set(a) | set(b)):
        if tag in SERVER_ONLY and tag not in b:
            continue
        if tag == "00080005" and a.get(tag) == ("CS", ["ISO_IR 192"]) and tag in b:
            # DICOM JSON is UTF-8 whatever the file's character set (PS3.18
            # F.2.1.1), so the answer says so; the values are compared.
            continue
        if tag not in a:
            out.append("%s is in the file, not in the answer" % tag)
        elif tag not in b:
            out.append("%s is in the answer, not in the file" % tag)
        elif a[tag] != b[tag]:
            out.append("%s differs: answer %s, pydicom %s" % (tag, str(a[tag])[:120], str(b[tag])[:120]))
    return out


def native_frames(ds):
    """The frames of a file whose pixel data is not encapsulated, cut as
    bytes, or None when they are not whole bytes or the layout is not one
    this cuts (YBR_FULL_422)."""
    n = int(ds.get("NumberOfFrames", 1) or 1)
    bits = int(ds.BitsAllocated) * int(ds.SamplesPerPixel) * int(ds.Rows) * int(ds.Columns)
    if ds.get("PhotometricInterpretation") == "YBR_FULL_422" or bits % 8 or "PixelData" not in ds:
        return None
    size = bits // 8
    data = bytes(ds.PixelData)
    if len(data) < size * n:
        return None
    return [data[i * size:(i + 1) * size] for i in range(n)]


def stored_frames(ds):
    """The frames as stored of a file with pixel data: each fragment run
    joined for encapsulated data, a slice for native data; None when pydicom
    cannot divide them."""
    if "PixelData" not in ds:
        return None
    n = int(ds.get("NumberOfFrames", 1) or 1)
    if ds.file_meta.get("TransferSyntaxUID") is not None and ds.file_meta.TransferSyntaxUID.is_encapsulated:
        try:
            return list(generate_frames(ds.PixelData, number_of_frames=n))
        except ValueError:
            return None
    return native_frames(ds)


def qido_value(item, tag):
    """The first value of an element of a QIDO answer item, or None."""
    v = (item.get(tag) or {}).get("Value")
    return v[0] if v else None


def instance_url(study, series, sop):
    """The WADO-RS path of an instance in a tenant's DICOMweb root."""
    return "/studies/%s/series/%s/instances/%s" % (study, series, sop)
