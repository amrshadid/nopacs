// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/naming"
)

// SeriesRun is the run number a series' label was given: the number of
// the series among those of its study whose labels are Base with their own
// number in place of naming.RunMark.
type SeriesRun struct {
	// Base is the series' label with naming.RunMark where its run number
	// is; empty for no run.
	Base string
	// Number is its run number, from 1; zero for no run.
	Number int64
}

// IsZero reports whether the series has no run.
func (r SeriesRun) IsZero() bool { return r.Base == "" && r.Number == 0 }

// Validate returns an Invalid error unless the run is none, or a base
// that holds naming.RunMark once and is no longer than a label, with a
// number from 1.
func (r SeriesRun) Validate() error {
	if r.IsZero() {
		return nil
	}
	if r.Number < 1 || len(r.Base) > MaxRunBaseLength || strings.Count(r.Base, naming.RunMark) != 1 {
		return invalid("a series' run is a base holding " + naming.RunMark + " once, with a number from 1")
	}
	return nil
}

// MaxRunBaseLength is the longest SeriesRun.Base: a label's longest
// (label.MaxLength) with the mark in place of the shortest number.
const MaxRunBaseLength = 128 + len(naming.RunMark)

// ValidateVisitReservation returns an Invalid error unless the patient
// label is a label and the study's UID a UID: what ReserveVisit is given.
func ValidateVisitReservation(patientLabel, studyUID string) error {
	if err := ValidateLabel("patient", patientLabel); err != nil {
		return err
	}
	return validateUID("Study Instance UID", studyUID)
}

// ValidateRunReservation returns an Invalid error unless the UIDs are UIDs
// and the base a SeriesRun's: what ReserveRun is given.
func ValidateRunReservation(studyUID, base, seriesUID string) error {
	if err := validateUID("Study Instance UID", studyUID); err != nil {
		return err
	}
	if err := validateUID("Series Instance UID", seriesUID); err != nil {
		return err
	}
	return SeriesRun{Base: base, Number: 1}.Validate()
}

// RunOf returns the run a series label holds when it is base with a
// number in place of naming.RunMark, that number written with at least its
// digits (padded with zeros to a width or not); false when the label is
// not of the base, or holds another number.
func RunOf(seriesLabel string, r SeriesRun) bool {
	before, after, ok := strings.Cut(r.Base, naming.RunMark)
	if !ok || r.Number < 1 || len(seriesLabel) < len(before)+len(after)+1 ||
		!strings.HasPrefix(seriesLabel, before) || !strings.HasSuffix(seriesLabel, after) {
		return false
	}
	digits := seriesLabel[len(before) : len(seriesLabel)-len(after)]
	var n int64
	for i := 0; i < len(digits); i++ {
		c := digits[i]
		if c < '0' || c > '9' || n > (1<<62)/10 {
			return false
		}
		n = n*10 + int64(c-'0')
	}
	return n == r.Number
}

// NamingCounters gives the numbers a naming rule's counters place in
// labels ({@visit} and {@run}, naming.Counters). Each number is reserved
// before the labels that hold it are made and before the files' metadata
// that records it is written, so it is known before the commit that
// archives them; the commit then takes the number reserved. A number once
// reserved is never given again, though the files it was reserved for are
// held and never archived: a gap is the price of never giving two studies
// or two series one number.
type NamingCounters interface {
	// ReserveVisit returns the visit number of the study: the number the
	// catalog holds for it, or the one reserved for it before, or else
	// the patient's next, one more than the highest any study of the
	// patient (by folded label) holds or was reserved, which it reserves.
	// Reservations of one patient at once are serialized, so two studies
	// never take one number.
	ReserveVisit(ctx context.Context, patientLabel, studyUID string) (int64, error)
	// ReserveRun returns the run number of the series among its study's
	// series of the base: the one reserved for it before with this base,
	// or the one the catalog holds for it with this base, or else the
	// next, one more than the highest any series of the study with this
	// base holds or was reserved, which it reserves. Bases are compared in
	// folded case (label.Fold), as labels are unique by it. A series
	// reserved before under another base is given a number under this one
	// too: its label is made again only when it is not in the catalog yet.
	ReserveRun(ctx context.Context, studyUID, base, seriesUID string) (int64, error)
	// ReservedRun returns the run last reserved for the series, the zero
	// SeriesRun for none.
	ReservedRun(ctx context.Context, seriesUID string) (SeriesRun, error)
}
