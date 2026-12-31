// SPDX-License-Identifier: Apache-2.0

// Package walltime turns a time of day in a time zone into the instant it
// falls at on a calendar day, by one rule for the days clocks change (RFC
// 5545 3.3.5). A schedule a person writes in the hours of a site, a backup's
// or a node's pull windows, is read through it, so two schedules of one zone
// never disagree about the same night.
package walltime

import (
	"errors"
	"time"
)

// maxZoneLength bounds the name of a time zone, past any of the IANA
// database.
const maxZoneLength = 64

// Clock is a time of day, to the minute. Hour 24 with Minute 0 is the end of
// the day, the midnight that begins the next.
type Clock struct{ Hour, Minute int }

// ParseClock reads "HH:MM", two digits each, from 00:00 to 23:59, and
// reports whether v is one.
func ParseClock(v string) (Clock, bool) {
	if len(v) != 5 || v[2] != ':' {
		return Clock{}, false
	}
	for _, i := range []int{0, 1, 3, 4} {
		if v[i] < '0' || v[i] > '9' {
			return Clock{}, false
		}
	}
	h, m := int(v[0]-'0')*10+int(v[1]-'0'), int(v[3]-'0')*10+int(v[4]-'0')
	if h > 23 || m > 59 {
		return Clock{}, false
	}
	return Clock{Hour: h, Minute: m}, true
}

// String writes c as ParseClock reads it.
func (c Clock) String() string {
	digits := func(n int) string { return string([]byte{byte('0' + n/10%10), byte('0' + n%10)}) } // #nosec G115 -- one decimal digit each
	return digits(c.Hour) + ":" + digits(c.Minute)
}

// Minutes returns how many minutes of an ordinary day come before c.
func (c Clock) Minutes() int { return c.Hour*60 + c.Minute }

// ParseZone reads a name of the IANA time zone database, such as
// Europe/Paris. "Local" is refused: it is whatever the server's own machine
// says, which another machine the installation is restored on would say
// differently.
func ParseZone(v string) (*time.Location, error) {
	bad := errors.New("is a time zone's name in the IANA database, such as UTC or Europe/Paris")
	if v == "" || v == "Local" || len(v) > maxZoneLength {
		return nil, bad
	}
	loc, err := time.LoadLocation(v)
	if err != nil {
		return nil, bad
	}
	return loc, nil
}

// DayOf returns the calendar day t shows, as midnight UTC of that day, in
// which days are added and counted free of any zone's changes.
func DayOf(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// On returns the instant c falls at on day (DayOf) in zone, by the rule of
// RFC 5545 3.3.5 for a time a change of the zone's offset touches: one that
// comes twice, as clocks go back, is the first of the two; one that never
// comes, as they go forward, is read with the offset before the change, so
// 02:30 on a day that goes from 02:00 to 03:00 is 03:30. time.Date promises
// neither (it does not say which of the two it gives), and a time of a
// schedule must be one instant however often it is computed.
func On(day time.Time, c Clock, zone *time.Location) time.Time {
	wall := day.Add(time.Duration(c.Minutes()) * time.Minute)
	// The offsets in force a day either side of it hold the one before and
	// the one after any change near it.
	before, after := offsetAt(wall.Add(-24*time.Hour), zone), offsetAt(wall.Add(24*time.Hour), zone)
	// The earlier instant comes of the greater offset.
	for _, offset := range []time.Duration{max(before, after), min(before, after)} {
		if at := wall.Add(-offset); offsetAt(at, zone) == offset {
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
