// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"bytes"
	"testing"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestASenderThatSendsAgainGetsSuccessAndOneCopy guards what a sender whose
// answer was lost may do: send the file again. pynetdicom stores
// MR_small.dcm, then the same file again, as a sender that never saw the
// first answer does; both are answered success (PS3.4 B.2.3), and the
// archive holds one copy, the bytes sent. A file of the same SOP Instance
// UID with other bytes (PS3.4 B.4.1.3) is also answered success, since the
// file is kept durably, but is held in quarantine as a different file with
// its bytes for a person to decide, and the archived copy stays the first.
func TestASenderThatSendsAgainGetsSuccessAndOneCopy(t *testing.T) {
	py := python(t)
	r := row()
	a := newArchive(t, r)
	s := listen(t, r, a.p, nil)
	for i := range 2 {
		res := scu(t, py, s, "store", "SCANNER", "ARCHIVE", corpusPath("MR_small.dcm"))
		if len(res.Statuses) != 1 || !isStatus(res.Statuses[0], statusSuccess) {
			t.Fatalf("store %d answered %+v, want success", i+1, res)
		}
	}
	rs := a.settle(1)
	archived := int64(0)
	for _, rc := range rs {
		archived += rc.Counts.FilesArchived
	}
	if archived != 1 {
		t.Fatalf("%d files archived from two sends of one file, want 1: %+v", archived, rs)
	}
	sent := corpusBytes(t, "MR_small.dcm")
	uid := uidOf(t, sent)
	var first tenant.Reception
	for _, rc := range rs {
		if rc.Counts.FilesArchived == 1 {
			first = rc
		}
	}
	obj, ok := a.archived(first)[uid]
	if !ok || sum(dataSet(t, obj)) != sum(dataSet(t, sent)) {
		t.Fatal("the archived copy is not the data set sent")
	}

	res := scu(t, py, s, "store", "SCANNER", "ARCHIVE", corpusPath("MR_small_changed.dcm"))
	if len(res.Statuses) != 1 || !isStatus(res.Statuses[0], statusSuccess) {
		t.Fatalf("a different file of a held instance answered %+v, want success", res)
	}
	a.settle(len(rs) + 1)
	qs, _, err := a.store.ListQuarantined(a.ctx, tenant.QuarantineFilter{}, master.Page{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(qs) != 1 || qs[0].Reason != tenant.QuarantineDifferentFile || !qs[0].ContentKept {
		t.Fatalf("quarantine %+v, want one different file with its bytes", qs)
	}
	if obj := a.archived(first)[uid]; !bytes.Equal(dataSet(t, obj), dataSet(t, sent)) {
		t.Fatal("the archived copy changed after a different file of its instance came")
	}
}
