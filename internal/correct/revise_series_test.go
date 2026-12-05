// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// reviseItem is reviseRequest's file as one item of a batch.
func (r *rig) reviseItem(t *testing.T, e *Engine, s tenant.CatalogSeries, uid string) ReviseItem {
	t.Helper()
	req, nb := r.reviseRequest(t, e, s, uid)
	return ReviseItem{Instance: uid, OldSHA256: req.OldSHA256, File: nb, Profile: req.Profile}
}

// TestReviseSeriesPublishesSomeInstancesOfASeriesAsOneCorrection guards the
// batch publish of a profile re-run: two of a series' instances move to
// revision 2 in one correction, with their bytes the ones given and the
// series' metadata naming their new keys, while the instance between them
// stays at its revision; a batch with one stale checksum publishes nothing;
// and one undo puts both back.
func TestReviseSeriesPublishesSomeInstancesOfASeriesAsOneCorrection(t *testing.T) {
	onBoth(t, testReviseSeriesPublishesSomeInstancesOfASeriesAsOneCorrection)
}

// testReviseSeriesPublishesSomeInstancesOfASeriesAsOneCorrection is
// TestReviseSeriesPublishesSomeInstancesOfASeriesAsOneCorrection on one
// database.
func testReviseSeriesPublishesSomeInstancesOfASeriesAsOneCorrection(t *testing.T, pg bool) {
	r := newRig(t, pg)
	e := r.editEngine()
	r.archive(studyFiles[:7]...)
	s := r.seriesWith(3)
	path := pathOf(s)
	before := r.held(path)
	target := tenant.CorrectionTarget{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
	a, b := r.reviseItem(t, e, s, before[0].SOPInstanceUID), r.reviseItem(t, e, s, before[2].SOPInstanceUID)
	req := ReviseSeriesRequest{Target: target, Items: []ReviseItem{b, a}, Values: []EditChange{setDescription("Calcium score")},
		Reason: "profile re-run", Audit: r.audit()}

	stale := req
	staleB := b
	staleB.OldSHA256 = tenant.SHA256{1}
	stale.Items = []ReviseItem{a, staleB}
	if _, err := e.ReviseSeries(r.ctx, stale); !errors.Is(err, tenant.ErrTargetChanged) {
		t.Fatalf("a batch with a changed instance answered %v, want ErrTargetChanged", err)
	}
	r.wantNoEdit(t, s, before)

	c, err := e.ReviseSeries(r.ctx, req)
	if err != nil || c.State != record.StateCommitted || c.Kind != record.KindEdit {
		t.Fatalf("the batch = %s %s (%q), %v", c.Kind, c.State, c.StateReason, err)
	}
	if c.Counts.Instances != 2 {
		t.Fatalf("the batch's correction covers %d instances, want 2", c.Counts.Instances)
	}
	if got, _, err := r.p.ListCorrections(r.ctx, tenant.CorrectionFilter{}, master.Page{Limit: 10}); err != nil || len(got) != 1 {
		t.Fatalf("the batch made %d corrections (%v), want one", len(got), err)
	}
	after := r.held(path)
	files := map[string][]byte{a.Instance: a.File, b.Instance: b.File}
	for i, in := range after {
		want := before[i].Key
		if files[in.SOPInstanceUID] != nil {
			want, _ = layout.RevisionKey(path, in.SOPInstanceUID, 2)
		}
		if in.Key != want {
			t.Fatalf("instance %d is at %s, want %s", i, in.Key, want)
		}
		got, err := readAll(r.ctx, r.storage, in.Key, in.Size)
		if err != nil {
			t.Fatal(err)
		}
		if f := files[in.SOPInstanceUID]; f != nil && !bytes.Equal(got, f) {
			t.Fatalf("instance %d's new revision is not the file given", i)
		}
	}
	targets, err := e.editTargets(r.ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := e.seriesLines(r.ctx, targets)
	if err != nil {
		t.Fatal(err)
	}
	for i, in := range after {
		var line sidecar.Instance
		if err := json.Unmarshal(lines[in.SOPInstanceUID], &line); err != nil || line.Key != in.Key {
			t.Fatalf("the series' metadata names instance %d at %q, want %s (%v)", i, line.Key, in.Key, err)
		}
	}
	if sc, err := r.p.CatalogSeries(r.ctx, path); err != nil || sc.Values.SeriesDescription != "Calcium score" {
		t.Fatalf("the catalog's description is %q (%v)", sc.Values.SeriesDescription, err)
	}
	if _, err := e.Undo(r.ctx, c.ID, "the older version was right", r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	for i, in := range r.held(path) {
		if in.Key != before[i].Key {
			t.Fatalf("after the undo instance %d is at %s, want %s", i, in.Key, before[i].Key)
		}
	}
}

// TestReviseSeriesRefusesWhatIsNotABatchOfOneSeries guards the request's
// bounds: a target that names an instance, no items, an instance named
// twice, and an item that is not an instance of the series are each
// refused, and nothing is recorded.
func TestReviseSeriesRefusesWhatIsNotABatchOfOneSeries(t *testing.T) {
	r := newRig(t, false)
	e := r.editEngine()
	r.archive(studyFiles[:7]...)
	s := r.seriesWith(3)
	before := r.held(pathOf(s))
	target := tenant.CorrectionTarget{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
	a := r.reviseItem(t, e, s, before[0].SOPInstanceUID)
	one := target
	one.Instance = a.Instance
	foreign := a
	foreign.Instance = "1.2.3.4.5.6.7.8.9"
	for _, c := range []struct {
		name string
		req  ReviseSeriesRequest
	}{
		{"an instance target", ReviseSeriesRequest{Target: one, Items: []ReviseItem{a}}},
		{"no items", ReviseSeriesRequest{Target: target}},
		{"an instance twice", ReviseSeriesRequest{Target: target, Items: []ReviseItem{a, a}}},
		{"an instance of no such series", ReviseSeriesRequest{Target: target, Items: []ReviseItem{a, foreign}}},
	} {
		c.req.Reason, c.req.Audit = "profile re-run", r.audit()
		if _, err := e.ReviseSeries(r.ctx, c.req); err == nil {
			t.Errorf("%s: the batch was published", c.name)
		}
	}
	r.wantNoEdit(t, s, before)
}

// TestReviseSeriesPublishesALargeSeriesInSeveralBatches guards a series
// whose re-run needs more than one batch: a second batch of the instance the
// first left alone is published within the first's grace period, so every
// changed instance of the series reaches its next revision, and the two are
// undone in the reverse order.
func TestReviseSeriesPublishesALargeSeriesInSeveralBatches(t *testing.T) {
	onBoth(t, testReviseSeriesPublishesALargeSeriesInSeveralBatches)
}

// testReviseSeriesPublishesALargeSeriesInSeveralBatches is
// TestReviseSeriesPublishesALargeSeriesInSeveralBatches on one database.
func testReviseSeriesPublishesALargeSeriesInSeveralBatches(t *testing.T, pg bool) {
	r := newRig(t, pg)
	e := r.editEngine()
	r.archive(studyFiles[:7]...)
	s := r.seriesWith(3)
	path := pathOf(s)
	before := r.held(path)
	target := tenant.CorrectionTarget{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
	first := ReviseSeriesRequest{Target: target, Items: []ReviseItem{r.reviseItem(t, e, s, before[0].SOPInstanceUID),
		r.reviseItem(t, e, s, before[2].SOPInstanceUID)}, Reason: "profile re-run", Audit: r.audit()}
	c1, err := e.ReviseSeries(r.ctx, first)
	if err != nil || c1.State != record.StateCommitted {
		t.Fatalf("the first batch = %s (%q), %v", c1.State, c1.StateReason, err)
	}
	second := ReviseSeriesRequest{Target: target, Items: []ReviseItem{r.reviseItem(t, e, s, before[1].SOPInstanceUID)},
		Reason: "profile re-run", Audit: r.audit()}
	c2, err := e.ReviseSeries(r.ctx, second)
	if err != nil || c2.State != record.StateCommitted {
		t.Fatalf("the second batch of the series = %s (%q), %v", c2.State, c2.StateReason, err)
	}
	for i, in := range r.held(path)[:3] {
		if want, _ := layout.RevisionKey(path, in.SOPInstanceUID, 2); in.Key != want {
			t.Fatalf("instance %d is at %s after both batches, want %s", i, in.Key, want)
		}
	}
	if _, err := e.Undo(r.ctx, c1.ID, "the older version was right", r.audit(), nil); err == nil {
		t.Fatal("the first batch was undone before the second")
	}
	for _, id := range []string{c2.ID, c1.ID} {
		if _, err := e.Undo(r.ctx, id, "the older version was right", r.audit(), nil); err != nil {
			t.Fatal(err)
		}
	}
	for i, in := range r.held(path) {
		if in.Key != before[i].Key {
			t.Fatalf("after the undos instance %d is at %s, want %s", i, in.Key, before[i].Key)
		}
	}
}
