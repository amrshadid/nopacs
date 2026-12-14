// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
	"github.com/amrshadid/go-dicom/volume"
)

// What a series has to be for the face to be removed from it.
const (
	// minSlices is the fewest slices of a volume: a face cannot be found, nor
	// rendered, from fewer. A single image, a scout or a short stack is not
	// a volume (a sagittal slice through the middle shows a profile, but no
	// registration places a template on one slice).
	minSlices = 20
	// minHeadExtent is, in millimeters, the least extent along each axis of
	// the volume for it to hold a head whole enough to fit: an adult head is
	// about 140 mm across, 180 deep and 200 high, and a fit on a slab
	// thinner than this has too little to hold on to.
	minHeadExtent = 100.0
	// maxHeadExtent is, in millimeters, the greatest extent along an axis of
	// a series that is a head: a head and neck reach about 350 mm; more is a
	// body.
	maxHeadExtent = 450.0
	// maxSliceSpacing is the coarsest spacing between slices, in
	// millimeters, at which the face is still worth finding: the routine
	// thick slices of a head CT are 5 mm.
	maxSliceSpacing = 6.0
	// maxVoxels bounds the voxels of a series, which the engine reads a
	// frame at a time: 2³⁰ is 2048 by 2048 by 256, well past any head, and
	// keeps a hostile series from holding a worker for hours.
	maxVoxels = 1 << 30
	// workingSpacing is the grid, in millimeters, the series is averaged to
	// as it is read: the pyramid's finest level.
	workingSpacing = 2.0
)

// The attributes read (PS3.3 C.7.3.1 General Series, C.8.3.1 MR Image,
// C.8.2.1 CT Image, C.7.6.1 General Image).
var (
	tagModality        = tag.New(0x0008, 0x0060)
	tagBodyPart        = tag.New(0x0018, 0x0015)
	tagImageType       = tag.New(0x0008, 0x0008)
	tagPixelData       = tag.New(0x7FE0, 0x0010)
	tagFloatPixelData  = tag.New(0x7FE0, 0x0008)
	tagDoublePixelData = tag.New(0x7FE0, 0x0009)
)

// headParts are the Body Part Examined values (PS3.16 CID 4031 and the
// codes PS3.16 Annex L gives as strings) that name the head or a part of it,
// and the neck, whose field of view holds the jaw and the chin.
var headParts = map[string]bool{
	"HEAD": true, "BRAIN": true, "SKULL": true, "HEADNECK": true, "FACE": true,
	"ORBIT": true, "EYE": true, "EAR": true, "NOSE": true, "JAW": true, "TMJ": true,
	"IAC": true, "SELLA": true, "SINUS": true, "MAXILLA": true, "MANDIBLE": true,
	"NECK": true,
}

// bodyParts are other Body Part Examined values of CID 4031: a series that
// names one is not a head, whatever its extent. A value in neither list (a
// local word, a language other than English) is judged by the volume.
var bodyParts = map[string]bool{
	"CHEST": true, "ABDOMEN": true, "PELVIS": true, "ABDOMENPELVIS": true, "CHESTABDOMEN": true,
	"CHESTABDPELVIS": true, "SPINE": true, "CSPINE": true, "TSPINE": true, "LSPINE": true,
	"SSPINE": true, "COCCYX": true, "HEART": true, "BREAST": true, "LUNG": true, "LIVER": true,
	"KIDNEY": true, "PROSTATE": true, "UTERUS": true, "KNEE": true, "HIP": true, "SHOULDER": true,
	"ELBOW": true, "WRIST": true, "HAND": true, "FOOT": true, "ANKLE": true, "LEG": true, "ARM": true,
	"EXTREMITY": true, "LOWER EXTREMITY": true, "UPPER EXTREMITY": true, "WHOLEBODY": true,
	"THIGH": true, "FOREARM": true, "CLAVICLE": true, "SCAPULA": true, "STERNUM": true,
	"BLADDER": true, "PANCREAS": true, "SPLEEN": true, "STOMACH": true, "COLON": true,
}

// head is a series assembled, its pixels averaged to the working grid as
// they were read.
type head struct {
	modality string
	volume   *volume.Volume
	// toPatient maps a pixel of the stack, (column, row, slice), to the
	// patient coordinates of its center.
	toPatient Affine
	// infos are the pixel layout of each data set of the series.
	infos []*dataset.PixelDataInfo
	// fills are the stored value each data set's masked pixels take.
	fills []int64
	// working is the series averaged to workingSpacing, in physical units
	// (Rescale Slope and Intercept applied).
	working *grid
}

// refusal is a series turned down, with why.
type refusal struct {
	reason Reason
	detail string
}

func (r *refusal) Error() string { return string(r.reason) + ": " + r.detail }

func refuse(reason Reason, format string, args ...any) *refusal {
	return &refusal{reason: reason, detail: fmt.Sprintf(format, args...)}
}

// textOf is the value of t in ds, trimmed and in capitals, or "".
func textOf(ds *dataset.Dataset, t tag.Tag) string {
	v, err := ds.GetTextValue(t)
	if err != nil {
		return ""
	}
	return strings.ToUpper(strings.Trim(v, " \x00"))
}

// scope decides, from the attributes alone, whether a series is a head MR or
// CT the defacing is for: the modality has to be MR or CT and the same in
// every data set; a Body Part Examined that names a part of the body other
// than the head turns it down (an absent or unknown one leaves it to the
// volume's extent); a localizer (Image Type LOCALIZER, PS3.3 C.8.2.1.1.1) is
// never a volume.
func scope(series []*dataset.Dataset) (string, *refusal) {
	if len(series) == 0 {
		return "", refuse(ReasonNoSlices, "the series has no data set")
	}
	modality := ""
	for i, ds := range series {
		if ds == nil {
			return "", refuse(ReasonMissingGeometry, "data set %d is nil", i)
		}
		m := textOf(ds, tagModality)
		if m != "MR" && m != "CT" {
			return "", refuse(ReasonNotAHead, "data set %d has Modality %q; only MR and CT heads are defaced", i, m)
		}
		if modality != "" && m != modality {
			return "", refuse(ReasonNotAVolume, "data set %d is %s where the series is %s", i, m, modality)
		}
		modality = m
		if part := textOf(ds, tagBodyPart); bodyParts[part] && !headParts[part] {
			return "", refuse(ReasonNotAHead, "data set %d has Body Part Examined %s", i, part)
		}
		for _, value := range strings.Split(textOf(ds, tagImageType), `\`) {
			if strings.TrimSpace(value) == "LOCALIZER" {
				return "", refuse(ReasonLocalizer, "data set %d is a localizer (Image Type %s)", i, textOf(ds, tagImageType))
			}
		}
	}
	return modality, nil
}

// tagGantryTilt is Gantry/Detector Tilt (PS3.3 C.8.2.1, CT Image).
var tagGantryTilt = tag.New(0x0018, 0x1120)

// assembled maps go-dicom's refusal of a stack to a Reason, and turns down
// the stacks the library takes as a volume but the fit does not: slices
// stacked off their normal, a tilt declared on any slice, and slices at
// unequal distances. The fit places the stack by one step along the normal
// (stackAffine); a sheared or irregular stack would put the mask beside the
// face. Each stays refused until a series of its kind is defaced and proven
// as the others are (brain clear, no face found after).
func assembled(series []*dataset.Dataset) (*volume.Volume, *refusal) {
	v, err := volume.Assemble(series, volume.Options{})
	if err == nil {
		return v, unfitted(series, v)
	}
	var refused *volume.Error
	if !errors.As(err, &refused) {
		return nil, refuse(ReasonMissingGeometry, "%v", err)
	}
	reasons := map[volume.ErrorKind]Reason{
		volume.KindNoSlices:          ReasonNoSlices,
		volume.KindMissingGeometry:   ReasonMissingGeometry,
		volume.KindMixedGeometry:     ReasonMixedGeometry,
		volume.KindDuplicatePosition: ReasonDuplicatePosition,
		volume.KindGap:               ReasonGap,
		volume.KindUnevenSpacing:     ReasonUnevenSpacing,
		volume.KindTilt:              ReasonTilt,
	}
	reason, ok := reasons[refused.Kind]
	if !ok {
		reason = ReasonMissingGeometry
	}
	return nil, refuse(reason, "%s", refused.Error())
}

// unfitted is why an assembled stack cannot be fitted, or nil. A stack with
// a slice missing has its distances at whole multiples of the smallest; any
// other unequal distances are uneven.
func unfitted(series []*dataset.Dataset, v *volume.Volume) *refusal {
	if v.Sheared {
		return refuse(ReasonTilt, "the slices are stacked %.1f degrees off their normal", v.Tilt)
	}
	for i, ds := range series {
		if tilt := textOf(ds, tagGantryTilt); tilt != "" && strings.Trim(tilt, "+-0.") != "" {
			return refuse(ReasonTilt, "data set %d has Gantry/Detector Tilt %s", i, tilt)
		}
	}
	if v.Regular || len(v.Intervals) == 0 {
		return nil
	}
	smallest := v.Intervals[0]
	for _, d := range v.Intervals {
		smallest = min(smallest, d)
	}
	gap := false
	for k, d := range v.Intervals {
		ratio := d / smallest
		whole := math.Round(ratio)
		if math.Abs(d-whole*smallest) > volume.DefaultSpacingTolerance*whole {
			return refuse(ReasonUnevenSpacing, "slices %d and %d are %.3f mm apart where the closest are %.3f mm", k, k+1, d, smallest)
		}
		gap = gap || whole > 1
	}
	if gap {
		return refuse(ReasonGap, "a slice or more is missing: the distances between slices are multiples of %.3f mm", smallest)
	}
	return refuse(ReasonUnevenSpacing, "the distances between slices differ by more than %.2f mm", volume.DefaultSpacingTolerance)
}

// stackAffine maps a pixel of the stack, (column, row, slice), to patient
// coordinates: a column steps along the row direction by the column spacing
// (Pixel Spacing's second value), a row along the column direction by the
// row spacing (its first), a slice along the normal by the slice spacing
// (PS3.3 C.7.6.2.1.1).
func stackAffine(v *volume.Volume) Affine {
	var a Affine
	origin := v.Frames[0].Position
	for r := range 3 {
		a[r][0] = v.Orientation[r] * v.PixelSpacing[1]
		a[r][1] = v.Orientation[3+r] * v.PixelSpacing[0]
		a[r][2] = v.Normal[r] * v.Spacing
		a[r][3] = origin[r]
	}
	return a
}

// extentOf checks the stack's size and spacing against what a head is.
func extentOf(v *volume.Volume) *refusal {
	if len(v.Frames) < minSlices {
		return refuse(ReasonNotAVolume, "%d slices; a volume has at least %d", len(v.Frames), minSlices)
	}
	if v.Spacing > maxSliceSpacing {
		return refuse(ReasonNotAVolume, "slices %.3g mm apart; at most %g mm", v.Spacing, maxSliceSpacing)
	}
	if voxels := int64(v.Rows) * int64(v.Columns) * int64(len(v.Frames)); voxels > maxVoxels {
		return refuse(ReasonTooLarge, "%d voxels; at most %d", voxels, int64(maxVoxels))
	}
	extent := [3]float64{
		float64(v.Columns) * v.PixelSpacing[1],
		float64(v.Rows) * v.PixelSpacing[0],
		float64(len(v.Frames)) * v.Spacing,
	}
	for a, e := range extent {
		if e > maxHeadExtent {
			return refuse(ReasonNotAHead, "%.0f mm along axis %d; a head and neck are at most %g mm", e, a, maxHeadExtent)
		}
	}
	for a, e := range extent {
		if e < minHeadExtent {
			return refuse(ReasonPartialHead, "%.0f mm along axis %d; a head needs at least %g mm", e, a, minHeadExtent)
		}
	}
	return nil
}

// pixelsOf checks that every data set's pixels are a layout the engine
// reads and fills: one sample a pixel, grayscale, whole numbers of 8, 16 or
// 32 bits (PS3.3 C.7.6.3).
func pixelsOf(series []*dataset.Dataset) ([]*dataset.PixelDataInfo, *refusal) {
	infos := make([]*dataset.PixelDataInfo, len(series))
	for i, ds := range series {
		if _, ok := ds.Get(tagFloatPixelData); ok {
			return nil, refuse(ReasonUnsupportedPixels, "data set %d holds Float Pixel Data", i)
		}
		if _, ok := ds.Get(tagDoublePixelData); ok {
			return nil, refuse(ReasonUnsupportedPixels, "data set %d holds Double Float Pixel Data", i)
		}
		if _, ok := ds.Get(tagPixelData); !ok {
			return nil, refuse(ReasonUnsupportedPixels, "data set %d has no Pixel Data", i)
		}
		info, err := ds.GetPixelDataInfo()
		if err != nil {
			return nil, refuse(ReasonUnsupportedPixels, "data set %d: %v", i, err)
		}
		if info.SamplesPerPixel != 1 {
			return nil, refuse(ReasonUnsupportedPixels, "data set %d has %d samples a pixel", i, info.SamplesPerPixel)
		}
		if p := info.PhotometricInterpretation; p != "MONOCHROME1" && p != "MONOCHROME2" {
			return nil, refuse(ReasonUnsupportedPixels, "data set %d is %s", i, p)
		}
		switch info.BitsAllocated {
		case 8, 16, 32:
		default:
			return nil, refuse(ReasonUnsupportedPixels, "data set %d has %d bits allocated", i, info.BitsAllocated)
		}
		infos[i] = info
	}
	return infos, nil
}

// frames reads the frames of a stack in stack order as physical values,
// holding the decoded pixels of one data set at a time: a series of single
// frames is read a frame at a time, and a multi-frame image whole.
type frames struct {
	series []*dataset.Dataset
	infos  []*dataset.PixelDataInfo
	source int
	pixels []byte
}

// physical returns frame index of data set source as physical values (the
// stored value with Bits Stored and Pixel Representation applied, then
// Rescale Slope and Intercept), and its stored values as integers when
// stored is not nil.
func (f *frames) physical(source, index int, out []float32, stored []int64) error {
	if f.pixels == nil || f.source != source {
		f.pixels = nil
		px, err := f.series[source].DecodedPixelData()
		if err != nil {
			return refuse(ReasonPixelsUnreadable, "data set %d: %v", source, err)
		}
		f.pixels, f.source = px, source
	}
	info := f.infos[source]
	size := info.BytesPerFrame
	if size <= 0 || len(out)*info.BitsAllocated/8 != size || (index+1)*size > len(f.pixels) {
		return refuse(ReasonPixelsUnreadable, "data set %d: frame %d is not in its %d bytes of pixels", source, index, len(f.pixels))
	}
	frame := f.pixels[index*size : (index+1)*size]
	slope, intercept := info.RescaleSlope, info.RescaleIntercept
	if slope == 0 {
		slope = 1
	}
	bits := info.BitsStored
	if bits <= 0 || bits > info.BitsAllocated {
		bits = info.BitsAllocated
	}
	width := info.BitsAllocated / 8
	mask := uint64(1)<<bits - 1
	signed := info.PixelRepresentation == 1
	for p := range out {
		var raw uint64
		for b := range width {
			raw |= uint64(frame[p*width+b]) << (8 * b)
		}
		raw &= mask
		v := int64(raw) // #nosec G115 -- raw holds at most 32 bits once masked to Bits Stored.
		if signed && raw&(uint64(1)<<(bits-1)) != 0 {
			v -= int64(1) << bits
		}
		if stored != nil {
			stored[p] = v
		}
		out[p] = float32(float64(v)*slope + intercept)
	}
	return nil
}

// assemble reads a series into a head, or says why it is not one.
func assemble(ctx context.Context, series []*dataset.Dataset) (*head, error) {
	modality, r := scope(series)
	if r != nil {
		return nil, r
	}
	v, r := assembled(series)
	if r != nil {
		return nil, r
	}
	if r := extentOf(v); r != nil {
		return nil, r
	}
	infos, r := pixelsOf(series)
	if r != nil {
		return nil, r
	}
	h := &head{modality: modality, volume: v, toPatient: stackAffine(v), infos: infos, fills: make([]int64, len(series))}
	// The fill is known from the attributes, so a series whose pixels cannot
	// hold it is turned down before any pixel is read.
	for source, info := range infos {
		fill, err := fillOf(modality, info, source)
		if err != nil {
			return nil, err
		}
		h.fills[source] = fill
	}
	spacing := [3]float64{v.PixelSpacing[1], v.PixelSpacing[0], v.Spacing}
	n := [3]int{v.Columns, v.Rows, len(v.Frames)}
	p := newPooler(n, spacing, workingSpacing)
	reader := &frames{series: series, infos: infos}
	plane := make([]float32, v.Rows*v.Columns)
	for k, frame := range v.Frames {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := reader.physical(frame.Source, frame.Index, plane, nil); err != nil {
			return nil, err
		}
		p.addPlane(k, plane)
	}
	working, ok := p.result(h.toPatient)
	if !ok {
		return nil, refuse(ReasonMissingGeometry, "the stack's geometry cannot be inverted")
	}
	h.working = working
	return h, nil
}
