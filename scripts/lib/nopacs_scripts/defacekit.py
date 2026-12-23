# SPDX-License-Identifier: Apache-2.0
"""Head volumes for the defacing check: DICOM series made from NIfTI files,
public CT series read back from folders, a series stacked into a volume, and
the outside tools' views of one (a brain mask, a pydeface result, a rendered
surface, a face detector).

Needs numpy, nibabel, pydicom, scipy, scikit-image; the tools named in
checks/deface.py are run as programs, and deepface is imported only where a
face is looked for.
"""

import glob
import os
import subprocess
import tempfile

import numpy as np
import pydicom
from pydicom.dataset import FileDataset, FileMetaDataset
from pydicom.uid import ExplicitVRLittleEndian, generate_uid

MR_CLASS = "1.2.840.10008.5.1.4.1.1.4"
CT_CLASS = "1.2.840.10008.5.1.4.1.1.2"


def _lps(affine, ijk):
    """The patient coordinates (LPS, as DICOM has them) of voxel ijk."""
    p = affine @ np.array([ijk[0], ijk[1], ijk[2], 1.0])
    return np.array([-p[0], -p[1], p[2]])


def mr_series_from_nifti(path, out_dir, label, series_number=1, description="T1"):
    """Writes the volume in the NIfTI file path as one MR series of single
    frame files in out_dir: one file per slice along the volume's third axis,
    as the scanner acquired it, with the geometry the file's affine gives
    (Image Position and Orientation, Pixel Spacing, Slice Thickness), new
    UIDs and identifiers that are plainly made up. Returns the list of paths.
    """
    import nibabel as nib

    img = nib.load(path)
    data = np.asanyarray(img.dataobj).astype(np.float64)
    if data.ndim == 4:
        data = data[..., 0]
    lo, hi = float(data.min()), float(data.max())
    if lo < 0 or hi > 65535 or data.dtype.kind == "f":
        data = np.round((data - lo) / max(hi - lo, 1e-9) * 4095)
    data = data.astype(np.uint16)
    aff = img.affine
    zooms = np.sqrt((aff[:3, :3] ** 2).sum(axis=0))
    row_dir = _lps(aff, (1, 0, 0)) - _lps(aff, (0, 0, 0))
    col_dir = _lps(aff, (0, 1, 0)) - _lps(aff, (0, 0, 0))
    row_dir, col_dir = row_dir / np.linalg.norm(row_dir), col_dir / np.linalg.norm(col_dir)
    study, series, frame = generate_uid(), generate_uid(), generate_uid()
    os.makedirs(out_dir, exist_ok=True)
    paths = []
    for k in range(data.shape[2]):
        # Rows of the image run along the NIfTI's second axis, so the pixel
        # array is the slice transposed; the row direction cosines then run
        # along the first axis.
        pixels = np.ascontiguousarray(data[:, :, k].T)
        sop = generate_uid()
        meta = FileMetaDataset()
        meta.MediaStorageSOPClassUID = MR_CLASS
        meta.MediaStorageSOPInstanceUID = sop
        meta.TransferSyntaxUID = ExplicitVRLittleEndian
        meta.ImplementationClassUID = generate_uid()
        ds = FileDataset(None, {}, file_meta=meta, preamble=b"\0" * 128)
        ds.SOPClassUID, ds.SOPInstanceUID = MR_CLASS, sop
        ds.StudyInstanceUID, ds.SeriesInstanceUID, ds.FrameOfReferenceUID = study, series, frame
        ds.PatientName = "Check^" + label
        ds.PatientID = "CHECK-" + label
        ds.PatientBirthDate = ""
        ds.PatientSex = ""
        ds.StudyDate, ds.StudyTime = "20200101", "120000"
        ds.AccessionNumber = "ACC" + label[-6:]
        ds.StudyID = "1"
        ds.Modality = "MR"
        ds.BodyPartExamined = "HEAD"
        ds.SeriesDescription = description
        ds.SeriesNumber = series_number
        ds.InstanceNumber = k + 1
        ds.ImageType = ["ORIGINAL", "PRIMARY", "M", "ND"]
        ds.PixelSpacing = [float(zooms[1]), float(zooms[0])]
        ds.SliceThickness = float(zooms[2])
        ds.SpacingBetweenSlices = float(zooms[2])
        ds.ImagePositionPatient = [float(x) for x in _lps(aff, (0, 0, k))]
        ds.ImageOrientationPatient = [float(x) for x in np.concatenate([row_dir, col_dir])]
        ds.SamplesPerPixel = 1
        ds.PhotometricInterpretation = "MONOCHROME2"
        ds.Rows, ds.Columns = pixels.shape
        ds.BitsAllocated, ds.BitsStored, ds.HighBit, ds.PixelRepresentation = 16, 16, 15, 0
        ds.PixelData = pixels.tobytes()
        ds["PixelData"].VR = "OW"
        p = os.path.join(out_dir, "%04d.dcm" % (k + 1))
        ds.save_as(p, enforce_file_format=True)
        paths.append(p)
    return paths


def series_in(folder, min_slices=20):
    """Groups the DICOM files under folder by series; returns a list of
    dicts (study folder, description, modality, thickness, tilt, paths) for
    every series of at least min_slices files, thinnest first within a
    study."""
    groups = {}
    for d, _, files in os.walk(folder):
        for f in sorted(files):
            if f.startswith("."):
                continue
            p = os.path.join(d, f)
            try:
                ds = pydicom.dcmread(p, stop_before_pixels=True)
            except Exception:
                continue
            uid = str(getattr(ds, "SeriesInstanceUID", ""))
            if not uid:
                continue
            g = groups.setdefault(uid, {"uid": uid, "paths": [], "ds": ds})
            g["paths"].append(p)
    out = []
    for g in groups.values():
        if len(g["paths"]) < min_slices:
            continue
        ds = g["ds"]
        out.append({
            "uid": g["uid"],
            "study": os.path.relpath(g["paths"][0], folder).split(os.sep)[0],
            "description": str(getattr(ds, "SeriesDescription", "")),
            "modality": str(getattr(ds, "Modality", "")),
            "thickness": float(getattr(ds, "SliceThickness", 0) or 0),
            "tilt": float(getattr(ds, "GantryDetectorTilt", 0) or 0),
            "paths": sorted(g["paths"]),
        })
    out.sort(key=lambda s: (s["study"], s["thickness"], -len(s["paths"])))
    return out


def pick_series(found, which):
    """Chooses from series_in's list: per study the series with the most
    slices ("thin", the volume a reader would use) and with "both" also the
    thickest series of at least 20 slices."""
    by_study = {}
    for s in found:
        by_study.setdefault(s["study"], []).append(s)
    chosen = []
    for study in sorted(by_study):
        ser = by_study[study]
        thin = max(ser, key=lambda s: len(s["paths"]))
        chosen.append(dict(thin, kind="thin"))
        if which == "both":
            thick = max(ser, key=lambda s: s["thickness"])
            if thick["uid"] != thin["uid"] and thick["thickness"] >= 2.5:
                chosen.append(dict(thick, kind="thick"))
    return chosen


class Volume:
    """A series stacked in slice order: voxels[k] is slice k as stored, and
    the affine maps (column, row, slice) to patient millimeters, as DICOM's
    Image Plane module defines (PS3.3 C.7.6.2.1.1)."""

    def __init__(self, paths):
        items = []
        for p in paths:
            ds = pydicom.dcmread(p)
            items.append((p, ds))
        iop = np.array(items[0][1].ImageOrientationPatient, dtype=float)
        r, c = iop[:3], iop[3:]
        n = np.cross(r, c)
        items.sort(key=lambda it: float(np.dot(np.array(it[1].ImagePositionPatient, dtype=float), n)))
        self.items = items
        first = items[0][1]
        last = items[-1][1]
        p0 = np.array(first.ImagePositionPatient, dtype=float)
        step = (np.array(last.ImagePositionPatient, dtype=float) - p0) / max(len(items) - 1, 1)
        dr, dc = float(first.PixelSpacing[0]), float(first.PixelSpacing[1])
        self.spacing = (dc, dr, float(np.linalg.norm(step)))
        self.affine_lps = np.column_stack([r * dc, c * dr, step, p0])
        self.affine_lps = np.vstack([self.affine_lps, [0, 0, 0, 1]])
        self.modality = str(first.Modality)
        self.paths = [it[0] for it in items]
        slope = float(getattr(first, "RescaleSlope", 1) or 1)
        icept = float(getattr(first, "RescaleIntercept", 0) or 0)
        arrs = [it[1].pixel_array.astype(np.float32) * slope + icept for it in items]
        self.voxels = np.stack(arrs)  # (slice, row, column)
        self.positions = [tuple(round(float(x), 3) for x in it[1].ImagePositionPatient) for it in items]

    def to_nifti(self, path, voxels=None):
        """Writes the volume (or voxels, an array of the same shape, such as
        a defaced copy) as a NIfTI file with its affine (RAS), voxels in
        (column, row, slice) order; returns the data array."""
        import nibabel as nib

        data = np.transpose(self.voxels if voxels is None else voxels, (2, 1, 0))
        ras = np.diag([-1, -1, 1, 1]) @ self.affine_lps
        nib.save(nib.Nifti1Image(data.astype(np.float32), ras), path)
        return data


def stack_by_positions(paths, positions):
    """The voxels of the files in paths, in the order of positions (a list
    of Image Position tuples as Volume.positions holds), for a series whose
    UIDs and file names differ from the original's."""
    by_pos = {}
    for p in paths:
        ds = pydicom.dcmread(p)
        slope = float(getattr(ds, "RescaleSlope", 1) or 1)
        icept = float(getattr(ds, "RescaleIntercept", 0) or 0)
        key = tuple(round(float(x), 3) for x in ds.ImagePositionPatient)
        by_pos[key] = ds.pixel_array.astype(np.float32) * slope + icept
    missing = [k for k in positions if k not in by_pos]
    if missing:
        return None, len(missing)
    return np.stack([by_pos[k] for k in positions]), 0


def dice(a, b):
    """The Dice coefficient of two boolean arrays; 1.0 when both are empty."""
    sa, sb = int(a.sum()), int(b.sum())
    if sa + sb == 0:
        return 1.0
    return 2.0 * int(np.logical_and(a, b).sum()) / (sa + sb)


def pydeface_mask(nifti, out_dir, fsl_dir, venv_bin):
    """The face pydeface takes out of a NIfTI volume, and where its template
    says anything at all: two boolean arrays in the volume's own order.

    pydeface fits its template to the volume with FSL's flirt, carries its
    face mask over by the same map and multiplies the volume by it, so
    whatever lies beyond the template's field of view is zeroed too, brain
    or face, and the volume it writes does not tell that from the face. Here
    pydeface is run and keeps its carried mask and its map; the map is put to
    a volume of ones on the mask's grid as well, which is the field of view.
    Raises RuntimeError with the tool's own message."""
    import nibabel as nib

    env = dict(os.environ, FSLDIR=fsl_dir, FSLOUTPUTTYPE="NIFTI_GZ", TMPDIR=out_dir,
               PATH=os.path.join(fsl_dir, "bin") + os.pathsep + os.environ.get("PATH", ""))

    def run(tool, args):
        p = subprocess.run(args, capture_output=True, text=True, env=env, timeout=1200)
        if p.returncode != 0:
            raise RuntimeError("%s: %s" % (tool, (p.stderr or p.stdout).strip()[-400:]))

    masks = glob.glob(os.path.join(os.path.dirname(venv_bin.rstrip(os.sep)), "lib", "python*", "site-packages", "pydeface",
                                   "data", "facemask.nii.gz"))
    if not masks:
        raise RuntimeError("pydeface: no face mask beside " + venv_bin)
    run("pydeface", [os.path.join(venv_bin, "pydeface"), "--force", "--nocleanup",
                     "--outfile", os.path.join(out_dir, "pydeface.nii.gz"), nifti])
    # It leaves both beside the volume, under names made from its own.
    stem = nifti[:-len(".nii.gz")]
    warped, mat = stem + "_pydeface_mask.nii.gz", stem + "_pydeface.mat"
    if not os.path.exists(warped) or not os.path.exists(mat):
        raise RuntimeError("pydeface: it did not keep its mask and its map")
    image = nib.load(masks[0])
    ones, view = os.path.join(out_dir, "pydeface-ones.nii.gz"), os.path.join(out_dir, "pydeface-view.nii.gz")
    nib.save(nib.Nifti1Image(np.ones(image.shape, np.float32), image.affine), ones)
    run("flirt", [os.path.join(fsl_dir, "bin", "flirt"), "-in", ones, "-ref", nifti, "-out", view, "-applyxfm", "-init", mat])
    inside = np.asarray(nib.load(view).dataobj) > 0.99
    return (np.asarray(nib.load(warped).dataobj) < 0.5) & inside, inside


def tissue(voxels, modality):
    """Where a volume holds tissue: above -500 HU on CT, above a tenth of the
    robust range on MR. What is filled in the air around a head removes
    nothing, so a comparison of two masks is made within this."""
    if modality == "CT":
        return voxels > -500
    lo, hi = np.percentile(voxels, (2, 98))
    return voxels > lo + 0.1 * (hi - lo)


def compare_removed(ours, theirs, within):
    """Two masks compared within a third: the Dice coefficient, the share of
    theirs that ours covers, and the share of ours beyond theirs."""
    a, b = ours & within, theirs & within
    both = int((a & b).sum())
    return dice(a, b), both / max(int(b.sum()), 1), 1 - both / max(int(a.sum()), 1)


def run_hdbet(nifti, out_dir, venv_bin, device="cpu"):
    """Runs HD-BET (without test-time augmentation) on a NIfTI file on the
    device given (cpu, mps or cuda); returns its brain mask as a boolean
    array."""
    import nibabel as nib

    os.makedirs(out_dir, exist_ok=True)
    out = os.path.join(out_dir, "out.nii.gz")
    p = subprocess.run([os.path.join(venv_bin, "hd-bet"), "-i", nifti, "-o", out, "-device", device, "--disable_tta",
                        "--save_bet_mask", "--no_bet_image"], capture_output=True, text=True, timeout=7200)
    # With no image asked for, the file HD-BET writes beside the name given
    # is the mask.
    mask = os.path.join(out_dir, "out_bet.nii.gz")
    if p.returncode != 0 or not os.path.exists(mask):
        raise RuntimeError("hd-bet: " + (p.stderr or p.stdout).strip()[-400:])
    return np.asanyarray(nib.load(mask).dataobj) > 0


def ct_brain_mask(hu, spacing):
    """A brain mask for a CT volume (HD-BET is trained on MR only). hu is
    indexed (slice, row, column) and spacing holds the millimeters of each
    axis in that order. Soft tissue (0 to 80 HU) farther than 5 mm from
    anything else (the scalp, the face, the dura beyond the skull) is the
    core; its largest connected piece is grown back by 5 mm within soft
    tissue. A stand-in judged by eye, not a skull strip; the check says so."""
    from scipy import ndimage as ndi

    mm = 5.0
    soft = (hu > 0) & (hu < 80)
    core = ndi.distance_transform_edt(soft, sampling=spacing) > mm
    labels, n = ndi.label(core)
    if n == 0:
        return np.zeros(hu.shape, bool)
    sizes = ndi.sum(core, labels, range(1, n + 1))
    big = labels == (1 + int(np.argmax(sizes)))
    return (ndi.distance_transform_edt(~big, sampling=spacing) <= mm) & soft


def render_front(nifti, threshold=None, size=512):
    """A shaded view of a head's skin surface from the front, as an 8-bit
    gray image, and the threshold it used. The volume in the NIfTI file is
    resampled to a grid whose axes are patient right, anterior and superior
    (1 mm voxels, trilinear), so the camera, in front of the face, looks
    along -y whatever way the series was acquired. The surface is the
    iso-surface of the head's mask (the largest piece above the threshold,
    the Otsu level when None, smoothed and cut at one half); the depth of its
    nearest point along each ray is lit from the camera's upper left, as a
    surface rendering of a scan is."""
    return render_view(nifti, "front", threshold, size)


def render_view(nifti, view, threshold=None, size=512):
    """render_front's view of the skin surface from the front ("front"), or
    from the patient's right or left side ("right", "left"): a profile shows
    the cheeks, the jaw and the ears, which the front view sees edge on. The
    face is to the viewer's right in the right profile and to the left in
    the left one, as a viewer standing at that side sees it."""
    import nibabel as nib
    from nibabel.processing import resample_to_output
    from scipy import ndimage as ndi
    from skimage import filters

    img = resample_to_output(nib.load(nifti), voxel_sizes=1.0, order=1)
    vol = ndi.gaussian_filter(np.asanyarray(img.dataobj).astype(np.float32), 1.0)
    if threshold is None:
        threshold = float(filters.threshold_otsu(vol[::2, ::2, ::2]))
    # The head is the largest piece above the threshold, filled; its mask,
    # smoothed, is the surface cut at one half. Noise in the air
    # around the head makes no surface of its own.
    above = vol > threshold
    labels, n = ndi.label(above)
    if n == 0:
        return np.zeros((size, size), np.uint8), threshold
    head = labels == (1 + int(np.argmax(ndi.sum(above, labels, range(1, n + 1)))))
    head = ndi.binary_closing(head, iterations=2)
    head = np.stack([ndi.binary_fill_holes(sl) for sl in head])
    head = np.stack([ndi.binary_fill_holes(head[:, sl]) for sl in range(head.shape[1])], axis=1)
    # The grid is turned so that the camera looks along -y of the turned
    # grid: (x, y, z) for the front; (y, x, z) for a side, x reversed for the
    # left, and y reversed for the right so that the mirror below, which puts
    # patient right on the viewer's left in the front view, puts the face on
    # the viewer's right.
    if view == "right":
        head = head.transpose(1, 0, 2)[::-1]
    elif view == "left":
        head = head[::-1].transpose(1, 0, 2)
    elif view != "front":
        raise ValueError("render_view: no view %r" % view)
    smooth = ndi.gaussian_filter(head.astype(np.float32), 1.5)
    # The nearest point of the iso-surface along each ray from the front (the
    # last voxel along y above one half, refined by linear interpolation).
    inside = smooth >= 0.5
    last = inside.shape[1] - 1 - np.argmax(inside[:, ::-1, :], axis=1)
    hit = inside.any(axis=1)
    ix, iz = np.meshgrid(np.arange(inside.shape[0]), np.arange(inside.shape[2]), indexing="ij")
    a, b = smooth[ix, last, iz], smooth[ix, np.minimum(last + 1, inside.shape[1] - 1), iz]
    frac = np.clip((a - 0.5) / np.maximum(a - b, 1e-6), 0, 1)
    depth = np.where(hit, last + frac, np.nan)
    # Image: the viewer faces the patient, so patient right is the viewer's
    # left; a nibabel RAS grid grows toward the right, so columns are x
    # mirrored; rows run from superior to inferior.
    depth = depth[::-1, ::-1].T
    hit = hit[::-1, ::-1].T
    zoom = size / max(depth.shape)
    depth = np.where(hit, depth, np.nanmax(depth) if hit.any() else 0)
    depth = ndi.zoom(ndi.gaussian_filter(depth, 1.0), zoom, order=1)
    body = ndi.zoom(hit.astype(np.float32), zoom, order=1) > 0.5
    gy, gx = np.gradient(depth * zoom)
    # The surface normal of the depth image, lit from the camera and the
    # upper left; depth grows away from the camera's side, so a surface that
    # faces it has a normal of (gx, gy, -1) up to sign.
    norm = np.sqrt(gx * gx + gy * gy + 1.0)
    light = np.array([-0.35, -0.35, 1.0])
    light /= np.linalg.norm(light)
    shade = np.clip((gx * light[0] + gy * light[1] + light[2]) / norm, 0, 1)
    out = np.where(body, 0.15 + 0.85 * shade, 0.0)
    canvas = np.zeros((size, size), np.float32)
    h, w = out.shape
    h, w = min(h, size), min(w, size)
    top, left = (size - h) // 2, (size - w) // 2
    canvas[top:top + h, left:left + w] = out[:h, :w]
    return (np.clip(canvas, 0, 1) * 255).astype(np.uint8), threshold


def detect_face(image, detector="retinaface"):
    """Looks for a face in a gray image (a 2D uint8 array) with deepface's
    detector; returns (confidence, box) of the best face, (0.0, None) when
    none was found."""
    from deepface import DeepFace

    rgb = np.stack([image] * 3, axis=-1)
    try:
        faces = DeepFace.extract_faces(img_path=rgb, detector_backend=detector, enforce_detection=True, align=True)
    except ValueError:
        return 0.0, None
    best = max(faces, key=lambda f: f.get("confidence", 0.0))
    return float(best.get("confidence", 0.0)), best["facial_area"]


def face_distance(a, b, model="Facenet512", detector="retinaface"):
    """deepface's verification of two gray images: returns (distance,
    threshold, verified, forced); forced is True when a detector found no
    face in one of them and the whole image was compared instead."""
    from deepface import DeepFace

    ra, rb = np.stack([a] * 3, axis=-1), np.stack([b] * 3, axis=-1)
    forced = False
    try:
        r = DeepFace.verify(img1_path=ra, img2_path=rb, model_name=model, detector_backend=detector,
                            enforce_detection=True, distance_metric="cosine")
    except ValueError:
        forced = True
        r = DeepFace.verify(img1_path=ra, img2_path=rb, model_name=model, detector_backend=detector,
                            enforce_detection=False, distance_metric="cosine")
    return float(r["distance"]), float(r["threshold"]), bool(r["verified"]), forced


def scratch(prefix):
    """A new empty directory under the system's temporary one."""
    return tempfile.mkdtemp(prefix=prefix)
