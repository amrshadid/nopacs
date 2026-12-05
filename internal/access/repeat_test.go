// SPDX-License-Identifier: Apache-2.0

package access_test

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestRepeatedReadsAreFolded guards the folding of reads a caller marked
// repeated: an identical read within RepeatWindow of the last one written
// writes no entry; the next written after the window carries how many were
// folded; a read of another object is its own; a failure and a read not
// marked are always written.
func TestRepeatedReadsAreFolded(t *testing.T) {
	e := newEnv(t)
	read := func(method, object string, repeats bool, outcome master.Outcome) {
		f := facts(method)
		f.Object, f.RepeatedReads = object, repeats
		d, err := e.access.Check(e.ctx, local, access.OnInstallation(master.RoleReader), f)
		if err != nil {
			t.Fatal(err)
		}
		e.access.Record(d, outcome, "", access.Facts{})
	}
	e.reset()
	for range 5 {
		read("GetStatus", "", true, master.OutcomeDone)
	}
	read("GetStatus", "other", true, master.OutcomeDone)
	read("GetStatus", "", true, master.OutcomeFailed)
	read("GetStatus", "", false, master.OutcomeDone)
	_, got := e.recorded()
	if len(got) != 4 {
		t.Fatalf("%d entries, want 4: the first read, another object's, the failure and the unmarked read: %+v", len(got), got)
	}
	for _, en := range got {
		if _, folded := en.Details[access.DetailRepeated]; folded {
			t.Errorf("an entry within the window says reads were folded: %+v", en)
		}
	}

	e.reset()
	e.clock.Set(t0.Add(access.RepeatWindow + time.Second))
	read("GetStatus", "", true, master.OutcomeDone)
	_, got = e.recorded()
	if len(got) != 1 || got[0].Details[access.DetailRepeated] != "4" {
		t.Fatalf("after the window: %+v, want one entry with 4 reads folded", got)
	}
	e.reset()
	read("GetStatus", "", true, master.OutcomeDone)
	if _, got = e.recorded(); len(got) != 0 {
		t.Errorf("a read just after the written one was written: %+v", got)
	}
}
