// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"math"
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestEffectiveDefacePrecedence guards the order a series' defacing mode is
// chosen in: the archive rule's over the receiver's over the tenant's, each
// level that names none following the one above, and off when none names
// one. Without it a receiver's off would not override a tenant's required,
// nor a rule's required a receiver's off.
func TestEffectiveDefacePrecedence(t *testing.T) {
	by := func(m DefaceMode) DefaceLevel { return DefaceLevel{Mode: m, ByInstallation: true} }
	for _, c := range []struct {
		tenant         DefaceMode
		receiver, rule DefaceLevel
		want           DefaceMode
	}{
		{DefaceFollow, by(DefaceFollow), by(DefaceFollow), DefaceOff},
		{DefaceRequired, by(DefaceFollow), by(DefaceFollow), DefaceRequired},
		{DefaceRequired, by(DefaceOff), by(DefaceFollow), DefaceOff},
		{DefaceRequired, by(DefaceOff), by(DefaceOn), DefaceOn},
		{DefaceOff, by(DefaceOn), by(DefaceRequired), DefaceRequired},
		{DefaceOn, by(DefaceFollow), by(DefaceOff), DefaceOff},
		{DefaceOn, by(DefaceMode("bogus")), by(DefaceFollow), DefaceOn},
	} {
		if got := EffectiveDeface(c.tenant, c.receiver, c.rule); got != c.want {
			t.Errorf("tenant %q, receiver %+v, rule %+v: %q, want %q", c.tenant, c.receiver, c.rule, got, c.want)
		}
	}
}

// TestEffectiveDefaceRequiredIsAFloor guards the tenant's required as a
// floor: a receiver's or rule's off or on that no admin of the installation
// set gives way to it, one an admin of the installation set still counts,
// a rule's or receiver's required stands without the mark, and below a
// tenant that does not require defacing an unmarked mode counts as it is.
// Without the floor a receiver set off while the tenant was off keeps
// archiving faces after the installation requires defacing.
func TestEffectiveDefaceRequiredIsAFloor(t *testing.T) {
	plain := func(m DefaceMode) DefaceLevel { return DefaceLevel{Mode: m} }
	by := func(m DefaceMode) DefaceLevel { return DefaceLevel{Mode: m, ByInstallation: true} }
	for _, c := range []struct {
		name           string
		tenant         DefaceMode
		receiver, rule DefaceLevel
		want           DefaceMode
	}{
		{"receiver off by a tenant's admin", DefaceRequired, plain(DefaceOff), plain(DefaceFollow), DefaceRequired},
		{"receiver on by a tenant's admin", DefaceRequired, plain(DefaceOn), plain(DefaceFollow), DefaceRequired},
		{"rule off by a tenant's admin", DefaceRequired, plain(DefaceFollow), plain(DefaceOff), DefaceRequired},
		{"rule off by a tenant's admin over a marked receiver", DefaceRequired, by(DefaceOff), plain(DefaceOff), DefaceRequired},
		{"receiver off by the installation", DefaceRequired, by(DefaceOff), plain(DefaceFollow), DefaceOff},
		{"rule on by the installation", DefaceRequired, plain(DefaceOff), by(DefaceOn), DefaceOn},
		{"rule required unmarked", DefaceOff, plain(DefaceOff), plain(DefaceRequired), DefaceRequired},
		{"tenant on, receiver off unmarked", DefaceOn, plain(DefaceOff), plain(DefaceFollow), DefaceOff},
	} {
		if got := EffectiveDeface(c.tenant, c.receiver, c.rule); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestDefaceGathers guards which held causes a later part of a series takes
// up again: every cause of a series' images, the parts awaiting the rest
// among them, and never an RT Structure Set held for its contours or for
// references it cannot read, a localizer, which no later part changes, nor a word defacing does not give. Without it a series' held parts would never
// be decided with the rest of the series.
func TestDefaceGathers(t *testing.T) {
	for _, c := range []string{DefaceCauseAwaiting, DefaceCausePartly, "not_a_volume", "gap", "fit_too_poor", "face_left", DefaceCauseOutsideProvenSize, DefaceCauseHeadNotFound, DefaceCauseUnwritable} {
		if !DefaceGathers(c) {
			t.Errorf("%q is not gathered", c)
		}
	}
	for _, c := range []string{DefaceCauseContours, DefaceCauseContoursUnreadable, DefaceCauseReleasedUndefaced, DefaceCauseLocalizer, "", "bored"} {
		if DefaceGathers(c) {
			t.Errorf("%q is gathered", c)
		}
	}
}

// TestDefaceBelowTheTenant guards what counts as turning defacing down: off
// or on where the tenant requires it, nothing where it does not, and never
// following or required. Without it the API could not tell which change is
// the installation admin's.
func TestDefaceBelowTheTenant(t *testing.T) {
	for _, c := range []struct {
		mode, tenant DefaceMode
		want         bool
	}{
		{DefaceOff, DefaceRequired, true},
		{DefaceOn, DefaceRequired, true},
		{DefaceFollow, DefaceRequired, false},
		{DefaceRequired, DefaceRequired, false},
		{DefaceOff, DefaceOn, false},
		{DefaceOff, DefaceOff, false},
	} {
		if got := c.mode.Below(c.tenant); got != c.want {
			t.Errorf("%q below %q: %v, want %v", c.mode, c.tenant, got, c.want)
		}
	}
}

// TestDefaceModesKept guards the modes a receiver, an archive rule and a
// route keep: each mode and the empty one taken, any other word Invalid,
// and an archive rule's mode carried into the route it chooses. Without the
// check a receiver could keep a mode the pipeline does not know, which it
// would read as off.
func TestDefaceModesKept(t *testing.T) {
	for _, m := range []DefaceMode{DefaceFollow, DefaceOff, DefaceOn, DefaceRequired} {
		if err := validateDeface("receiver.deface", m); err != nil {
			t.Errorf("%q: %v", m, err)
		}
	}
	if err := validateDeface("receiver.deface", "always"); fault.KindOf(err) != fault.Invalid {
		t.Errorf("an unknown mode: %v, want Invalid", err)
	}
	r := ChosenBy(3, ArchiveRule{Name: "heads", Storage: "main", Deface: DefaceOff, DefaceByInstallation: true})
	if r.Deface != DefaceOff || !r.DefaceByInstallation || r.IsZero() {
		t.Errorf("the route chosen keeps deface %q, by the installation %v", r.Deface, r.DefaceByInstallation)
	}
	if a := r.Archived(); !a.DefaceByInstallation {
		t.Error("a later arrival's route drops who set the rule's defacing")
	}
	if err := (ReceptionRoute{Deface: "always"}).Validate(); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a route with an unknown mode: %v, want Invalid", err)
	}
}

// TestSeriesDefacingValidate guards the record a series' defacing is kept
// as: a reason exactly when not defaced, a reason defacing gives, a method
// of one LO value, overlaps from 0 to 1 and no negative count. Without it a
// store would keep a record a reader cannot trust.
func TestSeriesDefacingValidate(t *testing.T) {
	good := SeriesDefacing{Defaced: true, Method: "NoPACs 0.2.0 defacing, MNI ICBM152 2009c", HeadOverlap: 0.98, MaskInView: 1, VoxelsChanged: 10}
	if err := good.Validate(); err != nil {
		t.Fatalf("a good record: %v", err)
	}
	for name, change := range map[string]func(*SeriesDefacing){
		"defaced with a reason":   func(d *SeriesDefacing) { d.Reason = "tilt" },
		"not defaced, no reason":  func(d *SeriesDefacing) { d.Defaced = false },
		"an unknown reason":       func(d *SeriesDefacing) { d.Defaced, d.Reason = false, "bored" },
		"no method":               func(d *SeriesDefacing) { d.Method = "" },
		"a method of two values":  func(d *SeriesDefacing) { d.Method = `a\b` },
		"a method too long":       func(d *SeriesDefacing) { d.Method = string(make([]byte, 65)) },
		"an overlap past one":     func(d *SeriesDefacing) { d.HeadOverlap = 1.5 },
		"an overlap not a number": func(d *SeriesDefacing) { d.MaskInView = math.NaN() },
		"a negative count":        func(d *SeriesDefacing) { d.VoxelsChanged = -1 },
	} {
		d := good
		change(&d)
		if err := d.Validate(); fault.KindOf(err) != fault.Invalid {
			t.Errorf("%s: %v, want Invalid", name, err)
		}
	}
	held := SeriesDefacing{Reason: DefaceCauseUnwritable, Method: good.Method}
	if err := held.Validate(); err != nil {
		t.Errorf("a record of a series not defaced: %v", err)
	}
}

// TestDefaceCausesAMaskedKeyReads guards the causes that tell a value of the
// file, as one who may not see those values reads them: each reads as another
// cause of the closed list, which reads as itself, and that one's filter finds
// it. Every other cause is itself. Without it such a reader learns that a
// patient is a child, what the series was labeled, or that a file is a scout.
func TestDefaceCausesAMaskedKeyReads(t *testing.T) {
	read := map[string]string{DefaceCauseLocalizer: "not_a_volume", DefaceCauseAwaiting: "not_a_volume",
		DefaceCauseHeadNotFound: "fit_too_poor", DefaceCauseOutsideProvenSize: "fit_too_poor"}
	for _, c := range DefaceCauses {
		want, other := read[c]
		if !other {
			want = c
		}
		got := MaskedDefaceCause(c)
		if got != want || !slices.Contains(DefaceCauses, got) || MaskedDefaceCause(got) != got {
			t.Errorf("%q reads %q, want %q", c, got, want)
		}
		if other != slices.Contains(DefaceCausesReadAs(got), c) {
			t.Errorf("%q is among the causes read as %q: %v", c, got, !other)
		}
	}
}
