// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"io"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// stopAndClose ends the env's pipeline and closes its database, as a
// process ending does, so that a second env can open the same directory.
func (e *env) stopAndClose() {
	e.t.Helper()
	if err := e.p.Stop(e.ctx); err != nil {
		e.t.Fatal(err)
	}
	if c, ok := e.store.(io.Closer); ok {
		if err := c.Close(); err != nil {
			e.t.Fatal(err)
		}
	}
}

// TestEveryFileHandedInIsAccountedForAcrossRestarts guards the sum a
// sender relies on: of the files handed in over three runs of the process
// (the first stopped and the second stopped and started again), each is
// found afterward as exactly one of archived, ignored as a duplicate, held
// in quarantine, or refused and recorded as refused, with the files the
// second run acknowledged and was stopped holding still in flight, and the
// reception counts adding up and the catalog holding only what was archived.
func TestEveryFileHandedInIsAccountedForAcrossRestarts(t *testing.T) {
	opts := envOptions{maxFileBytes: 20000}
	big := bytes.Repeat([]byte("x"), 30000)

	first := newEnv(t, opts)
	first.send("MR_small.dcm")
	first.sendBytes(big, Failed) // refused for its size: recorded, never a reception
	first.settle(1)
	first.stopAndClose()

	// The second run takes the files in and is stopped without settling: the
	// clock does not move, so no reception goes quiet, and every file is
	// acknowledged and landed in the incoming area, none yet identified or
	// archived. The third run finds them and ends them.
	second := newEnvAt(t, first.dataDir, t0.Add(time.Hour), opts)
	second.send("MR_small.dcm")         // the same file again: a duplicate
	second.send("MR_small_changed.dcm") // another file under a known UID: held
	second.sendBytes([]byte("not a DICOM file\n"), Received)
	inFlight := 0
	for _, r := range second.receptions() {
		if !r.State.Ended() {
			inFlight++
		}
	}
	if inFlight == 0 || second.incomingFiles() < 2 {
		t.Fatalf("at the stop %d receptions are in flight and %d files wait in the incoming area, want files in flight", inFlight, second.incomingFiles())
	}
	second.stopAndClose()

	third := newEnvAt(t, first.dataDir, t0.Add(2*time.Hour), opts)
	third.settle(2)
	const handedIn = 5
	var received, archived, duplicate, quarantined int64
	for _, r := range third.receptions() {
		if !r.State.Ended() {
			t.Errorf("reception %s is %s after the restarts", r.ID, r.State)
		}
		c := r.Counts
		if c.FilesReceived != c.FilesArchived+c.FilesDuplicate+c.FilesQuarantined {
			t.Errorf("reception %s: %d received, %d archived, %d duplicate, %d quarantined: the counts do not add up", r.ID, c.FilesReceived, c.FilesArchived, c.FilesDuplicate, c.FilesQuarantined)
		}
		received += c.FilesReceived
		archived += c.FilesArchived
		duplicate += c.FilesDuplicate
		quarantined += c.FilesQuarantined
	}
	reasons := map[tenant.QuarantineReason]int{}
	records := 0
	for _, q := range third.held() {
		reasons[q.Reason]++
		records++
	}
	// A file that is not DICOM or is refused for its size joins no
	// reception, so what a reception counts is not the whole: the whole is
	// what was archived, what was ignored as a duplicate, and every record
	// of quarantine.
	if archived != 1 || duplicate != 1 || records != 3 || int(archived+duplicate)+records != handedIn {
		t.Fatalf("of %d files handed in: %d archived, %d duplicate, %d records of quarantine (%d counted received); held for %v",
			handedIn, archived, duplicate, records, received, reasons)
	}
	if quarantined != 1 || reasons[tenant.QuarantineTooLarge] != 1 {
		t.Errorf("%d files of receptions held and %d refused for their size, want 1 and 1", quarantined, reasons[tenant.QuarantineTooLarge])
	}
	if reasons[tenant.QuarantineDifferentFile] != 1 || reasons[tenant.QuarantineNotDICOM] != 1 {
		t.Errorf("the files held are %v, want one different file and one not DICOM", reasons)
	}
	if totals, err := third.store.CatalogTotals(third.ctx); err != nil || totals.Instances != 1 {
		t.Errorf("the catalog holds %+v (%v), want the one archived instance", totals, err)
	}
	third.waitFor("the incoming area to hold only what is kept", time.Second, func() bool { return third.incomingFiles() == 2 })
}
