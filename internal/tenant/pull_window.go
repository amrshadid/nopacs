// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/core/walltime"
)

// The bounds of when and how fast studies are pulled in from a node.
const (
	// MaxPullWindows is the most windows a node has: four a day of the week,
	// and some.
	MaxPullWindows = 32
	// MinNodeByteRate and MaxNodeByteRate bound a node's byte rate when it
	// has one, a sender's bounds; 0 is none.
	MinNodeByteRate = MinSenderByteRate
	MaxNodeByteRate = MaxSenderByteRate
	// MaxNodeStudiesPerHour is the most studies an hour a node's rate
	// names; 0 is none.
	MaxNodeStudiesPerHour = 10000
	// PullRateSpan is the span a node's studies an hour are counted over:
	// at most that many begin in any one of it, not in each hour of the
	// clock, which would let twice as many begin around its turn.
	PullRateSpan = time.Hour
	// pullClockSlack is how far ahead of now a begun pull may be recorded
	// and still count: two workers' clocks read a moment apart. One further
	// ahead was recorded before the server's clock was set back, and would
	// otherwise hold the node until that time came again.
	pullClockSlack = time.Minute
)

// The phrases of why a queued study is not begun yet, which the contract's
// Job.reason holds while it waits.
const (
	RetrieveWaitWindow = "waiting for its window"
	RetrieveWaitRate   = "waiting for its node's studies an hour"
)

// PullWindow is one span of the week studies are pulled in from a node: on
// each of Days, from Start until End, in the node's zone. An end before the
// start is the next day's, so a window over midnight belongs to the day it
// starts on.
type PullWindow struct {
	Days       []time.Weekday
	Start, End walltime.Clock
}

// ParsePullStart reads the start of a window, HH:MM from 00:00 to 23:59.
func ParsePullStart(v string) (walltime.Clock, error) {
	c, ok := walltime.ParseClock(v)
	if !ok {
		return c, invalid("is a time of day written HH:MM, from 00:00 to 23:59, such as 19:00")
	}
	return c, nil
}

// ParsePullEnd reads the end of a window, HH:MM from 00:00 to 24:00, the
// second being the end of the day it starts on.
func ParsePullEnd(v string) (walltime.Clock, error) {
	if v == "24:00" {
		return walltime.Clock{Hour: 24}, nil
	}
	c, ok := walltime.ParseClock(v)
	if !ok {
		return c, invalid("is a time of day written HH:MM, from 00:00 to 24:00, such as 06:00")
	}
	return c, nil
}

// span returns the instants the window opens and closes at when it starts
// on day (walltime.DayOf). They are equal, or reversed, on a day whose clock
// change leaves nothing of it.
func (w PullWindow) span(day time.Time, zone *time.Location) (open, closed time.Time) {
	last := day
	if w.End.Minutes() < w.Start.Minutes() {
		last = day.AddDate(0, 0, 1)
	}
	return walltime.On(day, w.Start, zone), walltime.On(last, w.End, zone)
}

// normalizeWindows returns windows with each one's days from Monday on, in
// memory of its own.
func normalizeWindows(windows []PullWindow) []PullWindow {
	if len(windows) == 0 {
		return nil
	}
	out := slices.Clone(windows)
	for i := range out {
		out[i].Days = slices.Clone(out[i].Days)
		slices.SortFunc(out[i].Days, func(a, b time.Weekday) int { return cmp.Compare((a+6)%7, (b+6)%7) })
	}
	return out
}

// PullFault returns the first setting of when and how fast studies are
// pulled in from n that breaks its rule, and the rule, for a person; empty
// for none. A window that would never open is refused here, since a study
// would wait for it forever, and so is a rate the node's method does not
// take, which would otherwise be kept and never applied.
func (n Node) PullFault() (NodeField, string) {
	if len(n.PullWindows) > MaxPullWindows {
		return FieldNodePullWindows, "names at most " + strconv.Itoa(MaxPullWindows) + " windows"
	}
	for _, w := range n.PullWindows {
		seen := map[time.Weekday]bool{}
		for _, d := range w.Days {
			if d < time.Sunday || d > time.Saturday || seen[d] {
				return FieldNodePullWindows, "names each of a window's days of the week once"
			}
			seen[d] = true
		}
		start, end := w.Start, w.End
		switch {
		case len(w.Days) == 0:
			return FieldNodePullWindows, "holds a window with no day, which never opens"
		case start.Hour < 0 || start.Hour > 23 || start.Minute < 0 || start.Minute > 59:
			return FieldNodePullWindows, "holds a window that does not start from 00:00 to 23:59"
		case end.Hour < 0 || end.Minute < 0 || end.Minute > 59 || end.Minutes() > 24*60:
			return FieldNodePullWindows, "holds a window that does not end from 00:00 to 24:00"
		case start == end:
			return FieldNodePullWindows, "holds a window that ends as it starts, which never opens; a whole day is 00:00 to 24:00"
		}
	}
	if n.PullZone != "" {
		if _, err := walltime.ParseZone(n.PullZone); err != nil {
			return FieldNodePullZone, err.Error() + "; empty is the server's own"
		}
	}
	switch {
	case n.MaxBytesPerSecond != 0 && n.Method() != NodeWADO:
		return FieldNodeByteRate, "paces a node that retrieves by WADO-RS; one that retrieves by C-MOVE or C-GET takes " +
			string(FieldNodeStudyRate)
	case n.MaxBytesPerSecond != 0 && (n.MaxBytesPerSecond < MinNodeByteRate || n.MaxBytesPerSecond > MaxNodeByteRate):
		return FieldNodeByteRate, "is 65536 to 2^40 bytes a second, or 0 for none"
	case n.MaxStudiesPerHour != 0 && n.Method() == NodeWADO:
		return FieldNodeStudyRate, "paces a node that retrieves by C-MOVE or C-GET; one that retrieves by WADO-RS takes " +
			string(FieldNodeByteRate)
	case n.MaxStudiesPerHour < 0 || n.MaxStudiesPerHour > MaxNodeStudiesPerHour:
		return FieldNodeStudyRate, "is 1 to " + strconv.Itoa(MaxNodeStudiesPerHour) + " studies an hour, or 0 for none"
	}
	return "", ""
}

// PullOpening reports whether a study may be begun from n at now, and when
// not, when its next window opens. A node with no window is always open.
// The opening is zero when it is not known: a zone this server's time zone
// database does not hold, when no study is begun, since pulling outside the
// hours a site asked for is worse than waiting for a person to look.
func (n Node) PullOpening(now time.Time) (open bool, next time.Time) {
	if len(n.PullWindows) == 0 {
		return true, time.Time{}
	}
	zone := time.Local
	if n.PullZone != "" {
		var err error
		if zone, err = walltime.ParseZone(n.PullZone); err != nil {
			return false, time.Time{}
		}
	}
	// From the day before, whose window may run over midnight, for three
	// weeks: a clock change can leave nothing of one week's window, never
	// of each.
	today := walltime.DayOf(now.In(zone))
	for i := -1; i <= 21; i++ {
		day := today.AddDate(0, 0, i)
		for _, w := range n.PullWindows {
			if !slices.Contains(w.Days, day.Weekday()) {
				continue
			}
			from, until := w.span(day, zone)
			switch {
			case !until.After(from) || !until.After(now):
			case !from.After(now):
				return true, time.Time{}
			case next.IsZero() || from.Before(next):
				next = from
			}
		}
	}
	return false, next
}

// PullsCounted reports whether each study begun by method m is recorded for
// its node's studies an hour: a C-MOVE or a C-GET (PS3.4 C.4.2, C.4.3),
// whose bytes the archive does not pace.
func PullsCounted(m NodeMethod) bool { return m == NodeMove || m == NodeGet }

// PullsKept returns the times between which a begun pull still counts
// toward its node's studies an hour at now, both ends left out.
func PullsKept(now time.Time) (after, before time.Time) {
	return now.Add(-PullRateSpan), now.Add(pullClockSlack)
}

// RetrieveHold is why the queued studies of a retrieve job are not begun,
// and until when. The zero value holds nothing.
type RetrieveHold struct {
	// Reason is RetrieveWaitWindow or RetrieveWaitRate.
	Reason string
	// Until is when a study may next be begun, as the node is set now; zero
	// when that is not known (Node.PullOpening).
	Until time.Time
}

// Held reports whether h holds the studies.
func (h RetrieveHold) Held() bool { return h.Reason != "" }

// PullHold returns what holds a study of a job of method m from being begun
// from n at now: its windows, or, for a C-MOVE or C-GET job, its studies an
// hour, begun being the times studies were begun from it within the span
// that counts (PullsKept), oldest first.
func (n Node) PullHold(m NodeMethod, begun []time.Time, now time.Time) RetrieveHold {
	if open, next := n.PullOpening(now); !open {
		return RetrieveHold{Reason: RetrieveWaitWindow, Until: next}
	}
	if !PullsCounted(m) || n.MaxStudiesPerHour == 0 || len(begun) < n.MaxStudiesPerHour {
		return RetrieveHold{}
	}
	until := begun[len(begun)-n.MaxStudiesPerHour].Add(PullRateSpan)
	// The rate may let a study go after the window closed.
	if open, next := n.PullOpening(until); !open {
		until = next
	}
	return RetrieveHold{Reason: RetrieveWaitRate, Until: until}
}

// RetrieveHeldError is a queued study not begun because its node holds it
// (Retrieves.StartRetrieveStudy): nothing failed, and nothing was changed.
type RetrieveHeldError struct{ Hold RetrieveHold }

// Error says why the study waits.
func (e *RetrieveHeldError) Error() string { return "the study is " + e.Hold.Reason }
