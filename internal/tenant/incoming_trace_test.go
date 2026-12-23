// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
)

// TestIncomingTraceLetGo guards the one rule that says a file's bytes may be
// removed for what the database still says of their place: only a decision
// that let them go does. Any other trace, and none, keeps them.
func TestIncomingTraceLetGo(t *testing.T) {
	for name, c := range map[string]struct {
		trace IncomingTrace
		want  bool
	}{
		"no trace":                           {IncomingTrace{}, false},
		"a held record":                      {IncomingTrace{Decided: QuarantineHeld}, false},
		"rejected":                           {IncomingTrace{Decided: QuarantineRejected}, true},
		"put in place of an instance":        {IncomingTrace{Decided: QuarantineReleased, Mode: ReleaseOverwrite}, true},
		"released into no reception":         {IncomingTrace{Decided: QuarantineReleased, Mode: ReleaseAsIs}, false},
		"released, its reception running":    {IncomingTrace{Decided: QuarantineReleased, Mode: ReleaseAsIs, Joined: "r", JoinedState: reception.Archived}, false},
		"released, its reception failed":     {IncomingTrace{Decided: QuarantineReleased, Mode: ReleaseAsIs, Joined: "r", JoinedState: reception.Failed}, false},
		"released, its reception done":       {IncomingTrace{Decided: QuarantineReleased, Mode: ReleaseAsIs, Joined: "r", JoinedState: reception.Done}, true},
		"discarded":                          {IncomingTrace{Discarded: true}, true},
		"retried, the retry failed":          {IncomingTrace{Joined: "r", JoinedState: reception.Failed}, false},
		"retried, the retry held every file": {IncomingTrace{Joined: "r", JoinedState: reception.Quarantined}, true},
		"cleared by a purging delete":        {IncomingTrace{Withdrawn: true}, true},
	} {
		if got := c.trace.LetGo(); got != c.want {
			t.Errorf("%s: let go = %v, want %v", name, got, c.want)
		}
	}
}

// TestJudgeIncoming guards which decision rules a place that several were
// made of: the latest. A release into no reception keeps the file for its
// check, by the receiver it names, over every older trace, until something
// that came of it follows.
func TestJudgeIncoming(t *testing.T) {
	at := func(s int64) time.Time { return time.Unix(s, 0) }
	alone := IncomingTrace{Path: "p", RecordID: "q2", Decided: QuarantineReleased, Mode: ReleaseAsIs, Via: "b", Began: at(5), DecidedAt: at(10)}
	with := func(changed func(*IncomingTrace)) IncomingTrace { c := alone; changed(&c); return c }
	for name, c := range map[string]struct {
		others  []IncomingTrace
		letGo   bool
		release string
	}{
		"alone": {nil, false, "q2"},
		"an older release whose reception ended": {[]IncomingTrace{{RecordID: "q1", Decided: QuarantineReleased, Mode: ReleaseAsIs,
			Began: at(1), DecidedAt: at(2), Joined: "r", JoinedState: reception.Quarantined}}, false, "q2"},
		"its reception discarded before":               {[]IncomingTrace{{Began: at(1), Discarded: true}}, false, "q2"},
		"a twin rejected":                              {[]IncomingTrace{{RecordID: "q1", Decided: QuarantineRejected, Began: at(1), DecidedAt: at(20)}}, false, "q2"},
		"a twin put in place of an instance":           {[]IncomingTrace{{RecordID: "q1", Decided: QuarantineReleased, Mode: ReleaseOverwrite, Began: at(1), DecidedAt: at(2)}}, false, "q2"},
		"cleared by a delete, at no known time":        {[]IncomingTrace{{Withdrawn: true}}, false, "q2"},
		"made at the same instant":                     {[]IncomingTrace{{Began: at(10), Discarded: true}}, false, "q2"},
		"received again after it, and discarded":       {[]IncomingTrace{{Began: at(11), Released: true, Discarded: true}}, true, ""},
		"received again after it, its reception owed":  {[]IncomingTrace{{Began: at(11), Released: true}}, false, ""},
		"first received at a time the clock was ahead": {[]IncomingTrace{{Began: at(11), Discarded: true}}, false, "q2"},
		"held again by its check, and rejected":        {[]IncomingTrace{{RecordID: "q3", ReleasedFrom: "q2", Decided: QuarantineRejected, Began: at(10), DecidedAt: at(10)}}, true, ""},
		"held again by its check, and released alone":  {[]IncomingTrace{with(func(c *IncomingTrace) { c.RecordID, c.ReleasedFrom, c.Began = "q3", "q2", at(10) })}, false, "q3"},
		"held again later, and released alone":         {[]IncomingTrace{with(func(c *IncomingTrace) { c.RecordID, c.Began, c.DecidedAt = "q3", at(11), at(12) })}, false, "q3"},
		"a twin released alone before":                 {[]IncomingTrace{with(func(c *IncomingTrace) { c.RecordID, c.DecidedAt = "q1", at(7) })}, false, "q2"},
	} {
		for i := range c.others {
			c.others[i].Path = "p"
		}
		for _, traces := range [][]IncomingTrace{append([]IncomingTrace{alone}, c.others...), append(c.others, alone)} {
			v := JudgeIncoming(traces)["p"]
			got := ""
			if v.Release != nil {
				got = v.Release.RecordID
			}
			if v.LetGo != c.letGo || got != c.release {
				t.Errorf("%s: let go %v, the release %q; want %v, %q", name, v.LetGo, got, c.letGo, c.release)
			}
		}
	}
	if v := JudgeIncoming([]IncomingTrace{with(func(c *IncomingTrace) { c.DecidedAt = at(4) })})["p"]; v.Release == nil {
		t.Error("a release dated before its record, the clock set back between, does not keep the file")
	}
	if v := JudgeIncoming([]IncomingTrace{{Path: "a", Discarded: true}, {Path: "b"}}); !v["a"].LetGo || v["b"].LetGo || v["none"].LetGo {
		t.Errorf("verdicts %+v, want each place judged by its own traces", v)
	}
}

// TestJudgeIncomingByOrder guards what came after a release when the wall
// clock moved between the writes: the database's order of the writes says
// it, whatever their times, and a write of unknown order, made before the
// order was kept, is judged by its time.
func TestJudgeIncomingByOrder(t *testing.T) {
	at := func(s int64) time.Time { return time.Unix(s, 0) }
	alone := IncomingTrace{Path: "p", RecordID: "q2", Decided: QuarantineReleased, Mode: ReleaseAsIs, Via: "b",
		Began: at(5), DecidedAt: at(10), Order: 1, DecidedOrder: 5}
	for name, c := range map[string]struct {
		other   IncomingTrace
		letGo   bool
		release string
	}{
		"held after it with the clock set back, and rejected": {IncomingTrace{RecordID: "q3", Decided: QuarantineRejected,
			Began: at(9), DecidedAt: at(9), Order: 6, DecidedOrder: 7}, true, ""},
		"held before it with the clock ahead, and rejected": {IncomingTrace{RecordID: "q3", Decided: QuarantineRejected,
			Began: at(11), DecidedAt: at(11), Order: 3, DecidedOrder: 4}, false, "q2"},
		"received again after it with the clock set back": {IncomingTrace{Began: at(9), Released: true, Discarded: true, Order: 6}, true, ""},
		"received again before it with the clock ahead":   {IncomingTrace{Began: at(11), Released: true, Discarded: true, Order: 4}, false, "q2"},
		"held after it before the order was kept": {IncomingTrace{RecordID: "q3", Decided: QuarantineRejected,
			Began: at(11), DecidedAt: at(11)}, true, ""},
		"a twin released alone after it with the clock set back": {IncomingTrace{RecordID: "q1", Decided: QuarantineReleased,
			Mode: ReleaseAsIs, Via: "b", Began: at(4), DecidedAt: at(7), Order: 3, DecidedOrder: 8}, false, "q1"},
	} {
		c.other.Path = "p"
		for _, traces := range [][]IncomingTrace{{alone, c.other}, {c.other, alone}} {
			v := JudgeIncoming(traces)["p"]
			got := ""
			if v.Release != nil {
				got = v.Release.RecordID
			}
			if v.LetGo != c.letGo || got != c.release {
				t.Errorf("%s: let go %v, the release %q; want %v, %q", name, v.LetGo, got, c.letGo, c.release)
			}
		}
	}
}
