// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// planOf returns the plan of a backup every days days at hour:minute in the
// zone named.
func planOf(t *testing.T, days, hour, minute int, zone string) backupPlan {
	t.Helper()
	loc, err := settings.ParseBackupZone(zone)
	if err != nil {
		t.Fatal(err)
	}
	return backupPlan{days: days, at: settings.ClockTime{Hour: hour, Minute: minute}, zone: loc}
}

// instant reads a time written in RFC 3339.
func instant(t *testing.T, v string) time.Time {
	t.Helper()
	if v == "" {
		return time.Time{}
	}
	at, err := time.Parse(time.RFC3339, v)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// TestBackupSlotOnAClockChange guards the instant of a slot on the days
// clocks change, by the rule of RFC 5545 3.3.5: a time that never comes is
// as much later as the clocks moved, and one that comes twice is the first.
func TestBackupSlotOnAClockChange(t *testing.T) {
	for _, c := range []struct {
		name, zone   string
		hour, minute int
		day, want    string
	}{
		{"an ordinary day", "Europe/Paris", 2, 30, "2026-01-15", "2026-01-15T01:30:00Z"},
		{"missing, east of Greenwich", "Europe/Paris", 2, 30, "2026-03-29", "2026-03-29T01:30:00Z"},
		{"twice, east of Greenwich", "Europe/Paris", 2, 30, "2026-10-25", "2026-10-25T00:30:00Z"},
		{"missing, west of Greenwich", "America/New_York", 2, 30, "2026-03-08", "2026-03-08T07:30:00Z"},
		{"twice, west of Greenwich", "America/New_York", 1, 30, "2026-11-01", "2026-11-01T05:30:00Z"},
		{"before the change that day", "Europe/Paris", 1, 59, "2026-03-29", "2026-03-29T00:59:00Z"},
		{"the first minute after it", "Europe/Paris", 3, 0, "2026-03-29", "2026-03-29T01:00:00Z"},
		{"a change of half an hour", "Australia/Lord_Howe", 2, 15, "2026-10-04", "2026-10-03T15:45:00Z"},
		{"a day the zone never had", "Pacific/Apia", 2, 0, "2011-12-30", "2011-12-30T12:00:00Z"},
	} {
		day, err := time.Parse(time.DateOnly, c.day)
		if err != nil {
			t.Fatal(err)
		}
		if got := planOf(t, 1, c.hour, c.minute, c.zone).on(day); !got.Equal(instant(t, c.want)) {
			t.Errorf("%s: %s, want %s", c.name, got.UTC().Format(time.RFC3339), c.want)
		}
	}
}

// TestBackupDue guards which slot is due: the last that passed when no
// backup was made yet; none before the next one's time; one, the latest, of
// several missed; days counted from the last; and a time of day moved later
// the same day taken that day, moved earlier the next.
func TestBackupDue(t *testing.T) {
	for _, c := range []struct {
		name            string
		plan            backupPlan
		now, last, want string
	}{
		{"the first, after the time", planOf(t, 1, 2, 0, "UTC"), "2026-05-10T09:00:00Z", "", "2026-05-10T02:00:00Z"},
		{"the first, before the time", planOf(t, 1, 2, 0, "UTC"), "2026-05-10T01:00:00Z", "", "2026-05-09T02:00:00Z"},
		{"made already", planOf(t, 1, 2, 0, "UTC"), "2026-05-10T09:00:00Z", "2026-05-10T02:00:00Z", ""},
		{"a second before", planOf(t, 1, 2, 0, "UTC"), "2026-05-11T01:59:59Z", "2026-05-10T02:00:00Z", ""},
		{"at its second", planOf(t, 1, 2, 0, "UTC"), "2026-05-11T02:00:00Z", "2026-05-10T02:00:00Z", "2026-05-11T02:00:00Z"},
		{"five missed", planOf(t, 1, 2, 0, "UTC"), "2026-05-15T01:00:00Z", "2026-05-10T02:00:00Z", "2026-05-14T02:00:00Z"},
		{"a week, not yet", planOf(t, 7, 2, 0, "UTC"), "2026-05-17T01:00:00Z", "2026-05-10T02:00:00Z", ""},
		{"a week", planOf(t, 7, 2, 0, "UTC"), "2026-05-17T03:00:00Z", "2026-05-10T02:00:00Z", "2026-05-17T02:00:00Z"},
		{"weeks missed keep the day", planOf(t, 7, 2, 0, "UTC"), "2026-05-27T03:00:00Z", "2026-05-10T02:00:00Z", "2026-05-24T02:00:00Z"},
		{"the time moved later", planOf(t, 1, 22, 0, "UTC"), "2026-05-10T22:01:00Z", "2026-05-10T02:00:00Z", "2026-05-10T22:00:00Z"},
		{"the time moved earlier", planOf(t, 1, 1, 0, "UTC"), "2026-05-10T22:01:00Z", "2026-05-10T02:00:00Z", ""},
		{"over the change to summer time", planOf(t, 1, 2, 30, "Europe/Paris"), "2026-03-30T00:30:00Z", "2026-03-29T01:30:00Z", "2026-03-30T00:30:00Z"},
		{"the second of a time that comes twice", planOf(t, 1, 2, 30, "Europe/Paris"), "2026-10-25T01:30:00Z", "2026-10-25T00:30:00Z", ""},
	} {
		if got, want := c.plan.due(instant(t, c.now), instant(t, c.last)), instant(t, c.want); !got.Equal(want) {
			t.Errorf("%s: %v, want %v", c.name, got, want)
		}
	}
}

// TestBackupDueOnceADay guards that a year of daily slots has one on each
// calendar day, whatever the clocks do: looked at every quarter of an hour,
// in zones whose clocks change by an hour and by half of one, at the times
// the changes touch.
func TestBackupDueOnceADay(t *testing.T) {
	for _, zone := range []string{"Europe/Paris", "America/New_York", "Australia/Lord_Howe", "UTC"} {
		for _, hour := range []int{0, 1, 2, 3} {
			p := planOf(t, 1, hour, 15, zone)
			start := time.Date(2026, 1, 1, 12, 0, 0, 0, p.zone)
			last := p.due(start, time.Time{})
			slots := map[string]int{}
			for now := start; now.Before(start.AddDate(1, 0, 0)); now = now.Add(15 * time.Minute) {
				if slot := p.due(now, last); !slot.IsZero() {
					slots[slot.In(p.zone).Format(time.DateOnly)]++
					last = slot
				}
			}
			for day, n := range slots {
				if n != 1 {
					t.Errorf("%s at %d:15: %d backups on %s", zone, hour, n, day)
				}
			}
			if len(slots) != 365 {
				t.Errorf("%s at %d:15: a backup on %d days of 365", zone, hour, len(slots))
			}
		}
	}
}
