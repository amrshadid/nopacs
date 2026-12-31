// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/walltime"
	"github.com/amrshadid/nopacs/internal/fault"
)

var workdays = []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}

// window returns the window on days from start to end, HH:MM each.
func window(t *testing.T, days []time.Weekday, start, end string) PullWindow {
	t.Helper()
	from, err := ParsePullStart(start)
	if err != nil {
		t.Fatal(err)
	}
	until, err := ParsePullEnd(end)
	if err != nil {
		t.Fatal(err)
	}
	return PullWindow{Days: days, Start: from, End: until}
}

// moment reads a time written in RFC 3339, zero for "".
func moment(t *testing.T, v string) time.Time {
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

// TestPullOpening guards when studies may be begun from a node: at any time
// with no window; from a window's start up to its end, in the node's zone;
// past midnight on the day after the one it starts on, and on no other;
// inside any of several; and, outside them all, when the next opens. A time
// of day that a clock change skips is as much later as the clocks moved and
// one it repeats is the first of the two (RFC 5545 3.3.5).
func TestPullOpening(t *testing.T) {
	const paris = "Europe/Paris"
	nights := []PullWindow{window(t, workdays, "19:00", "06:00")}
	sunday := []time.Weekday{time.Sunday}
	every := append([]time.Weekday{time.Saturday, time.Sunday}, workdays...)
	for _, c := range []struct {
		name, zone string
		windows    []PullWindow
		now, next  string // next is "" when open
	}{
		{"no window", "", nil, "2026-05-13T12:00:00Z", ""},
		{"a Wednesday afternoon", "UTC", nights, "2026-05-13T12:00:00Z", "2026-05-13T19:00:00Z"},
		{"at the start", "UTC", nights, "2026-05-13T19:00:00Z", ""},
		{"after midnight", "UTC", nights, "2026-05-14T05:59:59Z", ""},
		{"at the end", "UTC", nights, "2026-05-14T06:00:00Z", "2026-05-14T19:00:00Z"},
		{"Saturday morning is Friday's", "UTC", nights, "2026-05-16T03:00:00Z", ""},
		{"Monday before dawn is no one's", "UTC", nights, "2026-05-18T03:00:00Z", "2026-05-18T19:00:00Z"},
		{"the weekend", "UTC", nights, "2026-05-16T12:00:00Z", "2026-05-18T19:00:00Z"},
		{"the zone's hours", paris, nights, "2026-05-13T16:59:00Z", "2026-05-13T17:00:00Z"},
		{"inside the second", "UTC", append(slices.Clone(nights), window(t, sunday, "00:00", "24:00")), "2026-05-17T23:59:00Z", ""},
		{"a whole day ends at midnight", "UTC", []PullWindow{window(t, sunday, "00:00", "24:00")}, "2026-05-18T00:00:00Z", "2026-05-24T00:00:00Z"},
		{"whole days join", "UTC", []PullWindow{window(t, every, "00:00", "24:00")}, "2026-05-18T00:00:00Z", ""},
		{"a start the clocks skip", paris, []PullWindow{window(t, sunday, "02:30", "05:00")}, "2026-03-29T01:29:00Z", "2026-03-29T01:30:00Z"},
		{"open after it", paris, []PullWindow{window(t, sunday, "02:30", "05:00")}, "2026-03-29T01:30:00Z", ""},
		{"a start the clocks repeat", paris, []PullWindow{window(t, sunday, "02:30", "05:00")}, "2026-10-25T00:29:00Z", "2026-10-25T00:30:00Z"},
		{"an end the clocks repeat", paris, []PullWindow{window(t, sunday, "01:00", "02:30")}, "2026-10-25T00:30:00Z", "2026-11-01T00:00:00Z"},
		{"a window the clocks leave nothing of", paris, []PullWindow{window(t, sunday, "02:30", "03:10")}, "2026-03-29T00:00:00Z", "2026-04-05T00:30:00Z"},
		{"a zone not known here", "Nowhere/At_All", nights, "2026-05-13T20:00:00Z", "unknown"},
	} {
		n := Node{PullWindows: c.windows, PullZone: c.zone}
		open, next := n.PullOpening(moment(t, c.now))
		if c.next == "unknown" {
			if open || !next.IsZero() {
				t.Errorf("%s: open %v, next %v", c.name, open, next)
			}
			continue
		}
		if want := moment(t, c.next); open != (c.next == "") || !next.Equal(want) {
			t.Errorf("%s: open %v, next %v; want %q", c.name, open, next.UTC(), c.next)
		}
	}
}

// TestPullOpeningInTheServersZone guards an empty zone: the windows are read
// in the server's own.
func TestPullOpeningInTheServersZone(t *testing.T) {
	old := time.Local
	defer func() { time.Local = old }()
	time.Local = time.FixedZone("server", 5*3600)
	n := Node{PullWindows: []PullWindow{window(t, workdays, "19:00", "20:00")}}
	if open, _ := n.PullOpening(moment(t, "2026-05-13T14:30:00Z")); !open {
		t.Error("19:30 in the server's zone is outside a window from 19:00 to 20:00")
	}
	if open, _ := n.PullOpening(moment(t, "2026-05-13T19:30:00Z")); open {
		t.Error("19:30 in UTC opened a window of the server's zone")
	}
}

// TestPullSettingsAreRefusedByName guards what a node refuses of when and how
// fast studies are pulled in: a window that would never open, for which a
// study would wait forever, a time or a zone that is none, too many windows,
// and a rate its method does not take. Each refusal names the setting, so a
// rate is never kept and ignored.
func TestPullSettingsAreRefusedByName(t *testing.T) {
	good := window(t, workdays, "19:00", "06:00")
	dimse := validNode()
	web := Node{Name: "cloud", Type: NodeDICOMweb, Receiver: "pulled", Web: WebNode{URL: "https://dicom.example/dicom-web", Authentication: StowAuthNone}}.Normalize()
	for name, c := range map[string]struct {
		of     Node
		change func(*Node)
		field  NodeField // "" when it passes
	}{
		"a window":                    {dimse, func(n *Node) { n.PullWindows, n.PullZone = []PullWindow{good}, "Europe/Paris" }, ""},
		"studies an hour, move":       {dimse, func(n *Node) { n.MaxStudiesPerHour = 1 }, ""},
		"studies an hour, get":        {dimse, func(n *Node) { n.DIMSE.Method, n.MaxStudiesPerHour = NodeGet, 10000 }, ""},
		"bytes a second, web":         {web, func(n *Node) { n.MaxBytesPerSecond = MinNodeByteRate }, ""},
		"ends as it starts":           {dimse, func(n *Node) { n.PullWindows = []PullWindow{window(t, workdays, "19:00", "19:00")} }, FieldNodePullWindows},
		"no day":                      {dimse, func(n *Node) { n.PullWindows = []PullWindow{window(t, nil, "19:00", "06:00")} }, FieldNodePullWindows},
		"a day twice":                 {dimse, func(n *Node) { n.PullWindows = []PullWindow{window(t, []time.Weekday{1, 1}, "19:00", "06:00")} }, FieldNodePullWindows},
		"a day of no week":            {dimse, func(n *Node) { n.PullWindows = []PullWindow{window(t, []time.Weekday{7}, "19:00", "06:00")} }, FieldNodePullWindows},
		"starts at the end of a day":  {dimse, func(n *Node) { n.PullWindows = []PullWindow{{Days: workdays, Start: walltime.Clock{Hour: 24}}} }, FieldNodePullWindows},
		"33 windows":                  {dimse, func(n *Node) { n.PullWindows = slices.Repeat([]PullWindow{good}, 33) }, FieldNodePullWindows},
		"an unknown zone":             {dimse, func(n *Node) { n.PullZone = "Mars/Olympus" }, FieldNodePullZone},
		"the zone Local":              {dimse, func(n *Node) { n.PullZone = "Local" }, FieldNodePullZone},
		"bytes a second, move":        {dimse, func(n *Node) { n.MaxBytesPerSecond = MinNodeByteRate }, FieldNodeByteRate},
		"studies an hour, web":        {web, func(n *Node) { n.MaxStudiesPerHour = 4 }, FieldNodeStudyRate},
		"bytes a second under 64 KiB": {web, func(n *Node) { n.MaxBytesPerSecond = MinNodeByteRate - 1 }, FieldNodeByteRate},
		"fewer than no studies":       {dimse, func(n *Node) { n.MaxStudiesPerHour = -1 }, FieldNodeStudyRate},
		"10001 studies an hour":       {dimse, func(n *Node) { n.MaxStudiesPerHour = 10001 }, FieldNodeStudyRate},
	} {
		n := c.of
		c.change(&n)
		err := n.Validate()
		switch {
		case c.field == "" && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case c.field != "" && (fault.KindOf(err) != fault.Invalid || !strings.HasPrefix(fault.Message(err), string(c.field)+" ")):
			t.Errorf("%s: %v, want a refusal that names %s", name, err, c.field)
		}
	}
}

// TestAChangeKeepsThePullSettingsItDoesNotName guards an older client, which
// knows nothing of windows and rates: a node it changes, its values without
// them, keeps them all. Named, the windows are replaced whole, and named
// with none removed; a method the rate does not fit is refused.
func TestAChangeKeepsThePullSettingsItDoesNotName(t *testing.T) {
	stored := validNode()
	stored.PullWindows, stored.PullZone, stored.MaxStudiesPerHour = []PullWindow{window(t, workdays, "19:00", "06:00")}, "Europe/Paris", 6
	older := validNode()
	older.DIMSE.Port = 11112
	out, _, err := ApplyNode(stored, older, []NodeField{FieldNodePort})
	if err != nil || len(out.PullWindows) != 1 || out.PullZone != "Europe/Paris" || out.MaxStudiesPerHour != 6 {
		t.Fatalf("a change that names none of them: %+v, %v", out, err)
	}
	days := []time.Weekday{time.Sunday, time.Saturday, time.Monday}
	out, _, err = ApplyNode(stored, Node{PullWindows: []PullWindow{window(t, days, "00:00", "24:00")}}, []NodeField{FieldNodePullWindows})
	if err != nil || len(out.PullWindows) != 1 || !slices.Equal(out.PullWindows[0].Days, []time.Weekday{time.Monday, time.Saturday, time.Sunday}) {
		t.Fatalf("windows replaced: %+v, %v", out.PullWindows, err)
	}
	if days[0] != time.Sunday {
		t.Error("the caller's days were put in order in place")
	}
	out, _, err = ApplyNode(stored, Node{}, []NodeField{FieldNodePullWindows, FieldNodePullZone, FieldNodeStudyRate})
	if err != nil || out.PullWindows != nil || out.PullZone != "" || out.MaxStudiesPerHour != 0 {
		t.Fatalf("each cleared: %+v, %v", out, err)
	}
	if _, _, err := ApplyNode(stored, Node{MaxBytesPerSecond: 1 << 20}, []NodeField{FieldNodeByteRate}); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a byte rate for a DIMSE node: %v", err)
	}
}

// TestPullHoldByTheHour guards a node's studies an hour: with as many begun
// in the hour before now as it names, the next waits until the first that
// still counts is an hour old; a rate lowered since waits for more of them;
// a WADO-RS job is not counted; and a rate that lets a study go after the
// window closed waits for the window.
func TestPullHoldByTheHour(t *testing.T) {
	now := moment(t, "2026-05-13T20:00:00Z")
	begun := []time.Time{now.Add(-50 * time.Minute), now.Add(-30 * time.Minute), now.Add(-10 * time.Minute)}
	n := Node{MaxStudiesPerHour: 3}
	if h := n.PullHold(NodeMove, begun, now); h.Reason != RetrieveWaitRate || !h.Until.Equal(now.Add(10*time.Minute)) {
		t.Errorf("three of three: %+v", h)
	}
	if h := n.PullHold(NodeGet, begun[1:], now); h.Held() {
		t.Errorf("two of three: %+v", h)
	}
	n.MaxStudiesPerHour = 1
	if h := n.PullHold(NodeMove, begun, now); !h.Until.Equal(now.Add(50 * time.Minute)) {
		t.Errorf("three begun, one allowed: %+v", h)
	}
	if h := n.PullHold(NodeWADO, begun, now); h.Held() {
		t.Errorf("a WADO-RS job: %+v", h)
	}
	n.PullWindows, n.PullZone = []PullWindow{window(t, workdays, "19:00", "20:30")}, "UTC"
	if h := n.PullHold(NodeMove, begun, now); h.Reason != RetrieveWaitRate || !h.Until.Equal(moment(t, "2026-05-14T19:00:00Z")) {
		t.Errorf("the rate past the window's end: %+v", h)
	}
}
