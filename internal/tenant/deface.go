// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"math"
	"slices"
	"strings"
)

// DefaceMode is whether head MR and CT series have their face and ears
// removed at reception, as the tenant's setting `deface`, a receiver and an
// archive rule say it. Its text is what a store keeps.
type DefaceMode string

// The modes.
const (
	// DefaceFollow follows the level above: an archive rule follows its
	// receiver, a receiver its tenant. Never the tenant's own value.
	DefaceFollow DefaceMode = ""
	// DefaceOff archives every series as it comes.
	DefaceOff DefaceMode = "off"
	// DefaceOn defaces each head volume that can be; one that cannot is
	// archived as it came, with the reason recorded (SeriesDefacing).
	DefaceOn DefaceMode = "on"
	// DefaceRequired defaces each head volume, and holds one that cannot
	// be (QuarantineDefaceFailed), never archiving it with a face.
	DefaceRequired DefaceMode = "required"
)

// FieldDeface is the receiver field that sets Receiver.Deface.
const FieldDeface ReceiverField = "deface"

// Valid reports whether m is one of the modes, DefaceFollow among them.
func (m DefaceMode) Valid() bool {
	switch m {
	case DefaceFollow, DefaceOff, DefaceOn, DefaceRequired:
		return true
	}
	return false
}

// Below reports whether m lowers what a tenant whose setting is tenantMode
// asks: a receiver or rule that turns defacing off, or to on, where the
// tenant requires it. Turning it down there is a decision the installation's
// admin makes, not the tenant's, since the tenant's own setting is set by
// the installation.
func (m DefaceMode) Below(tenantMode DefaceMode) bool {
	if tenantMode != DefaceRequired {
		return false
	}
	return m == DefaceOff || m == DefaceOn
}

// DefaceLevel is the defacing choice of a receiver or an archive rule: its
// mode, and whether an admin of the installation set it.
type DefaceLevel struct {
	Mode DefaceMode
	// ByInstallation says an admin of the installation set Mode.
	ByInstallation bool
}

// Decides reports whether l names a mode that stands whatever the tenant's
// setting is: required, or a mode an admin of the installation set. Any
// other mode it names gives way to the tenant's required (EffectiveDeface).
func (l DefaceLevel) Decides() bool {
	return l.Mode == DefaceRequired || (l.ByInstallation && l.Mode.Valid() && l.Mode != DefaceFollow)
}

// EffectiveDeface returns the mode a series is defaced by: its archive
// rule's when the rule names one, else its receiver's when it names one,
// else the tenant's; DefaceOff when none says. The tenant's required is a
// floor: a rule's or receiver's off or on below it counts only when an
// admin of the installation set it (DefaceLevel.ByInstallation), since only
// they set the tenant's setting. A mode a tenant's admin set while the
// tenant did not require defacing would otherwise keep overriding the
// requirement the installation set later.
func EffectiveDeface(tenantMode DefaceMode, receiver, rule DefaceLevel) DefaceMode {
	for _, l := range []DefaceLevel{rule, receiver} {
		if l.Mode == DefaceFollow || !l.Mode.Valid() {
			continue
		}
		if tenantMode == DefaceRequired && !l.Decides() {
			return DefaceRequired
		}
		return l.Mode
	}
	if tenantMode != DefaceFollow && tenantMode.Valid() {
		return tenantMode
	}
	return DefaceOff
}

// ReceiverDeface is the defacing choice of receiver r.
func ReceiverDeface(r Receiver) DefaceLevel {
	return DefaceLevel{Mode: r.Deface, ByInstallation: r.DefaceByInstallation}
}

// RouteDeface is the defacing choice of the archive rule route records.
func RouteDeface(r ReceptionRoute) DefaceLevel {
	return DefaceLevel{Mode: r.Deface, ByInstallation: r.DefaceByInstallation}
}

// validateDeface returns an Invalid error unless m can be kept on a
// receiver or rule.
func validateDeface(at string, m DefaceMode) error {
	if !m.Valid() {
		return invalid(at + ": defacing is off, on or required, or empty to follow the level above")
	}
	return nil
}

// DefaceCauses are the fixed words a deface_failed record names under
// "cause": each reason the defacing engine turns down a head volume for
// (a stack it cannot assemble, a head it cannot tell from what lies around
// it, a fit too poor, a head outside the sizes and ages it is proven on, a
// mask off the face or in the brain, a face left after the fill, pixels it
// cannot read or fill, a series too large to hold),
// localizer for a scout image that may show the profile of a face,
// unwritable for defaced data sets that cannot be written as files again,
// contours_reference_defaced for an RT Structure Set whose contours
// reference a defaced series (its body outline draws the face),
// contours_unreadable for one whose references cannot be checked (none
// readable as a series, or more than one lookup reads),
// awaiting_series for a part of a series too short to be a volume yet, and
// partly_defaced for a part that would leave a series with some instances
// defaced and others not. not_a_head (a part that cannot show a face, or a
// series in which no head was found), and a localizer that names a part of
// the body away from the head, are never the cause of a hold: they are the reasons a
// series' record names when defacing looked at it and left it as it came.
// partly_defaced is also the reason a series'
// record names when its instances are archived so (SeriesDefacing), and
// released_undefaced the reason of a series whose files an admin of the
// installation released to be archived with their face (Release.Undefaced).
var DefaceCauses = []string{"missing_geometry", "mixed_geometry", "duplicate_position", "gap", "uneven_spacing", "tilt",
	"too_large", "partial_head", "unsupported_pixels", "pixels_unreadable", "no_head",
	DefaceCauseHeadNotFound,
	"fit_too_poor",
	DefaceCauseOutsideProvenSize,
	"mask_outside_head", "mask_in_brain",
	"face_left",
	"fill_not_representable", DefaceCauseUnwritable, DefaceCauseContours, DefaceCauseContoursUnreadable,
	"no_slices", "not_a_head", DefaceCauseLocalizer, "not_a_volume", DefaceCauseAwaiting, DefaceCausePartly, DefaceCauseReleasedUndefaced,
	DefaceCauseAwaitingReferenced}

// DefaceCauseAwaitingReferenced is the cause of an RT Structure Set held
// where defacing is required because a series its contours are drawn on
// (PS3.3 C.8.8.5) is not archived yet, or has images still held: whether that series is defaced, and
// so whether the contours draw a face it no longer has, is not known. The
// hold's "series_instance_uid" detail names the series; the reception that
// brings it takes the contours in (DefaceGathers) and decides them after it.
const DefaceCauseAwaitingReferenced = "awaiting_referenced_series"

// DefaceCauseReleasedUndefaced is the reason a series' record names when
// its files were archived with their face because an admin of the
// installation released them so (Release.Undefaced). It is never the cause
// of a hold.
const DefaceCauseReleasedUndefaced = "released_undefaced"

// DefaceCauseContoursUnreadable is the cause of an RT Structure Set held
// where defacing is required because the series its contours are drawn on
// cannot be checked: its references cannot be read, name no valid Series
// Instance UID, or are more than one lookup reads (PS3.3 C.8.8.5). Whether
// they draw a face a defaced series lost is not known, so it is not
// archived.
const DefaceCauseContoursUnreadable = "contours_unreadable"

// DefaceCauseLocalizer is the cause of a localizer (Image Type LOCALIZER, a
// scout image) held where defacing is required because it may show a face,
// and the reason of a series archived whose only judged images are such: no
// template fits one plane, and a sagittal one shows the profile.
const DefaceCauseLocalizer = "localizer"

// DefaceCauseContours is the cause of an RT Structure Set held because it
// references a defaced series.
const DefaceCauseContours = "contours_reference_defaced"

// DefaceCauseAwaiting is the cause of a part of a head MR or CT series held
// where defacing is required because, alone, it is too short to be a volume
// (or its slices too far apart): the rest of the series, when it comes, is
// decided with it as one volume (DefaceGathers).
const DefaceCauseAwaiting = "awaiting_series"

// DefaceCausePartly is the cause of a part held where defacing is required
// because archiving it would leave its series partly defaced, and the reason
// a series' record names when it holds defaced and undefaced instances.
const DefaceCausePartly = "partly_defaced"

// DefaceGathers reports whether a file held deface_failed for cause is taken
// up again, with the series' other held parts, when a later reception of
// its series comes: every cause a later part could change, which is every
// cause of a series' images. An RT Structure Set held for its contours is
// not: its series is its own, and it stays held while its images stay
// defaced; nor is one whose references cannot be read, since the same bytes
// give the same references, and taking it up again would only hold it again
// and audit each round. A localizer is not either: it is judged by its own
// header, which no later part changes. One held awaiting the series it references is, by a
// reception of that series (its "series_instance_uid" detail) rather than
// its own.
func DefaceGathers(cause string) bool {
	switch cause {
	case DefaceCauseContours, DefaceCauseContoursUnreadable, DefaceCauseReleasedUndefaced, DefaceCauseLocalizer:
		return false
	}
	return slices.Contains(DefaceCauses, cause)
}

// DefaceCauseOutsideProvenSize is the cause of a head smaller than the
// smallest proven adult's, or of a patient whose age in the file is under
// the youngest proven.
const DefaceCauseOutsideProvenSize = "outside_proven_size"

// The causes a masked key reads in place of those that tell it a value of
// the file (MaskedDefaceCause). Each is the defacing engine's own word.
const (
	// MaskedCauseNotAVolume stands for DefaceCauseLocalizer and
	// DefaceCauseAwaiting.
	MaskedCauseNotAVolume = "not_a_volume"
	// MaskedCauseFitTooPoor stands for DefaceCauseOutsideProvenSize and
	// DefaceCauseHeadNotFound, and for itself.
	MaskedCauseFitTooPoor = "fit_too_poor"
)

// MaskedDefaceCause returns cause as one who may not see a file's values
// reads it: a masked key, and whoever reads an audit entry of the server's
// own, which is sealed as written and so cannot be masked when it is read.
//
//   - localizer tells the Image Type, and awaiting_series that the image is
//     a slice and no scout, or stands beside images of another modality:
//     both read not_a_volume, which is true of each.
//   - outside_proven_size tells that the patient is a child, or small:
//     Patient's Age is among the values de-identification removes (PS3.15
//     Table E.1-1). head_not_found_in_view tells that the field of view is
//     wide or that the Body Part Examined names another part than the head.
//     Both read fit_too_poor, the cause of every other head the template
//     cannot be trusted on.
//
// Any other cause says how removing the face went, and is itself.
func MaskedDefaceCause(cause string) string {
	switch cause {
	case DefaceCauseLocalizer, DefaceCauseAwaiting:
		return MaskedCauseNotAVolume
	case DefaceCauseOutsideProvenSize,
		DefaceCauseHeadNotFound:
		return MaskedCauseFitTooPoor
	}
	return cause
}

// DefaceCausesReadAs returns the other causes a masked key reads as cause
// (MaskedDefaceCause): what a filter by cause has to find for it beside that
// cause itself.
func DefaceCausesReadAs(cause string) []string {
	var out []string
	for _, c := range DefaceCauses {
		if c != cause && MaskedDefaceCause(c) == cause {
			out = append(out, c)
		}
	}
	return out
}

// DefaceCauseHeadNotFound is the cause of a series that may hold a head which
// cannot be told from what lies around it, or more than one.
const DefaceCauseHeadNotFound = "head_not_found_in_view"

// DefaceCauseUnwritable is the cause of a series whose defaced data sets
// cannot be written as files again.
const DefaceCauseUnwritable = "unwritable"

// QuarantineDefaceFailed is a file of a series its defacing setting
// requires defaced (DefaceRequired) that could not be: the reason under
// "cause" (DefaceCauses). Its bytes are kept; a release runs it again, and
// the setting may be lowered by the installation's admin for it.
const QuarantineDefaceFailed QuarantineReason = "deface_failed"

// SeriesDefacing is what defacing did to one series, kept with its archiving
// and answered with the series.
type SeriesDefacing struct {
	// Defaced says the face was removed.
	Defaced bool
	// Reason is why not, one of DefaceCauses; empty when defaced.
	Reason string
	// Method names the method and its version, as the series' files record
	// it in De-identification Method (0012,0063).
	Method string
	// HeadOverlap is the Dice overlap, 0 to 1, of the series' head outline
	// and the fitted template's.
	HeadOverlap float64
	// MaskInView is the share, 0 to 1, of the template's face the series'
	// field of view holds.
	MaskInView float64
	// VoxelsChanged counts the voxels set to the background.
	VoxelsChanged int64
}

// MaxDefacingMethod bounds the method's text: one value of VR LO, 64
// characters (PS3.5 6.2).
const MaxDefacingMethod = 64

// Validate returns an Invalid error unless d can be kept.
func (d SeriesDefacing) Validate() error {
	if d.Defaced != (d.Reason == "") {
		return invalid("a series' defacing names a reason exactly when it was not defaced")
	}
	if d.Reason != "" && !slices.Contains(DefaceCauses, d.Reason) {
		return invalid("a series' defacing names a reason defacing gives")
	}
	if d.Method == "" || len(d.Method) > MaxDefacingMethod || strings.ContainsAny(d.Method, "\\\x00\n\r") {
		return invalid("a series' defacing names its method in one value of at most 64 characters")
	}
	for _, v := range []float64{d.HeadOverlap, d.MaskInView} {
		if math.IsNaN(v) || v < 0 || v > 1 {
			return invalid("a series' defacing measures overlaps from 0 to 1")
		}
	}
	if d.VoxelsChanged < 0 {
		return invalid("a series' defacing counts no fewer than no voxels")
	}
	return nil
}

// SeriesDefacings reads what defacing did to the catalog's series, by Series
// Instance UID as the catalog holds it: the reception pipeline asks it
// whether an RT Structure Set references a defaced series, and whether a
// later part of a series was defaced before.
type SeriesDefacings interface {
	// SeriesDefacing returns the series' defacing, nil when the catalog
	// holds no record of it: not a CT or MR series, or one archived while
	// defacing was off or by a version that kept no record of the series it
	// left alone.
	SeriesDefacing(ctx context.Context, seriesUID string) (*SeriesDefacing, error)
	// SeriesDefacings returns the defacing of each series of seriesUIDs the
	// catalog holds a record of, by Series Instance UID: a page of series
	// read at once. At most MaxDefacingBatch UIDs.
	SeriesDefacings(ctx context.Context, seriesUIDs []string) (map[string]SeriesDefacing, error)
}

// DefacedModality reports whether defacing looks at the series of the
// Modality (0008,0060) m: CT and MR.
func DefacedModality(m string) bool { return m == "CT" || m == "MR" }

// MaxDefacingExamined bounds the series one page of ListSeries reads to
// find those without a record of defacing (SeriesFilter.WithoutDefacing).
const MaxDefacingExamined = 10 * MaxDefacingBatch

// MaxDefacingBatch bounds the series one SeriesDefacings reads: the
// largest page of series a catalog read answers.
const MaxDefacingBatch = 1000
