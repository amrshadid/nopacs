# SPDX-License-Identifier: Apache-2.0
"""The head template and face mask the defacing engine embeds, built from the
MNI ICBM152 2009c nonlinear symmetric T1 template and its brain mask.

What is built, and why each step is as it is:

- The template is downloaded from its one published address and checked
  against a SHA-256 pin, so the embedded file can always be built again and
  compared byte for byte.
- It is averaged over blocks of 2 by 2 by 2 voxels, from 1 mm to 2 mm. The
  registration's finest level is 2 mm, so a finer template adds size and no
  accuracy.
- The face mask is drawn on the 1 mm grid, then averaged to 2 mm the same way,
  so each 2 mm voxel holds the share of it that is face (0 to 255). The engine
  reads the share through trilinear interpolation and takes a voxel as face at
  one half, which gives a smoother edge than a mask drawn at 2 mm.
- The grid is larger than the template. The published template stops at
  y = +96 mm (the tip of the nose is cut) and at z = -78 mm (the jaw and chin
  are below it). The mask is drawn by geometry, not by intensity, so it is
  drawn over a grid that reaches y = +151 and z = -160 as well; the intensity
  there is unknown, and the file says which block of voxels holds known
  intensity so the registration never compares against the made-up part.

The geometry, in the template's coordinates (MNI space, millimeters; x to the
patient's left is negative, y anterior, z superior):

- The face is the half-space anterior and inferior to a plane that does not
  depend on x. In the midsagittal plane it is the line through the brow,
  BROW = (y +78, z +18), just in front of and above the frontal pole of the
  brain (the brain reaches y +73 at z +2 to +10), and the point
  BELOW = (y -10, z -110), under and behind the angle of the jaw. So the
  plane passes over the eyes and the bridge of the nose, and below the brain
  everything in front of it goes: the eyes, the nose, the cheeks over the
  masseter, the mouth, the whole jaw with its angle and lower border, and
  the chin. The throat and the neck below the jaw go too: a plane moved
  forward to leave them leaves the back of the cheeks and the angle of the
  jaw, which a rendering of the profile shows, and a block cut from inside
  the neck left tissue that pydeface removes on public heads.
- The ears are the voxels at |x| >= EAR_X (74 mm, two millimeters beyond the
  brain's widest point, 72 mm) between y EAR_Y and z EAR_Z: the external ear
  sits there in every adult head the template averages, and an average
  template blurs it too much to be found by intensity.
- The ears of a series of thick slices are that box grown by EAR_GROW_THICK
  (10 mm) on every side, a layer of their own the engine adds for slices
  that reach more than 2.5 mm along the stack (their spacing, or their
  median thickness when more), MR as CT. A thick slice's voxel holds what lies up to half its
  thickness above and below its center, and is filled only when its center is
  in the mask: the rim of an ear a few millimeters beyond the box stayed, a
  thin outline of both ears in a rendering of a 5 mm head CT (CQ500 117),
  still there with the box grown by 8 mm and gone at 10.
- Nothing within BRAIN_MARGIN (6 mm) of the template's brain mask is face or
  ear, whatever the planes say. The margin is what an affine fit may be off by
  at the brain's front and sides, where the plane and the ear box come
  closest to it; the engine keeps a wider clearance when it places the mask
  (9 mm for MR, from 12 mm for CT, from each voxel's nearest point;
  internal/deface/clearance.go) and checks again that no face voxel lies in
  the brain.

The output, little endian, compressed with gzip (with no file name and no
time, so a rebuild gives the same bytes):

  8 bytes   "NPFACE02"
  3 uint32  nx, ny, nz (x varies fastest in the arrays below)
  12 float64  the affine from voxel index (i, j, k) to DICOM patient
              coordinates (LPS, millimeters), three rows of four
  6 uint32  the block of voxels whose intensity is known: lo i, j, k, then
            hi i, j, k (exclusive)
  nx*ny*nz uint8  T1 intensity, 0 to 255
  nx*ny*nz uint8  the share of each voxel that is face or ear, 0 to 255
  nx*ny*nz uint8  the share of each voxel that is brain, 0 to 255
  nx*ny*nz uint8  the share of each voxel that is ear grown for thick
                  slices, 0 to 255

Plain functions: arguments in, data out. Needs numpy and nibabel.
"""

import gzip
import hashlib
import io
import os
import struct
import urllib.request
import zipfile

from nopacs_scripts.report import Failure

URL = "https://www.bic.mni.mcgill.ca/~vfonov/icbm/2009/mni_icbm152_nlin_sym_09c_nifti.zip"
SHA256 = "ed981b4611ddd797a22f539035979723ecb1badebd06dcd85df149b5ef00890d"
SIZE = 57583823
T1 = "mni_icbm152_nlin_sym_09c/mni_icbm152_t1_tal_nlin_sym_09c.nii"
BRAIN = "mni_icbm152_nlin_sym_09c/mni_icbm152_t1_tal_nlin_sym_09c_mask.nii"
COPYING = "COPYING"

MAGIC = b"NPFACE02"

# The extended 1 mm grid, in MNI millimeters: first voxel center and count.
# x and the template's own y and z start where the template starts; the count
# is even so it falls into 2 mm blocks.
X0, NX1 = -96, 194
Y0, NY1 = -132, 284  # to y +151
Z0, NZ1 = -160, 276  # from z -160 to +115
TEMPLATE_X0, TEMPLATE_Y0, TEMPLATE_Z0 = -96, -132, -78

BROW = (78.0, 18.0)
BELOW = (-10.0, -110.0)
EAR_X = 74.0
EAR_Y = (-50.0, 5.0)
EAR_Z = (-55.0, 5.0)
EAR_GROW_THICK = 10.0
BRAIN_MARGIN = 6.0

# T1 values of the template run from 0 to just under 100.
INTENSITY_FULL = 100.0


def download(cache):
    """The template's zip file in the directory cache, downloaded when it is
    missing, and checked against its pin either way. Returns its path."""
    os.makedirs(cache, exist_ok=True)
    path = os.path.join(cache, os.path.basename(URL))
    if not os.path.exists(path):
        tmp = path + ".part"
        with urllib.request.urlopen(URL, timeout=600) as r, open(tmp, "wb") as f:
            while True:
                block = r.read(1 << 20)
                if not block:
                    break
                f.write(block)
        os.replace(tmp, path)
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    if h.hexdigest() != SHA256 or os.path.getsize(path) != SIZE:
        raise Failure("%s: SHA-256 %s, %d bytes; the pin is %s, %d bytes"
                      % (path, h.hexdigest(), os.path.getsize(path), SHA256, SIZE))
    return path


def read_volume(archive, name):
    """The array of a NIfTI file in the zip archive, as float64, and its
    affine."""
    import nibabel
    import numpy as np
    with zipfile.ZipFile(archive) as z:
        data = z.read(name)
    image = nibabel.Nifti1Image.from_bytes(data)
    return np.asarray(image.dataobj, dtype=np.float64), image.affine


def notice(archive):
    """The template's copyright and permission notice, as its zip holds it.
    It has to travel with every copy, the embedded one included."""
    with zipfile.ZipFile(archive) as z:
        return z.read(COPYING).decode("ascii")


def place(volume, affine):
    """volume, a template array on the template's own 1 mm grid, placed on the
    extended grid with zeros around it."""
    import numpy as np
    expect = np.array([[1, 0, 0, TEMPLATE_X0], [0, 1, 0, TEMPLATE_Y0], [0, 0, 1, TEMPLATE_Z0], [0, 0, 0, 1]], float)
    if not np.allclose(affine, expect):
        raise Failure("the template's affine is %s, not the 1 mm grid this script places" % affine.tolist())
    out = np.zeros((NX1, NY1, NZ1))
    i, j, k = TEMPLATE_X0 - X0, TEMPLATE_Y0 - Y0, TEMPLATE_Z0 - Z0
    out[i:i + volume.shape[0], j:j + volume.shape[1], k:k + volume.shape[2]] = volume
    return out


def known_block(shape):
    """The 2 mm voxels, lo and hi (exclusive) per axis, whose eight 1 mm
    voxels all lie in the published template of the shape given."""
    starts = (TEMPLATE_X0 - X0, TEMPLATE_Y0 - Y0, TEMPLATE_Z0 - Z0)
    lo = [(s + 1) // 2 for s in starts]
    hi = [(s + n) // 2 for s, n in zip(starts, shape)]
    return lo, hi


def face_mask(brain, ear_grow=0.0):
    """The face and ear mask on the extended 1 mm grid (booleans), given the
    brain mask placed on it (shares from 0 to 1), and the ears alone with
    their box grown by ear_grow millimeters on every side.
    See the module's text for the geometry."""
    import numpy as np
    x = X0 + np.arange(NX1, dtype=float)[:, None, None]
    y = Y0 + np.arange(NY1, dtype=float)[None, :, None]
    z = Z0 + np.arange(NZ1, dtype=float)[None, None, :]

    def front_of(below):
        # The normal of the line from BROW to below that points anterior:
        # the line's direction (dy, dz) turned a quarter, (dz, -dy), has a
        # positive y part because the line runs down and back.
        dy, dz = below[0] - BROW[0], below[1] - BROW[1]
        ny, nz = -dz, dy
        if ny < 0:
            ny, nz = -ny, -nz
        return np.broadcast_to((ny * (y - BROW[0]) + nz * (z - BROW[1])) > 0, (NX1, NY1, NZ1))

    def ear_box(grow):
        return ((np.abs(x) >= EAR_X - grow)
                & (y >= EAR_Y[0] - grow) & (y <= EAR_Y[1] + grow)
                & (z >= EAR_Z[0] - grow) & (z <= EAR_Z[1] + grow))

    near_brain = dilate(brain >= 0.5, BRAIN_MARGIN)
    ears = ear_box(0.0)
    return (front_of(BELOW) | ears) & ~near_brain, ear_box(ear_grow) & ~near_brain


def shifted(a, dx, dy, dz):
    """a moved by (dx, dy, dz) voxels, with False where nothing moved in."""
    import numpy as np
    out = np.zeros_like(a)
    src = tuple(slice(max(0, -d), a.shape[n] - max(0, d)) for n, d in enumerate((dx, dy, dz)))
    dst = tuple(slice(max(0, d), a.shape[n] - max(0, -d)) for n, d in enumerate((dx, dy, dz)))
    out[dst] = a[src]
    return out


def dilate(a, radius):
    """a (booleans on a 1 mm grid) grown by a ball of radius millimeters: a
    voxel is set when a set voxel lies within radius of it. The ball is the
    union of columns along z, one for each (dx, dy) of the disk, so the work
    is a shift for each of those and not for each voxel of the ball."""
    import math
    r = int(math.floor(radius))
    columns = [a]
    for h in range(1, r + 1):
        columns.append(columns[-1] | shifted(a, 0, 0, h) | shifted(a, 0, 0, -h))
    out = a.copy()
    for dx in range(-r, r + 1):
        for dy in range(-r, r + 1):
            left = radius * radius - dx * dx - dy * dy
            if left < 0:
                continue
            out |= shifted(columns[int(math.floor(math.sqrt(left)))], dx, dy, 0)
    return out


def blocks(volume):
    """volume averaged over blocks of 2 by 2 by 2 voxels."""
    nx, ny, nz = (n // 2 for n in volume.shape)
    v = volume[:2 * nx, :2 * ny, :2 * nz]
    return v.reshape(nx, 2, ny, 2, nz, 2).mean(axis=(1, 3, 5))


def lps_affine():
    """The affine of the 2 mm grid, from voxel index to DICOM patient
    coordinates (LPS). A 2 mm voxel's center is the mean of its eight 1 mm
    centers; MNI's x and y point to the patient's right and anterior, the
    opposite of LPS's, so they change sign."""
    cx, cy, cz = X0 + 0.5, Y0 + 0.5, Z0 + 0.5
    return [[-2.0, 0.0, 0.0, -cx],
            [0.0, -2.0, 0.0, -cy],
            [0.0, 0.0, 2.0, cz]]


def build(archive):
    """The template file's bytes, before compression, and its parts as
    arrays (intensity, face share, brain share, grown ear share, each 0
    to 255) for a check."""
    import numpy as np
    t1, affine = read_volume(archive, T1)
    brain, brain_affine = read_volume(archive, BRAIN)
    if not np.allclose(affine, brain_affine) or t1.shape != brain.shape:
        raise Failure("the T1 template and the brain mask are not on one grid")
    shape = t1.shape
    t1 = place(t1, affine)
    brain = place(brain, affine)
    face, thick_ears = face_mask(brain, EAR_GROW_THICK)

    def to_byte(v):
        return np.clip(np.rint(v), 0, 255).astype(np.uint8)

    intensity = to_byte(blocks(t1) * 255.0 / INTENSITY_FULL)
    face_share = to_byte(blocks(face.astype(float)) * 255.0)
    brain_share = to_byte(blocks(np.clip(brain, 0, 1)) * 255.0)
    ear_share = to_byte(blocks(thick_ears.astype(float)) * 255.0)
    lo, hi = known_block(shape)
    nx, ny, nz = intensity.shape
    out = io.BytesIO()
    out.write(MAGIC)
    out.write(struct.pack("<3I", nx, ny, nz))
    for row in lps_affine():
        out.write(struct.pack("<4d", *row))
    out.write(struct.pack("<6I", *(lo + hi)))
    for a in (intensity, face_share, brain_share, ear_share):
        # x fastest: Fortran order of an array indexed [x, y, z].
        out.write(a.tobytes(order="F"))
    return out.getvalue(), (intensity, face_share, brain_share, ear_share)


def compress(raw):
    """raw compressed with gzip, the same bytes every time: no name, no
    time, the highest level."""
    out = io.BytesIO()
    with gzip.GzipFile(filename="", mode="wb", fileobj=out, compresslevel=9, mtime=0) as f:
        f.write(raw)
    return out.getvalue()
