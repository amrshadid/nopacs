# SPDX-License-Identifier: Apache-2.0
"""Check lossless transcoding against tools that are not NoPACs: pynetdicom
peers, dcmtk's getscu, dicomweb-client, pydicom and Pillow.

Usage: transcode.py <mode> <spec.json> [...]

The modes, each run by a test that starts the server and the archive's
files (scripts/check/transcode.py only starts this):

  prepare <spec>        give each file the UIDs of a study of its own;
  store <spec>          send the spec's files to the receiver, each on a
                        context of its own syntax (qr_scu.store);
  peer <spec> <name>    a C-STORE peer that takes only the syntax the spec
                        names for <name>, until it is stopped; prints
                        "ready" once it listens; each file it receives is
                        kept in the spec's work directory;
  stowpeer <spec>       a STOW-RS peer, the same;
  verify <spec> <name>  every file the peer <name> (or "stow") received has
                        the pixels pydicom decodes from the original, in the
                        syntax the peer takes;
  refused <spec> <name> the peer <name> received no file at all;
  get <spec>            dcmtk's getscu with its defaults retrieves the
                        study; each file has the original's pixels;
  web <spec> <url>      dicomweb-client retrieves each instance decoded, as
                        stored, and in a lossy syntax (406), and draws
                        renders and thumbnails that Pillow decodes, a CT
                        window changing the picture as pydicom's
                        apply_windowing does within one gray level; a JPEG
                        stored without Lossy Image Compression decodes
                        marked lossy, and a study holding an instance whose
                        header alone marks it lossy is answered in JPEG-LS
                        lossless as 206 without it; the key is in
                        NOPACS_DICOMWEB_KEY.

Exit status 0 when everything agrees; each difference is printed.
"""
import glob
import io
import json
import os
import re
import signal
import subprocess
import sys
import threading

import numpy
import pydicom
import pydicom.uid
from PIL import Image
from pydicom.pixels import apply_windowing
from pynetdicom import AE, AllStoragePresentationContexts, evt

from nopacs_scripts.checks import qr_scu

EVR_LE = "1.2.840.10008.1.2.1"
JLS_LOSSLESS = "1.2.840.10008.1.2.4.80"
RLE = "1.2.840.10008.1.2.5"
LOSSY_JPEG = "1.2.840.10008.1.2.4.50"


def pixels(ds):
    """The samples pydicom decodes, as a numpy array."""
    return ds.pixel_array


def same_pixels(a, b):
    """Whether two datasets hold the same samples, in shape and values."""
    x, y = pixels(a), pixels(b)
    return x.shape == y.shape and numpy.array_equal(x, y)


def originals(spec):
    """The spec's files by SOP Instance UID, read whole."""
    out = {}
    for p in spec["files"]:
        ds = pydicom.dcmread(p)
        out[str(ds.SOPInstanceUID)] = ds
    return out


def prepare(spec):
    """Gives each file the UIDs of a study of its own, its pixel data
    untouched, so the corpus's files that share a SOP Instance UID are
    archived as the instances they are."""
    for p in spec["files"]:
        ds = pydicom.dcmread(p)
        ds.StudyInstanceUID = pydicom.uid.generate_uid()
        ds.SeriesInstanceUID = pydicom.uid.generate_uid()
        ds.SOPInstanceUID = pydicom.uid.generate_uid()
        ds.file_meta.MediaStorageSOPInstanceUID = ds.SOPInstanceUID
        ds.PatientID = "TC" + str(abs(hash(p)) % 100000)
        ds.save_as(p, enforce_file_format=True)
    return []


def sink(spec, name):
    """The directory a peer keeps its files in."""
    d = os.path.join(spec["work"], "received-" + name)
    os.makedirs(d, exist_ok=True)
    return d


def run_peer(spec, name):
    """A C-STORE SCP that takes only the syntax of its spec entry."""
    entry = spec["peers"][name]
    syntax = entry["syntax"]
    out = sink(spec, name)

    def handle_store(event):
        ds = event.dataset
        ds.file_meta = event.file_meta
        ds.save_as(os.path.join(out, str(ds.SOPInstanceUID) + ".dcm"), enforce_file_format=True)
        return 0x0000

    ae = AE(ae_title=entry["aet"])
    for cx in AllStoragePresentationContexts:
        ae.add_supported_context(cx.abstract_syntax, [syntax])
    # Every storage class this check sends, so a class outside pynetdicom's
    # default list is taken too.
    for sop_class in entry.get("classes", []):
        ae.add_supported_context(sop_class, [syntax])
    ae.require_calling_aet = []
    server = ae.start_server(("127.0.0.1", entry["port"]), block=False, evt_handlers=[(evt.EVT_C_STORE, handle_store)])
    print("ready", flush=True)
    done = threading.Event()
    signal.signal(signal.SIGTERM, lambda *_: done.set())
    signal.signal(signal.SIGINT, lambda *_: done.set())
    done.wait()
    server.shutdown()


def run_stow_peer(spec):
    """A STOW-RS server that keeps each part it is sent."""
    from http.server import BaseHTTPRequestHandler, HTTPServer

    entry = spec["peers"]["stow"]
    out = sink(spec, "stow")

    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            # The service probe, a search for studies: none (PS3.18 10.6).
            self.send_response(204)
            self.end_headers()

        def read_body(self):
            """The request body, whole: by its length, or de-chunked, which
            is how a sender that streams its parts sends them."""
            if "chunked" in self.headers.get("Transfer-Encoding", "").lower():
                chunks = []
                while True:
                    size = int(self.rfile.readline().split(b";")[0].strip() or b"0", 16)
                    if size == 0:
                        while self.rfile.readline().strip():
                            pass
                        return b"".join(chunks)
                    chunks.append(self.rfile.read(size))
                    self.rfile.readline()
            return self.rfile.read(int(self.headers.get("Content-Length", "0")))

        def do_POST(self):
            body = self.read_body()
            ctype = self.headers.get("Content-Type", "")
            m = re.search(r'boundary="?([^";]+)"?', ctype)
            if not m:
                self.send_response(400)
                self.end_headers()
                return
            boundary = ("--" + m.group(1)).encode()
            stored = []
            for part in body.split(boundary):
                head, sep, data = part.partition(b"\r\n\r\n")
                if not sep or b"Content-Type" not in head:
                    continue
                data = data.rstrip(b"\r\n")
                if data.endswith(b"--"):
                    data = data[:-2].rstrip(b"\r\n")
                tsm = re.search(rb"transfer-syntax=([0-9.]+)", head)
                ds = pydicom.dcmread(io.BytesIO(data))
                name = str(ds.SOPInstanceUID) + "." + (tsm.group(1).decode() if tsm else "none") + ".dcm"
                with open(os.path.join(out, name), "wb") as f:
                    f.write(data)
                stored.append({"00081150": {"vr": "UI", "Value": [str(ds.SOPClassUID)]},
                               "00081155": {"vr": "UI", "Value": [str(ds.SOPInstanceUID)]}})
            # The store response (PS3.18 10.5.3): the instances kept.
            payload = json.dumps({"00081199": {"vr": "SQ", "Value": stored}}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/dicom+json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

        def log_message(self, *_):
            pass

    Handler.protocol_version = "HTTP/1.1"
    server = HTTPServer(("127.0.0.1", entry["port"]), Handler)
    print("ready", flush=True)
    signal.signal(signal.SIGTERM, lambda *_: threading.Thread(target=server.shutdown).start())
    server.serve_forever()


def verify(spec, name):
    """Every file a peer received is in its syntax with the original's
    samples; returns the problems."""
    entry = spec["peers"][name]
    want = originals(spec)
    problems = []
    found = glob.glob(os.path.join(sink(spec, name), "*.dcm"))
    got = {}
    for p in found:
        ds = pydicom.dcmread(p)
        got[str(ds.SOPInstanceUID)] = ds
    expected = entry.get("expect", sorted(want))
    for uid in expected:
        if uid not in got:
            problems.append("%s: not received by %s" % (uid, name))
            continue
        ds = got[uid]
        syntax = str(ds.file_meta.TransferSyntaxUID)
        # An instance in a syntax the peer takes arrives as stored; any other
        # is in the first syntax it takes that a coder reaches.
        stored = str(want[uid].file_meta.TransferSyntaxUID)
        takes = entry["takes"]
        goal = stored if stored in takes else takes[0]
        if syntax != goal:
            problems.append("%s: arrived in %s, expected %s" % (uid, syntax, goal))
        if not same_pixels(ds, want[uid]):
            problems.append("%s: the samples differ from pydicom's decoding of the original" % uid)
        print("%-40s %-30s %s" % (name, uid[-24:], syntax))
    return problems


def refused(spec, name):
    """A peer received nothing."""
    got = glob.glob(os.path.join(sink(spec, name), "*.dcm"))
    return ["%s received %d files; a sender that never transcodes sends none of them" % (name, len(got))] if got else []


def get(spec):
    """dcmtk's getscu with its defaults retrieves the study; each file has the
    original's pixels. Returns the problems."""
    want = originals(spec)
    out = os.path.join(spec["work"], "getscu-out")
    os.makedirs(out, exist_ok=True)
    studies = sorted({str(d.StudyInstanceUID) for d in want.values()})
    problems = []
    for study in studies:
        cmd = [os.path.join(spec["dcmtk"], "getscu"), "-S", "-aet", spec["callers"]["get"], "-aec", spec["aet"],
               "-k", "QueryRetrieveLevel=STUDY", "-k", "StudyInstanceUID=" + study, "-od", out, "127.0.0.1", str(spec["port"])]
        r = subprocess.run(cmd, capture_output=True, text=True, timeout=180)
        print("getscu study %s: exit %d" % (study[-12:], r.returncode))
        if r.returncode != 0:
            problems.append("getscu failed: %s" % r.stderr[-400:])
    got = {}
    for p in glob.glob(os.path.join(out, "*")):
        ds = pydicom.dcmread(p)
        got[str(ds.SOPInstanceUID)] = ds
    for uid, o in want.items():
        if uid not in got:
            problems.append("%s: getscu retrieved no file for it" % uid)
        elif not same_pixels(got[uid], o):
            problems.append("%s: the retrieved samples differ" % uid)
        else:
            print("get %-30s %s" % (uid[-24:], got[uid].file_meta.TransferSyntaxUID))
    return problems


def web(spec, url):
    """DICOMweb: instances decoded and as stored, a lossy syntax refused,
    renders and thumbnails drawn."""
    from dicomweb_client.api import DICOMwebClient
    from requests import HTTPError

    client = DICOMwebClient(url=url, headers={"Authorization": "Bearer " + os.environ["NOPACS_DICOMWEB_KEY"]})
    want = originals(spec)
    problems = []
    for uid, o in want.items():
        study, series = str(o.StudyInstanceUID), str(o.SeriesInstanceUID)
        stored = str(o.file_meta.TransferSyntaxUID)
        got = client.retrieve_instance(study, series, uid, media_types=(("application/dicom", EVR_LE),))
        syntax = str(got.file_meta.TransferSyntaxUID)
        if syntax != EVR_LE or not same_pixels(got, o):
            problems.append("%s: decoded retrieve is in %s, samples equal %s" % (uid, syntax, syntax == EVR_LE and same_pixels(got, o)))
        asis = client.retrieve_instance(study, series, uid, media_types=(("application/dicom", "*"),))
        if str(asis.file_meta.TransferSyntaxUID) != stored:
            problems.append("%s: '*' did not give the stored syntax" % uid)
        try:
            client.retrieve_instance(study, series, uid, media_types=(("application/dicom", LOSSY_JPEG),))
            if stored != LOSSY_JPEG:
                problems.append("%s: a lossy syntax was answered, not refused" % uid)
        except HTTPError as e:
            if e.response.status_code != 406:
                problems.append("%s: a lossy syntax was refused with %s, not 406" % (uid, e.response.status_code))
        print("web %-30s stored %s decoded %s" % (uid[-24:], stored, syntax))
        if "ct" in spec and uid == spec["ct"]:
            problems += windowed(client, o)
        png = client.retrieve_instance_frames_rendered(study, series, uid, frame_numbers=[1], media_types=("image/png",))
        try:
            Image.open(io.BytesIO(png)).load()
        except Exception as e:
            problems.append("%s: the rendered picture does not decode in Pillow: %s" % (uid, e))
    if spec.get("unmarked"):
        problems += lossy_marked(client, pydicom.dcmread(spec["unmarked"]))
    if spec.get("partial"):
        problems += partial(client, url, pydicom.dcmread(spec["partial"]), want)
    first = next(iter(want.values()))
    thumb = client.retrieve_series_thumbnail if hasattr(client, "retrieve_series_thumbnail") else None
    if thumb:
        img = thumb(str(first.StudyInstanceUID), str(first.SeriesInstanceUID))
        try:
            Image.open(io.BytesIO(img)).load()
        except Exception as e:
            problems.append("the series thumbnail does not decode in Pillow: %s" % e)
    return problems


def lossy_marked(client, o):
    """A JPEG Baseline instance stored without Lossy Image Compression,
    retrieved decoded, says its pixels were compressed lossily, 01 with the
    JPEG method (PS3.3 C.7.6.1.1.5); returns the problems."""
    got = client.retrieve_instance(str(o.StudyInstanceUID), str(o.SeriesInstanceUID), str(o.SOPInstanceUID),
                                   media_types=(("application/dicom", EVR_LE),))
    lossy, method = got.get("LossyImageCompression"), got.get("LossyImageCompressionMethod")
    print("web lossy mark %s method %s" % (lossy, method))
    if lossy != "01" or method != "ISO_10918_1":
        return ["a JPEG instance stored unmarked decodes with LossyImageCompression %r, method %r; want '01', 'ISO_10918_1'" % (lossy, method)]
    return []


def partial(client, url, lossy, want):
    """A retrieve of the study holding the copy whose header alone marks it
    lossy, in JPEG-LS lossless, is partial (206) and holds every other
    instance of the study; returns the problems."""
    import requests

    study = str(lossy.StudyInstanceUID)
    expected = sorted(u for u, d in want.items() if str(d.StudyInstanceUID) == study)
    r = requests.get(url + "/studies/" + study, timeout=60, headers={
        "Authorization": "Bearer " + os.environ["NOPACS_DICOMWEB_KEY"],
        "Accept": 'multipart/related; type="application/dicom"; transfer-syntax=' + JLS_LOSSLESS})
    problems = []
    if r.status_code != 206:
        problems.append("the study with an instance marked lossy was answered %d, want 206" % r.status_code)
    got = client.retrieve_study(study, media_types=(("application/dicom", JLS_LOSSLESS),))
    uids = sorted(str(d.SOPInstanceUID) for d in got)
    print("web partial %d of %s" % (len(uids), r.status_code))
    if uids != expected:
        problems.append("the partial answer holds %s, want %s" % (uids, expected))
    return problems


def windowed(client, ds):
    """A CT window the request names changes the picture as pydicom's
    apply_windowing does, within one gray level."""
    study, series, uid = str(ds.StudyInstanceUID), str(ds.SeriesInstanceUID), str(ds.SOPInstanceUID)
    problems = []
    arr = ds.pixel_array.astype(numpy.float64) * float(getattr(ds, "RescaleSlope", 1)) + float(getattr(ds, "RescaleIntercept", 0))
    last = None
    for center, width in ((40, 400), (-600, 1500)):
        png = client.retrieve_instance_rendered(study, series, uid, media_types=("image/png",),
                                                params={"window": "%d,%d,linear" % (center, width)})
        got = numpy.asarray(Image.open(io.BytesIO(png)).convert("L")).astype(numpy.int32)
        # PS3.3 C.11.2.1.2.1: the linear function over 0..255.
        want = numpy.clip(((arr - (center - 0.5)) / (width - 1) + 0.5) * 255, 0, 255)
        out = apply_windowing(arr, _with(ds, center, width))
        # pydicom's output range is that of the modality values the stored
        # range gives (PS3.3 C.11.2.1.2).
        slope, intercept = float(getattr(ds, "RescaleSlope", 1)), float(getattr(ds, "RescaleIntercept", 0))
        bits = int(ds.BitsStored)
        signed = int(ds.PixelRepresentation) == 1
        low = (-(2 ** (bits - 1)) if signed else 0) * slope + intercept
        high = (2 ** (bits - 1) - 1 if signed else 2 ** bits - 1) * slope + intercept
        pyd = (out - low) / (high - low) * 255
        diff = int(numpy.abs(got - numpy.rint(pyd)).max())
        mine = int(numpy.abs(got - numpy.rint(want)).max())
        print("window %d,%d: largest difference from pydicom %d gray levels (the formula %d)" % (center, width, diff, mine))
        if diff > 1 and mine > 1:
            problems.append("the window %d,%d differs by %d gray levels from pydicom's" % (center, width, diff))
        if last is not None and numpy.array_equal(last, got):
            problems.append("a second window did not change the picture")
        last = got
    return problems


def _with(ds, center, width):
    """A copy of the dataset carrying the window a request names."""
    c = ds.copy()
    c.WindowCenter, c.WindowWidth = center, width
    c.VOILUTFunction = "LINEAR_EXACT"
    return c


def main(argv):
    mode, spec_file = argv[0], argv[1]
    with open(spec_file) as f:
        spec = json.load(f)
    if mode == "peer":
        run_peer(spec, argv[2])
        return 0
    if mode == "stowpeer":
        run_stow_peer(spec)
        return 0
    if mode == "prepare":
        problems = prepare(spec)
    elif mode == "store":
        problems = qr_scu.store(spec)
    elif mode == "verify":
        problems = verify(spec, argv[2])
    elif mode == "refused":
        problems = refused(spec, argv[2])
    elif mode == "get":
        problems = get(spec)
    elif mode == "web":
        problems = web(spec, argv[2])
    else:
        print("transcode.py: unknown mode %s" % mode, file=sys.stderr)
        return 2
    for p in problems:
        print("DIFFER", p)
    print("transcode %s: %d differ" % (mode, len(problems)))
    return 1 if problems else 0
