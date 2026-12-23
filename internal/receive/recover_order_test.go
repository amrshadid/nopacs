// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestADiscardAfterAReleaseWithTheClockSetBackLetsTheFileGo guards a file
// released into no reception whose check received it into a reception that
// failed and was discarded, the server's clock set back an hour between the
// release and the check: the received file is dated before the release, but
// was written after it, so the discard is the last decision of the file and
// the next start removes it, rather than check it again as the release and
// take in what a person discarded.
func TestADiscardAfterAReleaseWithTheClockSetBackLetsTheFileGo(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, address string) {
		e := newEnv(t, envOptions{postgres: address})
		q := e.heldRecord("not a DICOM file at all")
		e.stop()
		if _, err := e.store.ReleaseFile(e.ctx, tenant.Release{ID: q.ID, Mode: tenant.ReleaseAsIs, ReceptionID: newID(), Now: e.p.now()}, e.audit(), nil); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(-time.Hour)
		// What the release's check wrote of the file, by hand: a reception
		// that received it as one a release put back, then failed, and that a
		// person discarded.
		study := "2.25.4711"
		r, _, err := e.store.OpenReception(e.ctx, q.Receiver, study, newID(), e.p.now())
		if err != nil {
			t.Fatal(err)
		}
		f := tenant.ReceivedFile{ReceptionID: r.ID, SOPInstanceUID: "2.25.4711.3", SeriesUID: "2.25.4711.2", StudyUID: study,
			SOPClassUID: "1.2.840.10008.5.1.4.1.1.7", TransferSyntaxUID: "1.2.840.10008.1.2.1", Size: q.Size, SHA256: q.SHA256,
			Incoming: q.Incoming, Caller: q.Caller, Association: newID(), Released: true}
		if _, err := e.store.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{f}, e.p.now(), nil); err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Fail, At: e.p.now(),
			Failure: "the storage did not answer"}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.DiscardReception(e.ctx, r.ID, "not wanted", e.p.now(), e.audit(), nil); err != nil {
			t.Fatal(err)
		}
		e.start()
		if ok, err := e.p.area.Exists(q.Incoming); ok || err != nil {
			t.Errorf("the file a person discarded after its release is still there (%v)", err)
		}
		for _, h := range e.held() {
			if h.ReleasedFrom == q.ID {
				t.Errorf("the file a person discarded after its release was checked again as the release, and held as %s", h.ID)
			}
		}
	})
}
