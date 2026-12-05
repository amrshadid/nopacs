// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestDICOMwebRetrieveRecordsDamagedPrimary guards the record a retrieve
// leaves of a primary object that changed on its storage: the body is cut as
// before, and the instance is also marked with a damaged finding, read twice
// to be believed, so a repair or a replica can act before any scrub; a second
// retrieve leaves the one finding.
func TestDICOMwebRetrieveRecordsDamagedPrimary(t *testing.T) {
	t.Parallel()
	w := newWebFixture(t)
	mr := uidsOfFile(t, corpusFile(t, "MR_small.dcm"))
	held := w.a.held(t, seriesPathOf(t, w.a, mr))
	var in tenant.SeriesInstance
	for _, h := range held {
		if h.SOPInstanceUID == mr.sop {
			in = h
		}
	}
	changed := slices.Clone(w.a.sent[mr.sop])
	changed[len(changed)-1] ^= 0xFF
	if _, err := w.a.store.Put(context.Background(), in.Key, bytes.NewReader(changed)); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// The confirming read runs apart from the retrieve, which has ended
	// before it: the mark is waited for.
	marked := func() bool {
		deadline := time.Now().Add(10 * time.Second)
		for {
			marks, err := w.a.p.DamagedInstances(ctx, []string{mr.sop})
			if err != nil {
				t.Fatal(err)
			}
			if len(marks) == 1 || time.Now().After(deadline) {
				return len(marks) == 1
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	w.get(t, "studies/"+mr.studyUID+"/series/"+mr.seriesUID, "Accept", acceptStored)
	if !marked() {
		t.Fatal("the instance is not marked after a retrieve of a changed object")
	}
	w.get(t, "studies/"+mr.studyUID+"/series/"+mr.seriesUID, "Accept", acceptStored)
	got, _, err := w.a.p.ListScrubFindings(ctx, tenant.ScrubFindingFilter{}, master.Page{Limit: 20})
	if err != nil || len(got) != 1 {
		t.Fatalf("the findings are %+v, %v; want one", got, err)
	}
	if f := got[0]; f.Kind != tenant.FindingDamaged || f.Job != tenant.ReadFindingJob || f.Key != in.Key || f.ReplicaOf != "" ||
		f.FoundSHA256 == in.ArchivedSHA256 || *f.FoundSize != in.Size {
		t.Errorf("the finding reads %+v, want a damaged finding of the changed object found by a read", f)
	}
}
