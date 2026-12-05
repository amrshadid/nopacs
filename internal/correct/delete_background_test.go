// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"bytes"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestDeleteTokenSurvivesTheMetadataPass guards the confirm token of a
// delete against the background pass that rewrites a series' metadata file
// and records its digest: a person who previews a delete and confirms it
// moments later, while that pass runs over the patient's series, must not be
// refused for a change no person made. The pass changes the series' sidecar
// digest only, which the token does not name, so a preview made after the
// pass has the same fingerprint and the earlier token still confirms.
func TestDeleteTokenSurvivesTheMetadataPass(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	e := r.engine()
	s := r.seriesWith(2)
	target := tenant.CorrectionTarget{Patient: s.PatientLabel}
	pv, err := e.Preview(r.ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	rec := r.p.(tenant.SidecarRewrites)
	rewritten := 0
	for _, x := range r.seriesList() {
		if x.PatientLabel != s.PatientLabel {
			continue
		}
		path := pathOf(x)
		sk, _ := layout.MetadataKey(path)
		if _, err := rec.ForgetSidecar(r.ctx, x.SeriesUID, "main"); err != nil {
			t.Fatal(err)
		}
		w, err := r.storage.Put(r.ctx, sk, bytes.NewReader(append(readKey(t, r.storage, sk), '\n')))
		if err != nil {
			t.Fatal(err)
		}
		ok, err := rec.RecordSidecarRewritten(r.ctx, x.SeriesUID, "main", tenant.SHA256(w.SHA256), time.Now())
		if err != nil || !ok {
			t.Fatalf("the pass's record = %v, %v; want it recorded", ok, err)
		}
		rewritten++
	}
	if rewritten == 0 {
		t.Fatal("the patient has no series to rewrite")
	}
	again, err := e.Preview(r.ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if again.Confirm == "" || tenant.DeleteFingerprint(again.DeletePreview) != tenant.DeleteFingerprint(pv.DeletePreview) {
		t.Fatalf("a preview after the metadata pass answers another delete:\n before %+v\n after  %+v", pv.DeletePreview, again.DeletePreview)
	}
	c, err := e.Delete(r.ctx, DeleteRequest{Target: target, Reason: "consent withdrawn", Confirm: pv.Confirm, Audit: r.audit()})
	if err != nil || c.State != record.StateCommitted {
		t.Fatalf("a delete confirmed after the metadata pass = %s, %v; want committed", c.State, err)
	}
}
