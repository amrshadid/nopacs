// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/volume"
)

// Outcome is what Decide decided for a series.
type Outcome string

// The outcomes.
const (
	// Defaced is a series whose face is to be filled: the Plan's Edits say
	// where.
	Defaced Outcome = "defaced"
	// Refused is a series that is not defaced: the Plan's Reason says why.
	Refused Outcome = "refused"
)

// The fill values, physical: MR's background is no signal, and CT's is air,
// -1000 Hounsfield units (PS3.3 C.8.2.1.1.4 for CT's rescale to HU). Each is
// turned into the stored value of every data set through its own Rescale
// Slope and Intercept (dataset.PixelDataInfo.StoredValue).
const (
	fillMR = 0.0
	fillCT = -1000.0
)

// minHeadVoxels is how many voxels of 2 mm a head outline has to hold: a
// fist-sized blob, 8 cm³, is not a head.
const minHeadVoxels = 1000

// maxHeadShare is the greatest share of the field of view a head outline may
// fill: a head is near an ellipsoid, about half of the box around it, and
// even a tight field of view leaves air at its corners. An outline that
// fills more is not a head standing out from its background.
const maxHeadShare = 0.9

// Options are what Decide may be given beside the series.
type Options struct {
	// Template is the head to fit; nil is the embedded MNI template.
	Template *Template
}

// Edit is a change to one data set of the series: its frames' pixels under
// Masks filled with Fill, a stored value. An image whose frames store the
// background as different values, each having its own Rescale Slope and
// Intercept (PS3.3 C.7.6.16.2.9), has one Edit for each value.
type Edit struct {
	// Source is the data set's index in the series given to Decide.
	Source int
	// Fill is the stored value the masked pixels take.
	Fill int64
	// Masks are the runs of pixels to fill, one mask per frame that has any,
	// in the shape go-dicom's redaction takes.
	Masks []dataset.PixelMask
}

// Plan is what Decide found for a series: defaced with the edits that do
// it, or refused with the reason, and what was measured either way.
type Plan struct {
	Outcome Outcome
	// Reason is why the series was refused, and Detail what was found;
	// both empty when it is defaced.
	Reason Reason
	Detail string
	// Modality is MR or CT; empty when the series was refused before it
	// was read.
	Modality string
	// Template names the template the mask came from.
	Template string
	// Transform maps the series' patient coordinates to the template's, as
	// the fit found it; zero when no fit was made.
	Transform Affine
	// Measures are what was measured of the fit and the mask.
	Measures Measures
	// Padding is the series' Pixel Padding Value, reported: the fill is the
	// background value, not the padding, which a viewer may show as
	// transparent.
	Padding *volume.PixelPadding
	// Edits are the changes, by the data set's index in the series, then by
	// fill. A data set with no masked pixel has none.
	Edits []Edit
}

// Decide finds the face in a head MR or CT series and plans its removal: it
// assembles the series into a volume, fits the template to it, carries the
// template's face mask to every frame, and judges the fit, the mask and what
// the mask leaves. A series that is not a head volume, or whose fit, mask or
// result fails the gate, is Refused with its Reason. The series is not
// changed: Apply does that.
//
// The same series gives the same plan, byte for byte, on every machine
// (logOf says what that takes).
// The error is ctx's, when it is done, or a template that cannot be read.
func Decide(ctx context.Context, series []*dataset.Dataset, options Options) (*Plan, error) {
	tpl := options.Template
	if tpl == nil {
		var err error
		if tpl, err = Embedded(); err != nil {
			return nil, err
		}
	}
	plan := &Plan{Template: TemplateName}
	refused := func(err error) (*Plan, error) {
		var r *refusal
		if !errors.As(err, &r) {
			return nil, err
		}
		plan.Outcome, plan.Reason, plan.Detail, plan.Edits = Refused, r.reason, r.detail, nil
		return plan, nil
	}

	h, err := assemble(ctx, series)
	if err != nil {
		return refused(err)
	}
	plan.Modality, plan.Padding = h.modality, h.volume.Padding

	lo, hi := percentiles(h.working, 0.005, 0.995)
	if !(hi > lo) {
		return refused(refuse(ReasonNoHead, "the volume holds one value; nothing stands out from the background"))
	}
	seriesHead, among := outline(h.modality, h.working)
	voxels := 0
	for _, set := range seriesHead {
		if set {
			voxels++
		}
	}
	if voxels < minHeadVoxels {
		return refused(refuse(ReasonNoHead, "the head outline holds %d voxels of 2 mm; at least %d", voxels, minHeadVoxels))
	}
	if float64(voxels) > maxHeadShare*float64(len(seriesHead)) {
		return refused(refuse(ReasonNoHead, "the head outline fills %d of the %d voxels; a head has background around it",
			voxels, len(seriesHead)))
	}
	cf, ok := anchorOf(h.working, seriesHead)
	if !ok {
		return refused(refuse(ReasonNoHead, "no plane across the top of the head holds %d voxels", vertexMinVoxels))
	}
	ct, ok := anchorOf(tpl.intensity, tpl.headOutline())
	if !ok {
		return nil, errors.New("deface: the template has no head outline")
	}
	fixed := h.working
	if among {
		fixed = airOutside(fixed, seriesHead, lo)
	}
	// shape is what a map to the template makes of the head's shape.
	shape := func(m Affine) Measures {
		var out Measures
		if d := m.det(); d != 0 {
			out.VolumeScale = 1 / d
		}
		out.Stretch = m.stretch()
		overlaps(h, seriesHead, tpl, m, &out)
		return out
	}
	f, err := register(ctx, fixed, seriesHead, tpl, cf, ct, lo, hi, func(m Affine) bool { return judgeShape(shape(m)) == nil })
	if err != nil {
		return nil, err
	}
	plan.Transform = f.m
	plan.Measures = shape(f.m)
	m := &plan.Measures
	m.Similarity, m.Evaluations = f.similarity, f.evaluations
	m.Turn, m.Within, m.Margin, m.Agreement = f.m.turn(), f.within, f.margin, f.agreement
	if r := judgeFit(*m); r != nil {
		return refused(r)
	}
	surfaces(h.working, seriesHead, tpl, f.m, m)
	if r := judgeSize(*m, child(series)); r != nil {
		return refused(r)
	}
	toSeries, ok := f.m.inverse()
	if !ok {
		return refused(refuse(ReasonFitTooPoor, "the fit flattens space"))
	}
	toStack, ok := h.toPatient.inverse()
	if !ok {
		return refused(refuse(ReasonMissingGeometry, "the stack's geometry cannot be inverted"))
	}
	m.MaskInView = maskInView(h, tpl, toSeries.then(toStack))

	edits, err := masks(ctx, h, series, tpl, h.toPatient.then(f.m).then(tpl.face.toIndex), m)
	if err != nil {
		return refused(err)
	}
	if r := judgeMask(*m); r != nil {
		return refused(r)
	}
	// After the mask: a head that has no face is one whose mask lies on air,
	// and its surface is off for that reason.
	if r := judgeSurface(*m); r != nil {
		return refused(r)
	}
	residue(h, seriesHead, tpl, f.m, edits, m)
	if r := judgeResidue(*m); r != nil {
		return refused(r)
	}
	plan.Outcome, plan.Edits = Defaced, edits
	return plan, nil
}

// fillOf is the stored value a data set of the series is filled with.
func fillOf(modality string, info *dataset.PixelDataInfo, source int) (int64, error) {
	physical := fillMR
	if modality == "CT" {
		physical = fillCT
	}
	v, err := info.StoredValue(physical)
	if err != nil {
		return 0, refuse(ReasonFillNotRepresentable, "data set %d: %v", source, err)
	}
	return v, nil
}

// maskWorkers is how many goroutines place the mask, each its own frames.
const maskWorkers = 4

// placedMask is the mask's runs in one frame and what they cover (frameMask).
type placedMask struct {
	runs            []dataset.PixelRun
	masked, inBrain int64
}

// masks carries the face mask to every frame of the stack, through
// toTemplate (a stack pixel to the template's voxel indexes), and counts what
// it covers into m.
func masks(ctx context.Context, h *head, series []*dataset.Dataset, tpl *Template, toTemplate Affine,
	m *Measures) ([]Edit, error) {
	v := h.volume
	reader := &frames{series: series, infos: h.infos}
	plane := make([]float32, v.Rows*v.Columns)
	stored := make([]int64, v.Rows*v.Columns)
	type key struct {
		source int
		fill   int64
	}
	byKey := map[key]*Edit{}
	var order []key
	// The clearance from the brain is kept from each voxel's nearest point:
	// its center is what is tested, and a thick slice reaches farther. The
	// reach is the voxel's box, by the distance between slices; a thickness
	// declared beyond it only sets the CT clearance and the ears, so a
	// header's thickness never moves an MR's fill away from the face.
	clearance := brainClearance(h.modality, h.depth) + voxelReach(toTemplate, tpl.face.spacing())
	thick := h.depth > thickSlice
	m.SliceDepth, m.Clearance = h.depth, clearance
	placed := make([]placedMask, len(v.Frames))
	var wg sync.WaitGroup
	for worker := range maskWorkers {
		wg.Go(func() {
			for k := worker; k < len(placed) && ctx.Err() == nil; k += maskWorkers {
				f := &placed[k]
				f.runs, f.masked, f.inBrain = frameMask(tpl, toTemplate, clearance, thick, k, v.Rows, v.Columns)
			}
		})
	}
	wg.Wait()
	for k, frame := range v.Frames {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		at := key{frame.Source, h.fills[k]}
		runs := placed[k].runs
		m.VoxelsMasked += placed[k].masked
		m.VoxelsInBrain += placed[k].inBrain
		if len(runs) == 0 {
			continue
		}
		if err := reader.physical(frame.Source, frame.Index, plane, stored); err != nil {
			return nil, err
		}
		m.VoxelsChanged += changedIn(runs, stored, v.Columns, at.fill)
		edit := byKey[at]
		if edit == nil {
			edit = &Edit{Source: at.source, Fill: at.fill}
			byKey[at] = edit
			order = append(order, at)
		}
		edit.Masks = append(edit.Masks, dataset.PixelMask{Frame: frame.Index, Runs: runs})
	}
	slices.SortFunc(order, func(a, b key) int {
		return cmp.Or(cmp.Compare(a.source, b.source), cmp.Compare(a.fill, b.fill))
	})
	edits := make([]Edit, 0, len(order))
	for _, at := range order {
		edits = append(edits, *byKey[at])
	}
	return edits, nil
}
