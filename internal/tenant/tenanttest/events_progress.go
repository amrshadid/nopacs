// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testReceptionProgress guards a reception's progress events: written with
// a batch of received files or a series' commit that changed its counts,
// at most once every tenant.ReceptionProgressInterval counted from its last
// progress event and from its step; none for a write that changed nothing,
// even when one is due; each with the reception's counts at that write, its
// receiver, arrival and step; and none once the reception has ended, whose
// step events carry its last counts.
func testReceptionProgress(e *eenv) {
	e.createReceiver("a", "store", 11112)
	start := e.now()
	r := e.openReception("a", 1, at(10))
	add := func(s int, n ...int) {
		e.Helper()
		files := make([]tenant.ReceivedFile, len(n))
		for i, k := range n {
			files[i] = file(r, 1, k)
		}
		_, err := e.p.AddReceivedFiles(e.ctx, files, at(s), nil)
		e.ok("AddReceivedFiles", err)
	}
	add(12, 1) // within the interval of the open: none
	add(16, 2) // due: two received
	add(18, 3) // within the interval of the last: none
	add(25, 3) // due, but nothing changed: none
	add(26, 4) // due: four received
	var err error
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: reception.Receiving, Event: reception.Quiet, At: at(70)}, nil)
	e.ok("StepReception quiet", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: reception.Complete, Event: reception.Identify, At: at(80),
		PatientLabel: "pat-01", StudyLabel: "stu-01", Storage: "store"}, nil)
	e.ok("StepReception identify", err)
	path := label.Path{Patient: "pat-01", Study: "stu-01", Series: "ser-01"}
	values := tenant.SeriesValuesOf("", "MR", "", "")
	e.commitValues(r, path, 82, values, []tenant.ReceivedFile{file(r, 1, 1), file(r, 1, 2)}) // within the step's interval: none
	e.commitValues(r, path, 86, values, []tenant.ReceivedFile{file(r, 1, 3)})                // due: three archived
	e.commitValues(r, path, 95, values, []tenant.ReceivedFile{file(r, 1, 3)})                // due, confirmed again: none
	e.commitValues(r, path, 96, values, []tenant.ReceivedFile{file(r, 1, 4)})                // due: four archived
	r = e.finishArchived(r, 100)
	// The reception has ended: a write that would change its counts is
	// refused, so no progress event follows its end.
	if _, err := e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{file(r, 1, 5)}, at(120), nil); err == nil {
		e.Error("a batch of an ended reception was recorded")
	}

	all, _ := e.readAll(start, 100)
	want := []tenant.EventType{tenant.EventReceptionStep, tenant.EventReceptionProgress, tenant.EventReceptionProgress,
		tenant.EventReceptionStep, tenant.EventReceptionStep, tenant.EventReceptionProgress, tenant.EventReceptionProgress,
		tenant.EventReceptionStep, tenant.EventReceptionStep, tenant.EventReceptionStep, tenant.EventStudySettled}
	if got := types(all); !slices.Equal(got, want) {
		e.Fatalf("the feed holds %v, want %v", got, want)
	}
	type progress struct {
		s                  int
		step               reception.State
		received, archived int64
	}
	wantProgress := []progress{{16, reception.Receiving, 2, 0}, {26, reception.Receiving, 4, 0},
		{86, reception.Identified, 4, 3}, {96, reception.Identified, 4, 4}}
	var got []progress
	for _, ev := range all {
		p, ok := ev.Payload.(*tenant.ReceptionProgressed)
		if !ok {
			continue
		}
		if p.Reception != r.ID || p.Receiver != "a" || p.Arrival != 1 {
			e.Errorf("a progress event names %s at %s, arrival %d; want %s at a, arrival 1", p.Reception, p.Receiver, p.Arrival, r.ID)
		}
		if p.Counts.FilesReceived == 4 && p.Counts.BytesReceived != 1001+1002+1003+1004 {
			e.Errorf("a progress event of four files received counts %d bytes received", p.Counts.BytesReceived)
		}
		got = append(got, progress{int(ev.Time.Sub(T0).Seconds()), p.Step, p.Counts.FilesReceived, p.Counts.FilesArchived})
	}
	if !slices.Equal(got, wantProgress) {
		e.Errorf("the progress events are %+v, want %+v", got, wantProgress)
	}
	// The last step's event carries the reception's last counts.
	last := e.stepOf(all[len(all)-2])
	if last.Step != reception.Done || last.Counts.FilesReceived != 4 || last.Counts.FilesArchived != 4 {
		e.Errorf("the last step event is %s with %+v, want done with four received and archived", last.Step, last.Counts)
	}
}
