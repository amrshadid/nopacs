// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRecordRefusedForGoodIsHeld guards a received file whose row the
// database refuses as not valid, which no retry changes: the batch it came
// in is split so the study's other files are recorded and archived, and the
// refused file is held as record_refused, its bytes kept and its UIDs
// named, instead of staying on the retry list for ever.
func TestRecordRefusedForGoodIsHeld(t *testing.T) {
	b := corpus(t, studyFiles[0])
	h, err := header.Read(bytesReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	refused, _ := h.UID(header.SOPInstanceUID)
	var db *faultyDB
	e := newEnv(t, envOptions{db: func(s tenant.Pipeline) tenant.Pipeline {
		db = &faultyDB{Pipeline: s}
		db.refuseUID.Store(&refused)
		return db
	}})
	e.send(studyFiles...)
	rs := e.settle(1)
	if !done(rs[0]) || rs[0].Counts.FilesArchived != int64(len(studyFiles)-1) {
		t.Fatalf("reception %+v, want done with every file but the refused one archived", rs[0])
	}
	held, _, err := e.store.ListQuarantined(e.ctx, tenant.QuarantineFilter{}, master.Page{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 1 || held[0].Reason != tenant.QuarantineRecordRefused || held[0].SOPInstanceUID != refused ||
		!held[0].ContentKept || held[0].State != tenant.QuarantineHeld {
		t.Fatalf("held %+v, want the refused file held as record_refused with its bytes", held)
	}
}
