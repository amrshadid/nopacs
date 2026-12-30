// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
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
	today := dayOf(now.In(p.zone))
	if last.IsZero() {
		slot := p.on(today)
		if slot.After(now) {
			slot = p.on(today.AddDate(0, 0, -1))
		}
		return slot
	}
	first := dayOf(last.In(p.zone))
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

// dayOf returns the calendar day t shows, as midnight UTC of that day, in
// which days are added and counted free of any zone's changes.
func dayOf(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// on returns the instant the plan's time of day falls at on day (dayOf), by
// the rule of RFC 5545 3.3.5 for a time a change of the zone's offset
// touches: one that comes twice, as clocks go back, is the first of the two;
// one that never comes, as they go forward, is read with the offset before
// the change, so 02:30 on a day that goes from 02:00 to 03:00 is 03:30.
// time.Date promises neither (it does not say which of the two it gives),
// and a slot must be one instant however often it is computed, as it names
// the backup.
func (p backupPlan) on(day time.Time) time.Time {
	wall := day.Add(time.Duration(p.at.Hour)*time.Hour + time.Duration(p.at.Minute)*time.Minute)
	// The offsets in force a day either side of it hold the one before and
	// the one after any change near it.
	before, after := offsetAt(wall.Add(-24*time.Hour), p.zone), offsetAt(wall.Add(24*time.Hour), p.zone)
	// The earlier instant comes of the greater offset.
	for _, offset := range []time.Duration{max(before, after), min(before, after)} {
		if at := wall.Add(-offset); offsetAt(at, p.zone) == offset {
			return at
		}
	}
	return wall.Add(-before)
}

// offsetAt returns how far ahead of UTC the zone stands at t.
func offsetAt(t time.Time, zone *time.Location) time.Duration {
	_, seconds := t.In(zone).Zone()
	return time.Duration(seconds) * time.Second
}
