// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/importpath"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/receive/incoming"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestALostRowOfAnImportWaitsForItsJob guards a recorded file of an import
// receiver whose row the database lost while its import job has not ended:
// the job hands the file in again with its path, so the copy at start is
// neither held for a person nor archived without its path's parts; it is
// kept as it is. Once the catalog holds its bytes, the next start removes
// it, so the instance is archived once; and a copy whose job ended without
// handing it in is taken in, never removed.
func TestALostRowOfAnImportWaitsForItsJob(t *testing.T) {
	e := newEnv(t, envOptions{manual: true})
	rcv := tenant.Receiver{Name: "folder", Type: tenant.ReceiverImport, Import: tenant.ImportReceiver{Root: "r", Layout: importpath.Pattern,
		Pattern: "^(?P<subject>[^/]+)/", UnitDepth: 1},
		Naming: &naming.Spec{Patient: "{subject}", Study: "{StudyInstanceUID}", Series: "{SeriesInstanceUID}"}}
	rcv.Enabled, rcv.Storage, rcv.QuietPeriod, rcv.MaxOpenTime, rcv.MaxFileBytes = true, "main", 5*time.Second, time.Minute, 1<<30
	if _, err := e.store.CreateReceiver(e.ctx, rcv, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	job, err := e.store.CreateImportJob(e.ctx, tenant.NewImportJob{ID: "job1imp", Receiver: "folder", Path: "proj1",
		FailuresKept: tenant.MinFailuresKept, Created: t0}, e.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := corpus(t, "MR_small.dcm")
	e.recordedWithNoRow("folder", b)
	e.recordedWithNoRow("folder", b)
	e.restart()
	if held := e.held(); len(held) != 0 {
		t.Fatalf("held %+v while the import's job has not ended, want nothing held", held)
	}
	if rs := e.receptions(); len(rs) != 0 {
		t.Fatalf("%d receptions while the import's job has not ended, want none: the copy has no path", len(rs))
	}
	if n := e.incomingFiles(); n != 2 {
		t.Fatalf("%d files in the incoming area, want both copies kept", n)
	}

	// The job hands the file in again: the catalog holds its bytes, and the
	// next start lets both copies go.
	e.send("MR_small.dcm")
	if rs := e.settle(1); rs[0].Counts.FilesArchived != 1 {
		t.Fatalf("reception %+v, want the file archived", rs[0].Counts)
	}
	e.stop()
	e.start()
	if n := e.incomingFiles(); n != 0 {
		t.Errorf("%d files in the incoming area once the catalog holds their bytes, want none", n)
	}
	if rs := e.receptions(); len(rs) != 1 || len(e.held()) != 0 {
		t.Errorf("%d receptions, %d held, want the one that archived the file", len(rs), len(e.held()))
	}

	// A copy whose job ended without handing it in is taken in: held for
	// the path part it lacks, its bytes kept, never removed.
	e.stop()
	other := corpus(t, "CT_small.dcm")
	lone := incoming.PathOf("folder", incoming.NewID())
	e.putBackCopy(lone, other)
	if _, err := e.store.CancelJob(e.ctx, job.ID, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.start()
	e.settle(2)
	held := e.held()
	if len(held) != 1 || held[0].Incoming != lone || held[0].Reason != tenant.QuarantineBadLabel || !held[0].ContentKept {
		t.Fatalf("held %+v, want the copy whose job ended held as bad_label with its bytes", held)
	}
}
