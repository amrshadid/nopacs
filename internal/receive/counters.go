// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/naming"
)

// storeCounters gives a naming rule's counters ({@visit}, {@run}) the
// numbers the tenant's store reserves for one series of a study
// (tenant.NamingCounters), or 1 for a counter whose number is not to be
// reserved: a step that makes a label only to see whether it can be made,
// or makes only the labels above it, reserves nothing for it, so a series
// held or a label thrown away leaves no gap.
type storeCounters struct {
	visit func(patient string) (int64, error)
	run   func(base string) (int64, error)
}

// Visit implements naming.Counters.
func (c storeCounters) Visit(patient string) (int64, error) { return c.visit(patient) }

// Run implements naming.Counters.
func (c storeCounters) Run(base string) (int64, error) { return c.run(base) }

// What a step reserves of the numbers a series' labels hold.
const (
	// reserveNone reserves nothing: every counter is 1.
	reserveNone = iota
	// reserveVisit reserves the study's visit number: the identify step,
	// which makes the patient and study labels.
	reserveVisit
	// reserveBoth reserves the visit and the series' run number: the
	// archive step, which makes the series label it writes.
	reserveBoth
)

// counters returns the counters of series seriesUID of study studyUID,
// reserving what reserve says.
func (p *Pipeline) counters(ctx context.Context, studyUID, seriesUID string, reserve int) naming.Counters {
	one := naming.FixedCounters{}
	c := storeCounters{visit: one.Visit, run: one.Run}
	if reserve >= reserveVisit {
		c.visit = func(patient string) (int64, error) { return p.store.ReserveVisit(ctx, patient, studyUID) }
	}
	if reserve >= reserveBoth {
		c.run = func(base string) (int64, error) { return p.store.ReserveRun(ctx, studyUID, base, seriesUID) }
	}
	return c
}
