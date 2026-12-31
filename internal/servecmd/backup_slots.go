// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/core/walltime"
)

// backupPlan is when scheduled backups are due: at one time of day, in one
// zone, every days days.
type backupPlan struct {
	days int
	at   settings.ClockTime
	zone *time.Location
}

// due returns the slot a backup is due for at now, zero when none is. last
// is the slot of the last scheduled backup, zero when there was none.
//
// A slot is the instant the plan's time of day falls at on a calendar day of
// its zone. The days follow last by whole intervals, counted on the
// calendar, not in hours, so a day of 23 or 25 hours moves nothing. Of
// several slots missed (the server was down) only the latest is due: the
// backups of the others would hold the same. The day of last itself counts
// when its slot is later than last, as when the time was moved from 02:00
// to 22:00 since. With no last, the latest slot that has passed is due, so
// the first backup is made as soon as backups are scheduled.
func (p backupPlan) due(now, last time.Time) time.Time {
	today := walltime.DayOf(now.In(p.zone))
	if last.IsZero() {
		slot := p.on(today)
		if slot.After(now) {
			slot = p.on(today.AddDate(0, 0, -1))
		}
		return slot
	}
	first := walltime.DayOf(last.In(p.zone))
	for k := int(today.Sub(first)/(24*time.Hour)) / p.days; k >= 0; k-- {
		slot := p.on(first.AddDate(0, 0, k*p.days))
		if !slot.After(last) {
			break
		}
		if !slot.After(now) {
			return slot
		}
	}
	return time.Time{}
}

// on returns the instant the plan's time of day falls at on day
// (walltime.DayOf), one instant however often it is computed, as it names
// the backup (walltime.On).
func (p backupPlan) on(day time.Time) time.Time { return walltime.On(day, p.at, p.zone) }
