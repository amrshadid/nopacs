// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// snapshot makes a dataset snapshot of every instance the rig archived and
// returns it.
func (r *rig) snapshot() tenant.Dataset {
	r.t.Helper()
	page, err := r.p.ListSeries(r.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 100})
	if err != nil || len(page.Items) == 0 {
		r.t.Fatalf("the rig's series: %v, %v", page.Items, err)
	}
	var uids []string
	for _, s := range page.Items {
		uids = append(uids, s.SeriesUID)
	}
	d, err := r.p.CreateDataset(r.ctx, tenant.NewDataset{ID: "snap-kept", By: "Alice1234567", Description: "training set", UIDs: uids, MaxMembers: 1000, MaxDatasets: 10, Now: time.Now}, r.audit())
	if err != nil {
		r.t.Fatal(err)
	}
	return d
}

// linesIn returns the list of a snapshot's members as p holds it.
func (r *rig) linesIn(p tenant.Pipeline) (string, map[tenant.DatasetMemberState]int) {
	r.t.Helper()
	got, next, err := p.ListDatasetMembers(r.ctx, "snap-kept", false, master.Page{Limit: 1000})
	if err != nil || next != "" {
		r.t.Fatal(err)
	}
	lines, states := "", map[tenant.DatasetMemberState]int{}
	for _, m := range got {
		lines += m.Line()
		states[m.State]++
	}
	return lines, states
}

// TestABroughtBackTenantKeepsItsDatasets guards a snapshot across the ways a
// tenant is brought back: a restore of a backup and an import of an export
// hold it with the same totals, digest and list of members, and its instances
// are still found current; a snapshot lost there would leave a published
// digest with nothing behind it.
func TestABroughtBackTenantKeepsItsDatasets(t *testing.T) {
	same := func(t *testing.T, what string, r *rig, p tenant.Pipeline, want tenant.Dataset, lines string) {
		t.Helper()
		got, err := p.Dataset(r.ctx, want.ID)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if !got.Created.Equal(want.Created) || got.Digest != want.Digest || got.Members != want.Members || got.Bytes != want.Bytes || got.Description != want.Description {
			t.Errorf("%s holds the snapshot as %+v, made as %+v", what, got, want)
		}
		if l, states := r.linesIn(p); l != lines || states[tenant.DatasetCurrent] != int(want.Members) {
			t.Errorf("%s holds the members (%v)\n%swant\n%s", what, states, l, lines)
		}
	}
	t.Run("restore", func(t *testing.T) {
		onBoth(t, func(t *testing.T, pg bool) {
			r := newRig(t, pg)
			r.archive(studyFiles[:2]...)
			d := r.snapshot()
			lines, _ := r.linesIn(r.p)
			path, _ := r.backup()
			if _, err := r.restoreFresh(path); err != nil {
				t.Fatal(err)
			}
			same(t, "a restore", r, r.p, d, lines)
		})
	})
	t.Run("export and import", func(t *testing.T) {
		r := newRig(t, false)
		r.archive(studyFiles[:2]...)
		d := r.snapshot()
		lines, _ := r.linesIn(r.p)
		path, _, key := r.export()
		tg := newTarget(t, r)
		if _, err := tg.importInto(r, path, key, false); err != nil {
			t.Fatal(err)
		}
		row, err := tg.m.TenantByName(r.ctx, "lab")
		if err != nil {
			t.Fatal(err)
		}
		st, err := OpenTenant(r.ctx, tg.keys, tg.dataDir, row)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = st.Close() }()
		same(t, "an import", r, st.(tenant.Pipeline), d, lines)
	})
}
