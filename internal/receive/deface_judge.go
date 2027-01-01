// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/deface"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// scoutImage is a localizer among a series' images to put.
type scoutImage struct {
	// at is its index in puts.
	at int
	// face says it may be a picture of a face (deface.ScoutMayShowFace), which a
	// sagittal or coronal scout of a head is.
	face bool
}

// apartScouts splits the images of puts, whose data sets are sets, into the
// stack the engine judges as a volume, by index in sets, and the localizers
// among them (deface.IsLocalizer), which a scanner may file in the series
// of the scan they plan. One left in the stack turns the whole series down,
// so a head would be judged by its scout.
//
// mixed says the localizers stand beside a stack and the images are not all
// of one modality: no scan holds its scouts in another, so which of them
// the series is cannot be told, and it is judged whole, as the mixed series
// it is, not by its stack alone.
func apartScouts(images []int, sets []*dataset.Dataset) (stack []int, scouts []scoutImage, mixed bool) {
	modalities := map[string]bool{}
	for n, ds := range sets {
		m, _ := ds.GetTextValue(tagModality)
		modalities[strings.ToUpper(strings.Trim(m, " \x00"))] = true
		if deface.IsLocalizer(ds) {
			scouts = append(scouts, scoutImage{at: images[n], face: deface.ScoutMayShowFace(ds)})
		} else {
			stack = append(stack, n)
		}
	}
	return stack, scouts, len(stack) > 0 && len(scouts) > 0 && len(modalities) > 1
}

// tagModality is Modality (0008,0060).
var tagModality = tag.New(0x0008, 0x0060)

// keepMeasures gives rec, a series' new record, the measures of before,
// the record it replaces, when rec says partly_defaced for images archived
// as they came: the instances defaced before are still in the archive, and
// how they were defaced is not known from anything else.
func keepMeasures(rec, before *tenant.SeriesDefacing) {
	if before == nil || rec.Reason != tenant.DefaceCausePartly || rec.VoxelsChanged != 0 {
		return
	}
	rec.Method, rec.HeadOverlap, rec.MaskInView, rec.VoxelsChanged = before.Method, before.HeadOverlap, before.MaskInView, before.VoxelsChanged
}

// defaceVerdict is what becomes of images defacing judged: held for the
// cause hold, or archived (hold empty). record is the reason their series'
// record then names, "" for one that leaves the record as it is, or, with
// defaced, for a series recorded defaced.
type defaceVerdict struct {
	hold, record string
	defaced      bool
}

// judgeDefaced says what becomes of images the engine turned down for
// reason, or defaced (reason ""), under mode, on or required. face says they
// may show a face the engine is for (deface.Reason.Applies, or what a
// localizer's header says); a series labeled as another part does when a
// head was found in it. before is the series' record in the catalog and
// inCatalog whether the catalog holds the series at all.
//
// Whatever the reason, images archived with their face leave a record or
// join a series that has one, so a series without a record was never looked
// at: it was archived while defacing was off, or by a version that kept no
// record of what it left alone. For the same reason images outside the
// defacing's scope, and localizers, that join such a series leave it
// without one: a record of them would hide that its first instances were
// never judged. Any other reason says the series may be a head whose face
// was not removed, which is true of its first instances too.
//
// A record that names localizers alone gives way to what is found of the
// slices that come after them.
func judgeDefaced(mode tenant.DefaceMode, reason deface.Reason, face bool, before *tenant.SeriesDefacing, inCatalog bool) defaceVerdict {
	// The series as the catalog holds it: defaced whole, or with instances
	// archived with their face.
	wasDefaced := before != nil && before.Defaced
	required := mode == tenant.DefaceRequired
	switch {
	case reason == "" && inCatalog && !wasDefaced:
		return defaceVerdict{record: tenant.DefaceCausePartly}
	case reason == "":
		return defaceVerdict{defaced: true}
	case required && face:
		return defaceVerdict{hold: string(reason)}
	case required && reason == deface.ReasonNotAVolume:
		return defaceVerdict{hold: tenant.DefaceCauseAwaiting}
	case required && wasDefaced:
		return defaceVerdict{hold: tenant.DefaceCausePartly}
	case wasDefaced:
		// Images archived as they came into a defaced series.
		return defaceVerdict{record: tenant.DefaceCausePartly}
	case before == nil && inCatalog && (!face || reason == deface.ReasonLocalizer):
		return defaceVerdict{}
	case before == nil:
		return defaceVerdict{record: string(reason)}
	case before.Reason == tenant.DefaceCauseLocalizer && reason != deface.ReasonLocalizer:
		return defaceVerdict{record: string(reason)}
	case face && !deface.Reason(before.Reason).Applies():
		// A part that may show a face joins one judged outside the scope.
		return defaceVerdict{record: string(reason)}
	}
	return defaceVerdict{}
}
