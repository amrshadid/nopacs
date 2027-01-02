# SPDX-License-Identifier: Apache-2.0
"""The files the proof of kinds of imaging needs that no public source has,
built from the fetched ones into the cache's built/ directory.

  video-h264.dcm, video-hevc.dcm  ffmpeg's test pattern (320x240, 50 frames) wrapped by
                                  pydicom as Video Photographic Image Storage
  wsi-label.dcm                   the tiled volume as a slide's LABEL image
  wsi-concat-1.dcm, -2.dcm        the CC0 whole slide level 13_0 split into two
                                  instances of one concatenation (PS3.3 C.7.6.16.2.2.4)
  kos-interest.dcm                a Key Object Selection "Of Interest" over the CT series
  kos-reject-*.dcm                one Key Object Selection per rejection title
  gsps-text.dcm                   a Grayscale Softcopy Presentation State with a text
                                  annotation holding a planted name
  pet-planted.dcm, sr-planted.dcm the public PET and report with a planted word in a
                                  value a profile may keep, for the text-list holds
  sr-beside.dcm, sr-untyped.dcm, sr-table.dcm, sr-references.dcm
                                  reports with a name typed beside an item's own
                                  value and in a table's cell, and with items by
                                  reference (nopacs_scripts.srbuild)

UIDs are derived from names, so two builds name the same objects alike. The
video files are checked by properties (syntax, frames, size, ffprobe decoding
all frames), not by checksum: ffmpeg's bytes vary with its version. Plain
functions; build_all returns the lines to print.
"""

import hashlib
import os
import subprocess
import tempfile

from nopacs_scripts import corpus, srbuild
from nopacs_scripts.report import Failure

ROOT_UID = "2.25."
PLANTED_WORD = "Zorbulax"  # the word the text-list holds look for
PLANTED_NAME = "Quillfeather^Planterra"
VIDEO_FRAMES, VIDEO_SIZE = 50, (240, 320)
VIDEO_SYNTAXES = {"h264": "1.2.840.10008.1.2.4.102", "hevc": "1.2.840.10008.1.2.4.107"}
VIDEO_PHOTOGRAPHIC = "1.2.840.10008.5.1.4.1.1.77.1.4.1"
REJECTION_TITLES = [("113001", "Rejected for Quality Reasons"), ("113037", "Rejected for Patient Safety Reasons"),
                    ("113038", "Incorrect Modality Worklist Entry"), ("113039", "Data Retention Policy Expired")]


def uid(name):
    """A UID derived from a name, in the 2.25 root (a UUID's 128 bits as a
    decimal number), the same on every build."""
    return ROOT_UID + str(int.from_bytes(hashlib.sha256(("nopacs-kinds|" + name).encode()).digest()[:16], "big"))


def _out(cache, name):
    p = corpus.built_path(name, cache)
    os.makedirs(os.path.dirname(p), exist_ok=True)
    return p


def _stream(ffmpeg, codec):
    """ffmpeg's elementary stream of the test pattern in the codec ("h264"
    or "hevc"): 50 frames of 320x240 at 25 per second, yuv420p."""
    lib, extra = ("libx264", ["-profile:v", "high", "-level", "4.1"]) if codec == "h264" else ("libx265", ["-profile:v", "main"])
    with tempfile.TemporaryDirectory() as d:
        out = os.path.join(d, "a." + codec)
        cmd = [ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=25", "-frames:v", str(VIDEO_FRAMES), "-c:v", lib, *extra,
               "-pix_fmt", "yuv420p", "-f", codec, out]
        p = subprocess.run(cmd, capture_output=True, text=True, timeout=300)
        if p.returncode != 0:
            raise Failure("ffmpeg could not make the %s stream: %s" % (codec, p.stderr.strip()[-300:]))
        with open(out, "rb") as f:
            return f.read()


def build_video(cache, ffmpeg, codec):
    """Wraps the codec's stream as Video Photographic Image Storage, the
    whole stream in one fragment with an empty Basic Offset Table (PS3.5
    8.2.8 and A.4.5), and returns the file's path."""
    from pydicom.dataset import Dataset, FileMetaDataset
    from pydicom.encaps import encapsulate
    data = _stream(ffmpeg, codec)
    ds = Dataset()
    ds.SOPClassUID = VIDEO_PHOTOGRAPHIC
    ds.SOPInstanceUID = uid("video-" + codec + "-instance")
    ds.StudyInstanceUID = uid("video-" + codec + "-study")
    ds.SeriesInstanceUID = uid("video-" + codec + "-series")
    ds.Modality = "XC"
    ds.PatientName, ds.PatientID = "Video^Proof", "VIDEO-" + codec.upper()
    ds.StudyDate = ds.ContentDate = ds.SeriesDate = "20240102"
    ds.StudyTime = ds.ContentTime = ds.SeriesTime = "101500"
    ds.InstanceNumber, ds.SeriesNumber = 1, 1
    ds.BurnedInAnnotation = "NO"
    ds.SamplesPerPixel = 3
    ds.PhotometricInterpretation = "YBR_PARTIAL_420"
    ds.PlanarConfiguration = 0
    ds.Rows, ds.Columns = VIDEO_SIZE
    ds.BitsAllocated = ds.BitsStored = 8
    ds.HighBit = 7
    ds.PixelRepresentation = 0
    ds.NumberOfFrames = VIDEO_FRAMES
    ds.FrameTime = 40.0
    ds.CineRate = 25
    ds.FrameIncrementPointer = (0x0018, 0x1063)
    ds.LossyImageCompression = "01"
    ds.PixelData = encapsulate([data], has_bot=False)
    ds["PixelData"].is_undefined_length = True
    fm = FileMetaDataset()
    fm.MediaStorageSOPClassUID, fm.MediaStorageSOPInstanceUID = ds.SOPClassUID, ds.SOPInstanceUID
    fm.TransferSyntaxUID = VIDEO_SYNTAXES[codec]
    ds.file_meta = fm
    ds.is_little_endian, ds.is_implicit_VR = True, False
    path = _out(cache, "video-%s.dcm" % codec)
    ds.save_as(path, enforce_file_format=True)
    return path


def probe_video(ffprobe, path):
    """How ffprobe sees the stream taken out of a video file: (codec,
    frames decoded, width, height), reading it with pydicom first. The
    proof's own check of a video file, and of one nopacs sends."""
    from pydicom import dcmread
    from pydicom.encaps import generate_fragments
    ds = dcmread(path)
    stream = b"".join(generate_fragments(ds.PixelData))
    with tempfile.TemporaryDirectory() as d:
        raw = os.path.join(d, "s.bin")
        with open(raw, "wb") as f:
            f.write(stream)
        p = subprocess.run([ffprobe, "-v", "error", "-count_frames", "-select_streams", "v:0", "-show_entries",
                            "stream=codec_name,width,height,nb_read_frames", "-of", "csv=p=0", raw], capture_output=True, text=True, timeout=120)
    if p.returncode != 0 or not p.stdout.strip():
        raise Failure("ffprobe could not read the stream of %s: %s" % (path, p.stderr.strip()[-200:]))
    codec, w, h, n = p.stdout.strip().split(",")[:4]
    return codec, int(n), int(w), int(h)


def build_wsi_concatenation(cache):
    """Splits the CC0 whole slide image level into two instances of one
    concatenation: the same Concatenation UID and source UID, In-
    concatenation Number 1 and 2 of 2, Concatenation Frame Offset Number 0
    and 2, each with half of the frames and of the per-frame functional
    groups. Returns the two paths."""
    from pydicom import dcmread
    from pydicom.encaps import encapsulate, generate_pixel_data_frame
    from pydicom.sequence import Sequence
    src = dcmread(corpus.path("wsi-nema"))
    n = int(src.NumberOfFrames)
    frames = list(generate_pixel_data_frame(src.PixelData, n))
    per = list(src.PerFrameFunctionalGroupsSequence)
    half = n // 2
    cat_uid, source = uid("wsi-concatenation"), str(src.SOPInstanceUID)
    study, series = uid("wsi-concatenation-study"), uid("wsi-concatenation-series")
    paths = []
    for part, (a, b) in enumerate(((0, half), (half, n)), 1):
        ds = dcmread(corpus.path("wsi-nema"))
        ds.StudyInstanceUID, ds.SeriesInstanceUID = study, series
        ds.SOPInstanceUID = uid("wsi-concatenation-part-%d" % part)
        ds.file_meta.MediaStorageSOPInstanceUID = ds.SOPInstanceUID
        ds.ConcatenationUID = cat_uid
        ds.SOPInstanceUIDOfConcatenationSource = source
        ds.InConcatenationNumber = part
        ds.InConcatenationTotalNumber = 2
        ds.ConcatenationFrameOffsetNumber = a
        ds.NumberOfFrames = b - a
        ds.PerFrameFunctionalGroupsSequence = Sequence(per[a:b])
        ds.PixelData = encapsulate(frames[a:b])
        ds["PixelData"].is_undefined_length = True
        path = _out(cache, "wsi-concat-%d.dcm" % part)
        ds.save_as(path, write_like_original=False)
        paths.append(path)
    return paths


def build_wsi_label(cache):
    """The tiled volume with its image type changed to a LABEL image and
    Specimen Label in Image set, as a scanner writes the picture of a
    slide's label: a whole slide image at risk of burned-in text."""
    from pydicom import dcmread
    ds = dcmread(corpus.path("wsi", cache))
    ds.ImageType = ["DERIVED", "PRIMARY", "LABEL", "NONE"]
    ds.SpecimenLabelInImage = "YES"
    ds.SOPInstanceUID = uid("wsi-label-instance")
    ds.SeriesInstanceUID = uid("wsi-label-series")
    ds.file_meta.MediaStorageSOPInstanceUID = ds.SOPInstanceUID
    path = _out(cache, "wsi-label.dcm")
    ds.save_as(path, write_like_original=False)
    return path


def _ct_series(cache):
    from pydicom import dcmread
    return [dcmread(corpus.path("ct2-" + n, cache)) for n in ("17106", "17136", "17166", "17196")]


def build_key_objects(cache):
    """A Key Object Selection "Of Interest" over the four CT slices, and one
    per rejection title (PS3.16 CID 7010), written as highdicom writes them
    with UIDs made from names. Returns the paths."""
    from highdicom.ko import KeyObjectSelection, KeyObjectSelectionDocument
    from highdicom.sr import CodedConcept
    cts = _ct_series(cache)
    titles = [("interest", CodedConcept("113000", "DCM", "Of Interest"))]
    titles += [("reject-" + code, CodedConcept(code, "DCM", meaning)) for code, meaning in REJECTION_TITLES]
    paths = []
    for name, title in titles:
        doc = KeyObjectSelectionDocument(
            evidence=cts, content=KeyObjectSelection(document_title=title, referenced_objects=cts[:3], description="proof %s" % name),
            series_instance_uid=uid("kos-series-" + name), series_number=90, sop_instance_uid=uid("kos-instance-" + name), instance_number=1,
            manufacturer="Proof")
        path = _out(cache, "kos-%s.dcm" % name)
        doc.save_as(path, little_endian=True, implicit_vr=False)
        paths.append(path)
    return paths


def build_presentation_state(cache):
    """A Grayscale Softcopy Presentation State over the CT slices with a
    text annotation holding a planted person's name. Returns its path."""
    from highdicom.pr import GraphicAnnotation, GraphicLayer, GrayscaleSoftcopyPresentationState, TextObject
    cts = _ct_series(cache)
    layer = GraphicLayer("LAYER1", 1)
    text = TextObject("Seen by %s" % PLANTED_NAME.replace("^", " "), "PIXEL", bounding_box=(2, 2, 14, 8))
    ann = GraphicAnnotation(referenced_images=cts[:1], graphic_layer=layer, text_objects=[text])
    ps = GrayscaleSoftcopyPresentationState(
        referenced_images=cts, series_instance_uid=uid("gsps-series"), series_number=91, sop_instance_uid=uid("gsps-instance"), instance_number=1,
        manufacturer="Proof", manufacturer_model_name="Proof", software_versions="1", device_serial_number="1", content_label="PLANTED",
        graphic_annotations=[ann], graphic_layers=[layer])
    path = _out(cache, "gsps-text.dcm")
    ps.save_as(path, little_endian=True, implicit_vr=False)
    return path


def _plant_text(ds):
    """Sets the planted word in the first TEXT content item under ds, at
    any depth; returns whether there was one."""
    for el in ds:
        if el.VR != "SQ":
            continue
        for item in el.value:
            if item.get("ValueType") == "TEXT":
                item.TextValue = "A finding that %s confirmed." % PLANTED_WORD
                return True
            if _plant_text(item):
                return True
    return False


def build_planted(cache):
    """The public PET and the public report with the planted word set where
    a profile that keeps the element would carry it: the PET's Protocol
    Name, a TEXT content item of the report. Returns the two paths."""
    from pydicom import dcmread
    pet = dcmread(corpus.path("pet", cache))
    pet.ProtocolName = "whole body %s" % PLANTED_WORD
    p1 = _out(cache, "pet-planted.dcm")
    pet.save_as(p1, write_like_original=False)
    sr = dcmread(corpus.path("sr", cache))
    if not _plant_text(sr):
        raise Failure("the public report has no TEXT item to plant the word in")
    p2 = _out(cache, "sr-planted.dcm")
    sr.save_as(p2, write_like_original=False)
    return [p1, p2]


def build_reports(cache):
    """The reports of nopacs_scripts.srbuild. Returns their paths."""
    return srbuild.build(lambda name: _out(cache, name), uid)


def build_all(cache, ffmpeg="ffmpeg"):
    """Builds every generated file that can be built here; returns the lines
    to print. A video file whose coder ffmpeg lacks is not built, and the
    line says so."""
    lines = []
    for codec in ("h264", "hevc"):
        try:
            lines.append("built %s" % build_video(cache, ffmpeg, codec))
        except (Failure, OSError) as err:
            lines.append("NOT built video-%s.dcm: %s" % (codec, getattr(err, "message", err)))
    for fn in (build_wsi_concatenation, build_wsi_label, build_key_objects, build_presentation_state, build_planted, build_reports):
        out = fn(cache)
        for p in (out if isinstance(out, list) else [out]):
            lines.append("built %s" % p)
    return lines
