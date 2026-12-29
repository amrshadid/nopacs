# SPDX-License-Identifier: Apache-2.0
"""Check a JPEG XL frame against the native file it was made from, with two
tools that are not nopacs: libjxl's djxl decodes the codestream (ISO/IEC
18181) and pydicom reads the native file's pixels.

    jxl-djxl.py <djxl> <codestream> <work directory> <native file>

The codestream holds the stored bits as unsigned samples (PS3.5 8.2.15
allows Pixel Representation 1 all the same), so a signed value is compared
as its bit pattern in Bits Stored. It prints one JSON object: the shape of
djxl's picture, the shape and depth pydicom reads, and how many samples
differ. A run that djxl or pydicom refuses exits with status 1.
"""

import json
import os
import subprocess

from nopacs_scripts.report import Failure


def decode_pnm(data, components):
    """Returns the samples of a PGM or PPM (Netpbm) file as an array of
    rows, columns and, for a color picture, three components. The header is
    magic, width, height and the largest value; the samples are the file's
    last bytes, big endian when the largest value is past 255."""
    import numpy as np

    _magic, width, height, maxval = data.split(maxsplit=4)[:4]
    width, height, maxval = int(width), int(height), int(maxval)
    size = 2 if maxval > 255 else 1
    count = width * height * components
    got = np.frombuffer(data[len(data) - count * size :], dtype=">u2" if size == 2 else np.uint8)
    shape = (height, width) if components == 1 else (height, width, components)
    return got.reshape(shape).astype(np.int64)


def compare(djxl, codestream, work, native):
    """Decodes codestream with djxl into work and returns what differs from
    the pixels pydicom reads from the native file."""
    import numpy as np
    import pydicom

    ds = pydicom.dcmread(native)
    components = int(ds.SamplesPerPixel)
    picture = os.path.join(work, "frame.pgm" if components == 1 else "frame.ppm")
    done = subprocess.run([djxl, codestream, picture], capture_output=True, text=True)
    if done.returncode != 0:
        raise Failure("djxl refused the codestream: " + done.stderr.strip())
    with open(picture, "rb") as f:
        got = decode_pnm(f.read(), components)
    want = ds.pixel_array.astype(np.int64) & ((1 << ds.BitsStored) - 1)
    same_shape = got.shape == want.shape
    return {
        "shape": list(got.shape),
        "want": list(want.shape),
        "bits_stored": int(ds.BitsStored),
        "signed": int(ds.PixelRepresentation),
        "samples": int(want.size),
        "differ": int(np.count_nonzero(got != want)) if same_shape else int(want.size),
        "max_difference": int(np.abs(got - want).max()) if same_shape else -1,
    }


def main(argv):
    """Prints the comparison as JSON."""
    if len(argv) != 4:
        raise Failure("usage: jxl-djxl.py <djxl> <codestream> <work directory> <native file>")
    print(json.dumps(compare(*argv)))
