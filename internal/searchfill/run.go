// SPDX-License-Identifier: Apache-2.0

package searchfill

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/receive/storedheader"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Store is what a backfill does with the tenant's database.
type Store interface {
	tenant.SearchBackfills
	tenant.SearchExtras
}

// Storages opens the storages a pass reads, each once, and closes them at
// its end: package checkedread's Stores is one.
type Storages interface {
	// Get returns the storage named name, opening it on first use.
	Get(ctx context.Context, name string) (blob.Store, error)
	// Close closes every storage opened.
	Close()
}

// Config is what a Runner needs.
type Config struct {
	// Store is the tenant's database, each write fenced as the caller's
	// background work fences it.
	Store Store
	// Storages opens the storages the series' metadata is read from.
	Storages func(ctx context.Context) (Storages, error)
	// HeaderLimit returns the most bytes of a file read as its header
	// (receiver.header-limit), for a series whose metadata file omitted the
	// data set its values are read from; nil is header.MaxHeader.
	HeaderLimit func(ctx context.Context) (int64, error)
	// Page is how many series one write holds, 1 to tenant.MaxSearchBackfillPage;
	// zero is DefaultPage.
	Page int
	// Now is the clock the job's times come from.
	Now func() time.Time
	// Log receives a pass's notes; nil discards them.
	Log *slog.Logger
}

// MaxStalePages is how many times a pass reads a page again because a series
// of it changed meanwhile, before it stops with the error and leaves the
// page to the next pass.
const MaxStalePages = 3

// DefaultPage is the series one write holds when Config.Page is zero: a page
// is one transaction of a few hundred rows, each a row and its values.
const DefaultPage = 200

// maxPageHeaders is the bytes of headers the rows of one page carry to their
// write (search.Row.Header) before the page ends: a header a metadata file
// holds is at most sidecar.MaxDataset long, but one read from its instance's
// file may be as long as the header limit, and a page of those would hold
// hundreds of them at once.
const maxPageHeaders = 64 << 20

// Runner runs search backfill jobs.
type Runner struct {
	cfg Config
}

// New returns a Runner, or an Invalid error for a Config that lacks a part.
func New(cfg Config) (*Runner, error) {
	if cfg.Store == nil || cfg.Storages == nil || cfg.Now == nil {
		return nil, fault.New(fault.Invalid, "searchfill: a runner needs a store, storages and a clock")
	}
	if cfg.Page == 0 {
		cfg.Page = DefaultPage
	}
	if cfg.Page < 1 || cfg.Page > tenant.MaxSearchBackfillPage {
		return nil, fault.New(fault.Invalid, "searchfill: a page holds 1 to the most a write takes")
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Runner{cfg: cfg}, nil
}

// Result is what a pass did.
type Result struct {
	// Ended says the job has ended, by this pass or before it.
	Ended bool
	// Written counts the series this pass wrote or skipped.
	Written int
}

// Run takes the job as far as it goes: page after page from the place it
// stands at, until the last series, then its end. It returns when ctx ends or
// on the first error, the job left where the last page put it.
func (r *Runner) Run(ctx context.Context, jobID string) (Result, error) {
	var res Result
	job, err := r.cfg.Store.SearchBackfillJob(ctx, jobID)
	if err != nil {
		return res, err
	}
	if job.Job.State.Ended() {
		res.Ended = true
		return res, nil
	}
	if job.Removes.No != 0 {
		return r.remove(ctx, jobID)
	}
	sts, err := r.cfg.Storages(ctx)
	if err != nil {
		return res, err
	}
	defer sts.Close()
	after := job.After
	stale := 0
	instances := job.FillsInstances()
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		seriesList, err := r.cfg.Store.SearchBackfillSeries(ctx, after, r.cfg.Page)
		if err != nil {
			return res, err
		}
		if len(seriesList) == 0 {
			ended, err := r.cfg.Store.EndSearchBackfill(ctx, jobID, r.cfg.Now())
			if err != nil {
				return res, err
			}
			res.Ended = ended.State.Ended()
			return res, nil
		}
		rows := make([]tenant.SearchBackfillRow, 0, len(seriesList))
		carried, headers := 0, 0
		for _, s := range seriesList {
			row, lines, skipped, err := r.read(ctx, sts, s, instances)
			if err != nil {
				return res, err
			}
			if len(job.Extras) > 0 {
				// Only the extra attributes' values are written: the header
				// they are read from is not carried in the page.
				row = row.WithExtras(job.Extras)
			}
			// A page of several series carries and writes a bounded number
			// of instance rows: it ends before the series that would pass
			// the bound, which begins the next. A series writes a row for
			// each instance the catalog counts in it, whether its lines were
			// read or not (a skipped series writes the catalog's columns).
			n := 0
			if instances {
				n = max(len(lines), int(min(s.Instances, int64(tenant.MaxSearchBackfillInstances)+1)))
			}
			if len(rows) > 0 && carried+n > tenant.MaxSearchBackfillInstances {
				break
			}
			carried += n
			rows = append(rows, tenant.SearchBackfillRow{ID: s.ID, Correction: s.Correction, Manifest: s.Manifest, Lowest: s.Lowest, Row: row,
				Skipped: skipped, Instances: lines})
			if headers += len(row.Header); headers >= maxPageHeaders {
				break
			}
		}
		got, err := r.cfg.Store.ApplySearchBackfill(ctx, tenant.SearchBackfillApply{JobID: jobID, After: after, Rows: rows, Now: r.cfg.Now()})
		if errors.Is(err, tenant.ErrSearchBackfillStale) && stale < MaxStalePages {
			// A series of the page changed after its metadata was read: the
			// page is listed and read again, which finds the change.
			stale++
			continue
		}
		if err != nil {
			if fault.KindOf(err) == fault.Precondition {
				// The job ended (canceled) or another runner wrote the page:
				// nothing is left for this pass to write.
				cur, jerr := r.cfg.Store.SearchBackfillJob(ctx, jobID)
				res.Ended = jerr == nil && cur.Job.State.Ended()
				if res.Ended {
					return res, nil
				}
			}
			return res, err
		}
		res.Written += len(rows)
		stale = 0
		after = got.After
	}
}

// remove takes a job that removes an extra attribute as far as it goes: page
// after page of its rows deleted (tenant.SearchExtras.RemoveSearchExtraRows),
// until the last, which deletes the attribute and ends the job. It reads no
// storage.
func (r *Runner) remove(ctx context.Context, jobID string) (Result, error) {
	var res Result
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		j, err := r.cfg.Store.RemoveSearchExtraRows(ctx, jobID, r.cfg.Now())
		if err != nil {
			return res, err
		}
		if j.State.Ended() {
			res.Ended = true
			return res, nil
		}
		res.Written++
	}
}

// read returns the row of the series from the line of its metadata file its
// values are read from (SearchBackfillSeries.Lowest), and true for a series
// whose metadata is missing, not in its form or without that line, which is
// skipped. With instances, it reads every line too and returns
// each instance's row, read from the data set its line keeps as the archive
// step reads it (search.ExtractInstanceJSON); a later line not in its form
// ends the lines there, and the series keeps the row that line gave:
// the instances no line read names are written with the catalog's columns
// only, their values missing, never false. So is an instance whose line
// omitted its data set for its length, as the archive step writes it, while
// the series' row is read from that instance's file (rowOf): when the file
// gives no header the series is skipped, or, with instances, keeps its row
// and has its instances' written. A storage that does not answer, or a
// metadata file that cannot be read, is an error: the pass stops.
func (r *Runner) read(ctx context.Context, sts Storages, s tenant.SearchBackfillSeries, instances bool) (search.Row, []tenant.SearchBackfillInstance, bool, error) {
	key, err := layout.MetadataKey(s.Path)
	if err != nil {
		return search.Row{}, nil, true, nil
	}
	st, err := sts.Get(ctx, s.Storage)
	if err != nil {
		return search.Row{}, nil, false, err
	}
	rc, err := st.Read(ctx, key, 0, -1)
	if fault.KindOf(err) == fault.NotFound {
		return search.Row{}, nil, true, nil
	}
	if err != nil {
		return search.Row{}, nil, false, err
	}
	defer func() { _ = rc.Close() }()
	rd := sidecar.NewReader(rc)
	var row search.Row
	var lines []tenant.SearchBackfillInstance
	found := false
	// What the series' omitted data sets may take of storage reads, in all.
	var limit int64
	if r.cfg.HeaderLimit != nil {
		if limit, err = r.cfg.HeaderLimit(ctx); err != nil {
			return search.Row{}, nil, false, err
		}
	}
	budget := headerBudget(limit)
	for {
		line, _, err := rd.Next()
		switch {
		case errors.Is(err, io.EOF), errors.Is(err, sidecar.ErrFormat):
			return row, lines, !found, nil
		case err != nil:
			return search.Row{}, nil, false, err
		case rd.Version() != sidecar.Version || rd.Series() == nil:
			return search.Row{}, nil, true, nil
		}
		// The file the series' search values are read from is the held one
		// of the lowest SOP Instance UID, as the archive step reads them,
		// and not always the first line: a deleted instance keeps its line
		// until its purge, and its values are not the series' meanwhile.
		if !found && (s.Lowest == "" || line.SOPInstanceUID == s.Lowest) {
			found = true
			unread := false
			if row, unread, err = r.rowOf(ctx, st, s, line); err != nil {
				return search.Row{}, nil, false, err
			}
			if !instances {
				return row, nil, unread, nil
			}
		}
		if instances {
			ir := search.ExtractInstanceJSON(line.Dataset)
			if line.DatasetOmitted {
				if ir, err = r.longInstanceRow(ctx, st, line, &budget); err != nil {
					return search.Row{}, nil, false, err
				}
			}
			lines = append(lines, tenant.SearchBackfillInstance{UID: line.SOPInstanceUID, Key: line.Key, Row: ir})
		}
	}
}

// longInstanceRow returns the instance row of a line that omitted its data
// set for its length (sidecar.MaxDataset), read from the instance's file as
// the archive step read it, so a search by the instance's attribute finds it
// after a fill. Each read is charged to budget by the header bytes it gave,
// not by the file, whose pixels are never read. A file that gives no header
// (storedheader.Unreadable), or one that finds the budget spent, gives the
// catalog's columns only. A storage that does not answer is an error.
func (r *Runner) longInstanceRow(ctx context.Context, st blob.Store, line sidecar.Instance, budget *int64) (search.InstanceRow, error) {
	if *budget <= 0 {
		return search.InstanceRow{}, nil
	}
	bound := *budget
	if r.cfg.HeaderLimit != nil {
		limit, err := r.cfg.HeaderLimit(ctx)
		if err != nil {
			return search.InstanceRow{}, err
		}
		if limit > 0 {
			bound = min(limit, bound)
		}
	}
	js, err := storedheader.Dataset(ctx, st, line.Key, line.Size, bound)
	var tooLarge *header.TooLargeError
	switch {
	case err == nil:
		*budget -= int64(len(js))
		return search.ExtractInstanceJSON(js), nil
	case errors.As(err, &tooLarge):
		*budget -= bound
		return search.InstanceRow{}, nil
	case storedheader.Unreadable(err):
		return search.InstanceRow{}, nil
	}
	return search.InstanceRow{}, err
}

// rowOf returns the search row of the series read from line, the line of the
// file its values are read from. A data set the line omitted for its length
// (sidecar.MaxDataset) is read from the file itself, as the archive step read
// it, so the row is the one the archive made; read as "no attribute", it
// would empty a row that has its values. True is a file that gives no header
// (storedheader.Unreadable): the row returned is then the empty one, which
// replaces no row read from a file.
func (r *Runner) rowOf(ctx context.Context, st blob.Store, s tenant.SearchBackfillSeries, line sidecar.Instance) (search.Row, bool, error) {
	if !line.DatasetOmitted {
		return search.ExtractJSON(line.Dataset, line.SOPInstanceUID), false, nil
	}
	var bound int64
	if r.cfg.HeaderLimit != nil {
		var err error
		if bound, err = r.cfg.HeaderLimit(ctx); err != nil {
			return search.Row{}, false, err
		}
	}
	js, err := storedheader.Dataset(ctx, st, line.Key, line.Size, bound)
	switch {
	case err == nil:
		return search.ExtractJSON(js, line.SOPInstanceUID), false, nil
	case !storedheader.Unreadable(err):
		return search.Row{}, false, err
	}
	r.cfg.Log.Warn("search backfill: a series' values cannot be read from its file, whose header is too long for the series' metadata file; the series keeps the row it has",
		"patient", s.Path.Patient, "study", s.Path.Study, "series", s.Path.Series, "kind", fault.KindOf(err).String())
	return search.Row{}, true, nil
}

// headerBudget is the bytes of headers one series' reads may take together:
// the reader's own bound (header.MaxHeader), or receiver.header-limit when
// that is raised past it, so a header the archive step let through is read
// again by a fill.
func headerBudget(limit int64) int64 { return max(limit, int64(header.MaxHeader)) }
