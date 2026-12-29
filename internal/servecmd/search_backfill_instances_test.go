// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/searchfill"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// instanceRows reads every row of the tenant's instance search table by SOP
// Instance UID, as "class number acquisition date time frames echo temporal
// image-type" in brackets, NULL as "<nil>" and the Image Type values joined
// in their order.
func (r *workRig) instanceRows() map[string]string {
	r.t.Helper()
	rows, err := r.raw().QueryContext(r.ctx, `SELECT i.sop_instance_uid, i.sop_class_uid, i.instance_number, i.acquisition_number,
		i.content_date, i.content_time, i.number_of_frames, i.echo_numbers, i.temporal_position_identifier,
		(SELECT group_concat(v.image_type, '\') FROM (SELECT image_type FROM instance_search_image_type AS x
			WHERE x.instance_id = i.instance_id ORDER BY x.place) AS v)
		FROM instance_search AS i`)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var uid string
		vals := make([]any, 9)
		dest := []any{&uid}
		for i := range vals {
			dest = append(dest, &vals[i])
		}
		if err := rows.Scan(dest...); err != nil {
			r.t.Fatal(err)
		}
		out[uid] = fmt.Sprintf("%v", vals)
	}
	if err := rows.Err(); err != nil {
		r.t.Fatal(err)
	}
	return out
}

// TestSearchBackfillFillsInstanceRows guards the backfill of the instance
// rows as the server runs it over a real reception: the rows the archive
// wrote are removed and their state set building, as for instances archived
// before the rows were kept; a job queued for them reads every line of each
// series' metadata file through the storage, is stopped after its first
// series (as a restart does) and goes on from the database's place with a
// runner made anew; it ends done with the rows ready, and every instance has
// the row the archive wrote, value for value.
func TestSearchBackfillFillsInstanceRows(t *testing.T) {
	r := newWorkRig(t)
	p := r.pipeline()
	r.accept(p, workStudy...)
	r.accept(p, "MR_small.dcm")
	r.waitFor("the receptions to be archived", time.Minute, func() bool { return r.archived(2) })
	want := r.instanceRows()
	seriesList, err := r.db.SearchBackfillSeries(r.ctx, 0, 100)
	if err != nil || len(seriesList) < 3 {
		t.Fatalf("the archive holds %d series (%v), want at least 3", len(seriesList), err)
	}
	valued := 0
	for _, row := range want {
		if !strings.HasPrefix(row, "[<nil>") {
			valued++
		}
	}
	if len(want) < 3 || valued == 0 {
		t.Fatalf("the archive wrote %d instance rows, %d with a SOP Class UID: the comparison proves little", len(want), valued)
	}

	db := r.raw()
	for _, tbl := range search.InstanceTables() {
		if _, err := db.ExecContext(r.ctx, `DELETE FROM `+tbl); err != nil { // #nosec G202 -- the registry's table names.
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(r.ctx, `UPDATE search_attributes SET state = 'building' WHERE field = ?`, search.InstanceRows); err != nil {
		t.Fatal(err)
	}
	job, err := r.db.QueueSearchBackfill(r.ctx, tenant.SearchBackfillQueue{ID: "sb-i", Field: search.InstanceRows, KeyID: "K1234567890a",
		Now: time.Now()}, r.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}

	// The first pass stops after the first series: its second read cancels.
	ctx, cancel := context.WithCancel(r.ctx)
	reads := 0
	res, err := r.runner(&reads, 2, cancel).Run(ctx, job.ID)
	cancel()
	if err == nil || res.Ended || res.Written != 1 {
		t.Fatalf("the stopped pass wrote %d series, ended %v, error %v; want one series, not ended, an error", res.Written, res.Ended, err)
	}
	if got := r.instanceRows(); len(got) == 0 || len(got) >= len(want) {
		t.Fatalf("after the first series %d of %d instances have a row, want those of the first series alone", len(got), len(want))
	}
	reads = 0
	res, err = r.runner(&reads, 0, func() {}).Run(r.ctx, job.ID)
	if err != nil || !res.Ended || reads != len(seriesList)-1 {
		t.Fatalf("the resumed pass made %d reads, ended %v, error %v; want %d, ended", reads, res.Ended, err, len(seriesList)-1)
	}
	ended, err := r.db.SearchBackfillJob(r.ctx, job.ID)
	if err != nil || ended.Job.State != tenant.JobDone || ended.Skipped != 0 {
		t.Fatalf("the job is %+v (%v), want done with nothing skipped", ended, err)
	}
	var state string
	if err := db.QueryRowContext(r.ctx, `SELECT state FROM search_attributes WHERE field = ?`, search.InstanceRows).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "ready" {
		t.Errorf("the instance rows are %s after the job ended, want ready", state)
	}
	if got := r.instanceRows(); !maps.Equal(got, want) {
		for uid, w := range want {
			if got[uid] != w {
				t.Errorf("the backfilled row of %s is %q, the archive wrote %q", uid, got[uid], w)
			}
		}
		if len(got) != len(want) {
			t.Errorf("the backfill wrote %d instance rows, the archive %d", len(got), len(want))
		}
	}
}

// badLater is a storage whose metadata files read with their second
// instance's line not in the sidecar's form, as a file damaged past its
// first line is; it records the UID of each file's first line, and of
// each line from the damaged one on.
type badLater struct {
	blob.Store
	first, later map[string]bool
}

// Read reads the whole object and gives it back with the second instance's
// line replaced.
func (b badLater) Read(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	rc, err := b.Store.Read(ctx, key, offset, length)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, err
	}
	lines := bytes.Split(data, []byte("\n"))
	n := 0
	for i, l := range lines {
		var in struct {
			UID string `json:"sop_instance_uid"`
		}
		if i == 0 || json.Unmarshal(bytes.TrimSuffix(l, []byte(",")), &in) != nil || in.UID == "" {
			continue
		}
		if n++; n == 1 {
			b.first[in.UID] = true
			continue
		}
		b.later[in.UID] = true
		if n == 2 {
			lines[i] = []byte(`{"sop_instance_uid":"not a line"},`)
		}
	}
	return io.NopCloser(bytes.NewReader(bytes.Join(lines, []byte("\n")))), nil
}

// badStores wraps the storages a pass reads in badLater.
type badStores struct {
	searchfill.Storages
	first, later map[string]bool
}

// Get returns the storage wrapped.
func (s badStores) Get(ctx context.Context, name string) (blob.Store, error) {
	st, err := s.Storages.Get(ctx, name)
	if err != nil {
		return nil, err
	}
	return badLater{Store: st, first: s.first, later: s.later}, nil
}

// TestSearchBackfillKeepsASeriesDamagedPastItsFirstLine guards a series
// whose metadata file holds a line not in its form after its first: the
// series is not skipped (its row, read from the first line, is written),
// the instances of the lines read before the damaged one are given their
// rows, and those from it on the catalog's columns only, their values
// missing, never false.
func TestSearchBackfillKeepsASeriesDamagedPastItsFirstLine(t *testing.T) {
	r := newWorkRig(t)
	p := r.pipeline()
	r.accept(p, workStudy...)
	r.waitFor("the reception to be archived", time.Minute, func() bool { return r.archived(1) })
	want := r.instanceRows()
	db := r.raw()
	for _, tbl := range search.InstanceTables() {
		if _, err := db.ExecContext(r.ctx, `DELETE FROM `+tbl); err != nil { // #nosec G202 -- the registry's table names.
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(r.ctx, `UPDATE search_attributes SET state = 'building' WHERE field = ?`, search.InstanceRows); err != nil {
		t.Fatal(err)
	}
	job, err := r.db.QueueSearchBackfill(r.ctx, tenant.SearchBackfillQueue{ID: "sb-i", Field: search.InstanceRows, KeyID: "K1234567890a",
		Now: time.Now()}, r.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	first, later := map[string]bool{}, map[string]bool{}
	opener := r.w.opener
	opener.StaleUploadAge = -1
	tenantID := func(context.Context, string) (string, error) { return "T0000000000001", nil }
	run, err := searchfill.New(searchfill.Config{Store: r.db, Page: 100, Now: time.Now, Log: slog.New(slog.DiscardHandler),
		Storages: func(context.Context) (searchfill.Storages, error) {
			return badStores{Storages: checkedread.NewStores(opener, tenantID, r.db, "lab"), first: first, later: later}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := run.Run(r.ctx, job.ID)
	if err != nil || !res.Ended {
		t.Fatalf("the pass ended %v with %v, want it ended", res.Ended, err)
	}
	if len(later) == 0 {
		t.Fatal("no series has a second instance: the test proves nothing")
	}
	ended, err := r.db.SearchBackfillJob(r.ctx, job.ID)
	if err != nil || ended.Skipped != 0 {
		t.Fatalf("the job is %+v (%v), want no series skipped", ended, err)
	}
	got := r.instanceRows()
	missing := fmt.Sprintf("%v", make([]any, 9))
	for uid, w := range want {
		switch {
		case later[uid] && got[uid] != missing:
			t.Errorf("the row of %s, from the damaged line on, is %q, want the catalog's columns only", uid, got[uid])
		case first[uid] && got[uid] != w:
			t.Errorf("the row of %s, a first line, is %q, the archive wrote %q", uid, got[uid], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("the backfill wrote %d instance rows, the archive %d", len(got), len(want))
	}
}

// TestTheServerBackfillsTheInstanceRowsByItself guards a tenant whose
// instances were archived before it kept their search rows (one an earlier
// version archived, upgraded): the server's loop queues their backfill by
// itself, signed as the server's step, and runs it, so a search of
// instances is answered without anyone asking for the backfill; it queues
// it once a run, never again once the rows were asked for.
func TestTheServerBackfillsTheInstanceRowsByItself(t *testing.T) {
	r := newWorkRig(t)
	p := r.pipeline()
	r.accept(p, workStudy...)
	r.waitFor("the receptions to be archived", time.Minute, func() bool { return r.archived(1) })
	want := r.instanceRows()
	if len(want) == 0 {
		t.Fatal("the archive wrote no instance rows")
	}
	db := r.raw()
	for _, tbl := range search.InstanceTables() {
		if _, err := db.ExecContext(r.ctx, `DELETE FROM `+tbl); err != nil { // #nosec G202 -- the registry's table names.
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(r.ctx, `UPDATE search_attributes SET state = 'building' WHERE field = ?`, search.InstanceRows); err != nil {
		t.Fatal(err)
	}

	loop := &tenantSearchFills{w: r.w, name: "lab", st: r.db, log: slog.New(slog.DiscardHandler)}
	backfills := func() []tenant.Job {
		jobs, _, err := r.db.ListJobs(r.ctx, tenant.JobFilter{}, master.Page{Limit: master.MaxPageLimit})
		if err != nil {
			t.Fatal(err)
		}
		var out []tenant.Job
		for _, j := range jobs {
			if j.Kind == tenant.JobSearchBackfill {
				out = append(out, j)
			}
		}
		return out
	}
	deadline := time.Now().Add(time.Minute)
	for {
		if _, err := loop.once(r.ctx); err != nil {
			t.Fatal(err)
		}
		s, err := r.db.SearchInstanceRows(r.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if s.Ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the instance rows are still building; backfills %+v", backfills())
		}
		time.Sleep(10 * time.Millisecond)
	}
	jobs := backfills()
	if len(jobs) != 1 || jobs[0].State != tenant.JobDone {
		t.Fatalf("backfills after the loop: %+v, want one, done", jobs)
	}
	if got := r.instanceRows(); !maps.Equal(got, want) {
		t.Errorf("the server's backfill wrote %d instance rows, the archive %d: %v, want %v", len(got), len(want), got, want)
	}
	entries, _, err := r.db.ListAudit(r.ctx, master.AuditFilter{}, master.Page{Limit: master.MaxPageLimit})
	if err != nil {
		t.Fatal(err)
	}
	signed := 0
	for _, e := range entries {
		if e.Method == searchBackfillAutomaticMethod {
			signed++
			if e.LocalUser != "server" || e.KeyID != "" || e.Object != jobs[0].ID {
				t.Errorf("the backfill's entry is %+v, want the server's, of job %s", e, jobs[0].ID)
			}
		}
	}
	if signed != 1 {
		t.Errorf("%d entries of the server's backfill, want 1", signed)
	}

	// The rows building again in the same run (a backfill that failed
	// leaves them so) are not queued again: a failed job is read, not
	// repeated every pass.
	if _, err := db.ExecContext(r.ctx, `UPDATE search_attributes SET state = 'building' WHERE field = ?`, search.InstanceRows); err != nil {
		t.Fatal(err)
	}
	if busy, err := loop.once(r.ctx); err != nil || busy {
		t.Fatalf("a second pass: busy %v, error %v; want nothing queued", busy, err)
	}
	if n := len(backfills()); n != 1 {
		t.Errorf("%d backfills after a second pass, want still 1", n)
	}
}
