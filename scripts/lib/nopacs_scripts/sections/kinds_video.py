# SPDX-License-Identifier: Apache-2.0
"""Video: H.264 and HEVC streams wrapped as Video Photographic Image. One
fragment holds all 50 frames, so frames are not byte ranges of the file and
are refused by name, and the stream's text cannot be searched, so a
de-identifying receiver holds the file."""

import os

from nopacs_scripts import corpusbuild
from nopacs_scripts.sections.kinds_common import Kind, held, label, stored


def stream_decodes(codec):
    """A kind's own check: ffprobe decodes the stream pydicom takes out of
    the file the archive holds to all 50 frames of 320x240 in the codec."""
    def check(p, k):
        bad = []
        for e, o in k.subjects("raw"):
            if o["state"] != "archived":
                continue
            got = corpusbuild.probe_video(p.args.ffprobe, o["path"])
            if got != (codec, 50, 320, 240):
                bad.append("ffprobe sees %s in the stream taken out of the archived file" % (got,))
        p.result(label(k, 7, "the stream taken out of the archived file decodes in ffprobe"), not bad,
                 "%s, 50 frames, 320x240 decoded from the fragment pydicom extracts" % codec, bad)
    return check


UNSEARCHED = held("deid_failed", "pixel_text_unsearched")
KINDS = [
    Kind("video-h264", ["built:video-h264.dcm"], via={"basic": UNSEARCHED}, frames="refused", own=stream_decodes("h264"),
         needs=("ffmpeg's libx264",), note="MPEG-4 AVC, one fragment"),
    Kind("video-hevc", ["built:video-hevc.dcm"], via={"basic": UNSEARCHED}, frames="refused", own=stream_decodes("hevc"),
         needs=("ffmpeg's libx265",), note="HEVC, one fragment"),
]
