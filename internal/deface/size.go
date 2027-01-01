// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// minProvenScale is the smallest head, by VolumeScale, the removal was proven
// on: the heads of the public scans measure from 0.548 to 0.86, and a limit
// of 0.55 would have turned down the first, which is filled well. A child's
// face is smaller against the cranium, and lower, than the adult template
// scaled to the child's head has it, so a mask that passes every other
// measure may leave a part of the face, or reach the brain. Older children's
// heads are as large as a small adult's: the size alone does not find them.
const minProvenScale = 0.54

// provenAge is the age, in years, from which a patient's head is taken for an
// adult's: by then it has nearly its full size and proportions.
const provenAge = 13

// tagPatientAge is Patient's Age (0010,1010).
var tagPatientAge = tag.New(0x0010, 0x1010)

// judgeSize turns down a head smaller than the proven ones, and a child's.
// One reason and one text stand for both, and both are given at this one
// point after the fit, so that no answer says what the patient's age is.
func judgeSize(m Measures, child bool) *refusal {
	if m.VolumeScale < minProvenScale || child {
		return refuse(ReasonOutsideProvenSize, "the head is smaller than those the removal is proven on, by its size or by Patient's Age (0010,1010)")
	}
	return nil
}

// child reports whether a data set of the series gives its patient an age
// under provenAge. An age that is absent, as de-identification leaves most
// (PS3.15 Table E.1-1), or not well formed says nothing: an age adds caution
// and never takes any away.
func child(series []*dataset.Dataset) bool {
	for _, ds := range series {
		if youngerThan(textOf(ds, tagPatientAge), provenAge) {
			return true
		}
	}
	return false
}

// youngerThan reports whether age, an Age String, is of less than years: three
// digits and D, W, M or Y for days, weeks, months or years (PS3.5 6.2). Fewer
// digits are read too, as some programs leave out the leading zeros.
func youngerThan(age string, years int) bool {
	last := len(age) - 1
	if last < 1 || last > 3 {
		return false
	}
	n := 0
	for _, c := range age[:last] {
		if c < '0' || c > '9' {
			return false
		}
		n = 10*n + int(c-'0')
	}
	switch age[last] {
	case 'D':
		return n < years*365
	case 'W':
		return n < years*52
	case 'M':
		return n < years*12
	case 'Y':
		return n < years
	}
	return false
}
