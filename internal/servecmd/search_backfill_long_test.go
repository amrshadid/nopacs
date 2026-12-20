// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/searchfill"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// namedValues returns every value the search tables hold of the series found
// by the long file's patient's name, "" when none is.
func (r *workRig) namedValues() string {
	r.t.Helper()
	node, err := query.Parse(`PatientName prefix "CompressedSamples"`)
	if err != nil {
		r.t.Fatal(err)
	}
	var fields []string
	for _, a := range search.Attributes() {
		fields = append(fields, a.Keyword)
	}
	got, err := r.db.Search(r.ctx, tenant.SearchQuery{Level: query.LevelSeries, Condition: node, Fields: fields, Page: master.Page{Limit: 10}, Now: time.Now()})
	if err != nil {
		r.t.Fatal(err)
	}
	if len(got.Values) == 0 {
		return ""
	}
	return fmt.Sprint(got.Values)
}

// fillWithin runs a search backfill of field to its end with the header
// limit given and returns the job as it ended.
func (r *workRig) fillWithin(id, field string, limit int64) tenant.SearchBackfillJob {
	r.t.Helper()
	if _, err := r.raw().ExecContext(r.ctx, `UPDATE search_attributes SET state = 'building' WHERE field = ?`, field); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.db.QueueSearchBackfill(r.ctx, tenant.SearchBackfillQueue{ID: id, Field: field, KeyID: "K1234567890a", Now: time.Now()}, r.audit(), nil); err != nil {
		r.t.Fatal(err)
	}
	opener := r.w.opener
	opener.StaleUploadAge = -1
	tenantID := func(context.Context, string) (string, error) { return workTenantID, nil }
	run, err := searchfill.New(searchfill.Config{Store: r.db, Now: time.Now, Log: slog.New(slog.DiscardHandler),
		HeaderLimit: func(context.Context) (int64, error) { return limit, nil },
		Storages: func(context.Context) (searchfill.Storages, error) {
			return checkedread.NewStores(opener, tenantID, r.db, "lab"), nil
		}})
	if err != nil {
		r.t.Fatal(err)
	}
	if res, err := run.Run(r.ctx, id); err != nil || !res.Ended {
		r.t.Fatalf("the backfill of %s ended %v (%v), want it ended", field, res.Ended, err)
	}
	job, err := r.db.SearchBackfillJob(r.ctx, id)
	if err != nil {
		r.t.Fatal(err)
	}
	return job
}

// TestSearchBackfillOfAHeaderPastTheLineBound guards the backfill of a
// series whose metadata file omitted the data set its values are read from,
// longer than a line keeps: the row written is the one the archive wrote,
// read from the instance's file, whether the job fills an attribute or the
// instance rows, whose own rows are the archive's too. With that header past
// the header limit the series is counted as skipped and keeps the values it
// has, never replaced by a row that says it has none.
func TestSearchBackfillOfAHeaderPastTheLineBound(t *testing.T) {
	r := newWorkRig(t)
	p := r.pipeline()
	b, err := os.ReadFile(filepath.Join(workCorpus, "MR_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	if out := p.Accept(r.ctx, receive.Arrival{Receiver: "dimse", Body: bytes.NewReader(testkit.LongHeader(t, b, 6000)),
		Caller: tenant.Caller{CallingAETitle: "SCANNER", Address: "192.0.2.7:40000"}}); out.Status != receive.Received {
		t.Fatalf("outcome %v (%s)", out.Status, out.Reason)
	}
	r.accept(p, workStudy...)
	r.waitFor("the receptions to be archived", time.Minute, func() bool { return r.archived(2) })
	want, instances := r.namedValues(), r.instanceRows()
	if want == "" {
		t.Fatal("the archive wrote no row with the patient's name")
	}

	empty := func() {
		t.Helper()
		if _, err := r.raw().ExecContext(r.ctx, `UPDATE series_search SET manufacturer = NULL, manufacturer_folded = NULL, study_time = NULL`); err != nil {
			t.Fatal(err)
		}
	}
	empty()
	if j := r.fillWithin("sb-1", "Manufacturer", 0); j.Job.State != tenant.JobDone || j.Skipped != 0 {
		t.Errorf("the backfill ended %s with %d skipped, want done with none", j.Job.State, j.Skipped)
	}
	if got := r.namedValues(); got != want {
		t.Errorf("the backfilled row is %q, the archive wrote %q", got, want)
	}

	for _, tbl := range search.InstanceTables() {
		if _, err := r.raw().ExecContext(r.ctx, `DELETE FROM `+tbl); err != nil { // #nosec G202 -- the registry's table names.
			t.Fatal(err)
		}
	}
	if j := r.fillWithin("sb-2", search.InstanceRows, 0); j.Skipped != 0 {
		t.Errorf("the backfill of the instance rows skipped %d series, want none", j.Skipped)
	}
	if got := r.instanceRows(); !maps.Equal(got, instances) {
		t.Errorf("the backfilled instance rows are %v, the archive wrote %v", got, instances)
	}
	if got := r.namedValues(); got != want {
		t.Errorf("after the instance rows' backfill the series' row is %q, the archive wrote %q", got, want)
	}

	if j := r.fillWithin("sb-3", "Manufacturer", 1<<20); j.Skipped != 1 {
		t.Errorf("with the header past the limit %d series were skipped, want the one", j.Skipped)
	}
	r.fillWithin("sb-4", search.InstanceRows, 1<<20)
	if got := r.namedValues(); got != want {
		t.Errorf("a header past the limit left the row %q, want the one it had, %q", got, want)
	}
}
