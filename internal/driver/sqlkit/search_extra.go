// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"database/sql"
	"log/slog"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's extra search attributes (tenant.SearchExtras), as SQL both
// drivers run: their list (search.ExtraDefinitions), their rows
// (search.ExtraTable, written beside the series' row by WriteSearch), and
// the jobs that fill and remove one, which are search backfill jobs: a fill
// covers the attribute's keyword, a removal the keyword after
// removeExtraPrefix.

// removeExtraPrefix begins the field of a search backfill job that removes
// an extra attribute: the keyword follows it. No keyword holds a colon.
const removeExtraPrefix = "remove:"

// extraColumns are the columns of an extra attribute's definition, in the
// order scanExtra reads them.
const extraColumns = `attr_no, field, kind, state, added, added_by`

// scanExtra reads one definition of extraColumns.
func scanExtra(r Row) (tenant.SearchExtra, error) {
	var x tenant.SearchExtra
	var added DBTime
	err := r.Scan(&x.No, &x.Keyword, &x.Kind, &x.State, &added, &x.AddedBy)
	x.Added = added.T
	return x, err
}

// extrasIn returns the tenant's extra attributes in the caller's transaction,
// in order of number, each row read with lock.
func extrasIn(ctx context.Context, tx SendingTx, lock string) ([]tenant.SearchExtra, error) {
	var out []tenant.SearchExtra
	err := tx.Query(ctx, `SELECT `+extraColumns+` FROM `+search.ExtraDefinitions+` ORDER BY attr_no`+lock, nil, func(r Row) error {
		x, err := scanExtra(r)
		out = append(out, x)
		return err
	})
	return out, err
}

// writtenExtras returns the extra attributes the archive writes the rows of
// (search.Extra.Written): those being filled and those ready.
func writtenExtras(ctx context.Context, tx SendingTx) ([]search.Extra, error) {
	all, err := extrasIn(ctx, tx, "")
	if err != nil {
		return nil, err
	}
	var out []search.Extra
	for _, x := range all {
		if x.Written() {
			out = append(out, x.Extra)
		}
	}
	return out, nil
}

// writeExtraRows gives the series with the id, whose search row WriteSearch
// has just written from row, the rows of each extra attribute the archive
// writes, in the caller's transaction: read from the row's header when it has
// one, so an attribute added since the row was read is not missed; else the
// values the row was read with (search.Row.Extra), an attribute the row does
// not name keeping the rows it has, since the row was read before it was
// added. A row with no values (search.NoSource) leaves every attribute with
// none. The attributes are read after the row is written: a change of them
// holds off the writers of the row first (SendingDialect.HoldSearchWrites),
// so this write sees the change, or ended before it began.
func writeExtraRows(ctx context.Context, tx SendingTx, seriesID int64, row search.Row) error {
	extras, err := writtenExtras(ctx, tx)
	if err != nil || len(extras) == 0 {
		return err
	}
	cells := row.Extra
	switch {
	case row.Source == search.NoSource:
		cells = search.ExtractExtras(nil, extras)
	case row.Header != nil:
		cells = search.ExtractExtras(row.Header, extras)
	}
	for _, x := range extras {
		c, ok := cells[x.Keyword]
		if !ok {
			continue
		}
		if err := putExtra(ctx, tx, "", seriesID, x, c); err != nil {
			return err
		}
	}
	return nil
}

// putExtra replaces the rows of one extra attribute of a series with those of
// its cell: the series' held rows, or, with correction, the rows of the series
// that delete hid.
func putExtra(ctx context.Context, tx SendingTx, correction string, seriesID int64, x search.Extra, c search.Cell) error {
	if correction != "" {
		if _, err := tx.Exec(ctx, search.DeleteHiddenExtraSQL, correction, seriesID, x.No); err != nil {
			return err
		}
	} else if _, err := tx.Exec(ctx, search.DeleteExtraSQL, seriesID, x.No); err != nil {
		return err
	}
	for _, v := range search.ExtraValues(x, c) {
		var err error
		if correction != "" {
			_, err = tx.Exec(ctx, search.InsertHiddenExtraSQL, append([]any{correction, seriesID}, v.Args()...)...)
		} else {
			_, err = tx.Exec(ctx, search.InsertExtraSQL, append([]any{seriesID}, v.Args()...)...)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// readExtraCells returns the values of each extra attribute the archive
// writes that the series with the id holds, by keyword, an empty cell for
// one it holds none of (search.Row.Extra): what ReadSearch gives with the
// row, so a row kept and given back later restores them.
func readExtraCells(ctx context.Context, tx SendingTx, seriesID int64) (map[string]search.Cell, error) {
	extras, err := writtenExtras(ctx, tx)
	if err != nil || len(extras) == 0 {
		return nil, err
	}
	byNo := map[int]string{}
	out := make(map[string]search.Cell, len(extras))
	for _, x := range extras {
		byNo[x.No] = x.Keyword
		out[x.Keyword] = search.Cell{}
	}
	parts := map[int][]search.Part{}
	err = tx.Query(ctx, search.SelectExtraSQL, []any{seriesID}, func(r Row) error {
		var no int
		var p search.Part
		var v sql.NullString
		if err := r.Scan(&no, &p.Place, &p.Group, &v); err != nil {
			return err
		}
		if v.Valid {
			p.Text = v.String
			parts[no] = append(parts[no], p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for no, ps := range parts {
		if kw, ok := byNo[no]; ok {
			out[kw] = search.Cell{Texts: search.Assemble(ps)}
		}
	}
	return out, nil
}

// SearchExtras implements tenant.SearchExtras.
func (k Sending) SearchExtras(ctx context.Context) ([]tenant.SearchExtra, error) {
	var out []tenant.SearchExtra
	err := k.Host.Read(ctx, "the extra search attributes cannot be read", func(tx SendingTx) error {
		var err error
		out, err = extrasIn(ctx, tx, "")
		return err
	})
	return out, err
}

// changeExtras begins a change of the extra attributes in the caller's
// transaction: the tenant's configuration locked, then the writers of the
// search rows held off (HoldSearchWrites), and the change refused while a
// rebuild or a search backfill has not ended, or when a job of jobID exists.
// It returns the attributes, locked.
//
// The configuration lock comes first, as in every change that takes it
// ("Lock order", doc.go): a change of rules or a rebuild's activation holding
// it and then writing a search row would otherwise wait on this change's hold
// while this change waits on its lock. The audit entry and its Guard stay at
// the end, after the hold: the entry of a change of configuration writes its
// event under the event feed's lock, which an archive step takes after
// writing a search row, so taking it before the hold would close a cycle
// with every archive step in flight.
func (k Sending) changeExtras(ctx context.Context, tx SendingTx, jobID string) ([]tenant.SearchExtra, error) {
	if err := tx.LockConfig(ctx); err != nil {
		return nil, err
	}
	if k.D.HoldSearchWrites != "" {
		if _, err := tx.Exec(ctx, k.D.HoldSearchWrites); err != nil {
			return nil, err
		}
	}
	if err := k.checkNoRebuild(ctx, tx); err != nil {
		return nil, err
	}
	all, err := extrasIn(ctx, tx, k.D.Lock)
	if err != nil {
		return nil, err
	}
	busy, err := exists(ctx, tx, `SELECT 1 FROM jobs WHERE kind = 'search_backfill' AND `+k.D.NotEnded)
	if err != nil {
		return nil, err
	}
	if busy {
		return nil, tenant.Precondition("the tenant has a search backfill job not ended; one runs at a time, and an extra attribute is added or removed by one")
	}
	if taken, err := exists(ctx, tx, `SELECT 1 FROM jobs WHERE id = ?`, jobID); err != nil || taken {
		if err != nil {
			return nil, err
		}
		return nil, fault.New(fault.Conflict, "a job with this id exists")
	}
	return all, nil
}

// AddSearchExtra implements tenant.SearchExtras.
func (k Sending) AddSearchExtra(ctx context.Context, a tenant.SearchExtraAdd, audit master.AuditEntry, guard tenant.Guard) (tenant.SearchExtra, tenant.Job, error) {
	if err := a.Validate(); err != nil {
		return tenant.SearchExtra{}, tenant.Job{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.SearchExtra{}, tenant.Job{}, err
	}
	x, err := tenant.CheckSearchExtra(a.Attribute)
	if err != nil {
		return tenant.SearchExtra{}, tenant.Job{}, err
	}
	var out tenant.SearchExtra
	var job tenant.Job
	err = k.Host.Write(ctx, "the extra search attribute cannot be added", func(tx SendingTx) error {
		all, err := k.changeExtras(ctx, tx, a.JobID)
		if err != nil {
			return err
		}
		used := map[int]bool{}
		for _, e := range all {
			if e.Keyword != x.Keyword {
				used[e.No] = true
				continue
			}
			switch e.State {
			case search.ExtraRemoving:
				return tenant.Precondition(x.Keyword + " is being removed; add it again once its removal has ended")
			case search.ExtraBuilding:
				// Its job was stopped (no search backfill is running,
				// changeExtras says): a new one goes on filling it.
				seriesList, err := countBackfillSeries(ctx, tx)
				if err != nil {
					return err
				}
				out = e
				if job, err = k.insertBackfillJob(ctx, tx, a.JobID, a.KeyID, a.Now, seriesList, x.Keyword); err != nil {
					return err
				}
				return tx.Audited(ctx, audit, guard)
			}
			return fault.New(fault.Conflict, x.Keyword+" is an extra search attribute of the tenant already")
		}
		if len(all) >= search.MaxExtras {
			return tenant.SearchExtraBoundError()
		}
		x.No = 1
		for used[x.No] {
			x.No++
		}
		// No row should hold a number that is free; one left by a removal
		// that raced an undo would be read as the new attribute's.
		if _, err := tx.Exec(ctx, `DELETE FROM `+search.ExtraTable+` WHERE `+search.ExtraPick+` = ?`, x.No); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM `+search.HiddenPrefix+search.ExtraTable+` WHERE `+search.ExtraPick+` = ?`, x.No); err != nil {
			return err
		}
		seriesList, err := countBackfillSeries(ctx, tx)
		if err != nil {
			return err
		}
		x.State = search.ExtraReady
		if seriesList > 0 {
			x.State = search.ExtraBuilding
		}
		if _, err := tx.Exec(ctx, `INSERT INTO `+search.ExtraDefinitions+` (`+extraColumns+`) VALUES (?, ?, ?, ?, ?, ?)`,
			x.No, x.Keyword, x.Kind, x.State, k.D.Time(a.Now), a.KeyID); err != nil {
			return err
		}
		out = tenant.SearchExtra{Extra: x, Added: a.Now.Truncate(time.Microsecond).UTC(), AddedBy: a.KeyID}
		if x.State == search.ExtraBuilding {
			if job, err = k.insertBackfillJob(ctx, tx, a.JobID, a.KeyID, a.Now, seriesList, x.Keyword); err != nil {
				return err
			}
		}
		if job.ID == "" && a.JobDetail != "" {
			audit.Details = maps.Clone(audit.Details) // cloned: a retry of this function shares the caller's map
			delete(audit.Details, a.JobDetail)
		}
		return tx.Audited(ctx, audit, guard)
	})
	if err != nil {
		return tenant.SearchExtra{}, tenant.Job{}, err
	}
	return out, job, nil
}

// RemoveSearchExtra implements tenant.SearchExtras.
func (k Sending) RemoveSearchExtra(ctx context.Context, r tenant.SearchExtraRemove, audit master.AuditEntry, guard tenant.Guard) (tenant.Job, error) {
	if err := r.Validate(); err != nil {
		return tenant.Job{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Job{}, err
	}
	f, err := query.ParseField(r.Attribute)
	if err != nil {
		return tenant.Job{}, fault.Wrap(fault.Invalid, err, "the attribute is not a keyword or a tag: "+err.Error())
	}
	keyword := query.FieldString(f)
	var job tenant.Job
	err = k.Host.Write(ctx, "the extra search attribute cannot be removed", func(tx SendingTx) error {
		all, err := k.changeExtras(ctx, tx, r.JobID)
		if err != nil {
			return err
		}
		var x *tenant.SearchExtra
		for i := range all {
			if all[i].Keyword == keyword {
				x = &all[i]
			}
		}
		if x == nil {
			return notFound(keyword + " is not an extra search attribute of the tenant")
		}
		// One being removed already, whose job was stopped (no search
		// backfill is running, changeExtras says), is given a new job,
		// which goes on deleting its rows.
		if _, err := tx.Exec(ctx, `UPDATE `+search.ExtraDefinitions+` SET state = ? WHERE attr_no = ?`, search.ExtraRemoving, x.No); err != nil {
			return err
		}
		if job, err = k.insertBackfillJob(ctx, tx, r.JobID, r.KeyID, r.Now, 0, removeExtraPrefix+keyword); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, guard)
	})
	return job, err
}

// RemoveSearchExtraRows implements tenant.SearchExtras.
func (k Sending) RemoveSearchExtraRows(ctx context.Context, id string, now time.Time) (tenant.Job, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return tenant.Job{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Job{}, err
	}
	var out tenant.Job
	err := k.Host.Write(ctx, "the extra search attribute's rows cannot be removed", func(tx SendingTx) error {
		bj, err := k.backfillIn(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		out = bj.Job
		if bj.Job.State.Ended() {
			return nil
		}
		if bj.Removes.No == 0 {
			return tenant.Precondition("the search backfill job removes no extra attribute")
		}
		no := bj.Removes.No
		page := strconv.Itoa(tenant.MaxSearchExtraRemovePage)
		var removed int64
		for _, table := range []string{search.ExtraTable, search.HiddenPrefix + search.ExtraTable} {
			// #nosec G202 -- the table names are the package's constants; the bound a constant.
			n, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE `+search.ExtraPick+` = ? AND series_id IN (SELECT series_id FROM `+table+
				` WHERE `+search.ExtraPick+` = ? LIMIT `+page+`)`, no, no)
			if err != nil {
				return err
			}
			removed += n
			if n > 0 {
				break
			}
		}
		c := bj.Job.Counts
		if _, err := tx.Exec(ctx, `UPDATE jobs SET sent = ?, instances = ? WHERE id = ?`, c.InstancesSent+removed, max(c.Instances, c.InstancesSent+removed), id); err != nil {
			return err
		}
		events, err := k.batchProgressed(ctx, tx, bj.Job, now)
		if err != nil {
			return err
		}
		if removed == 0 {
			// Nothing of the attribute is left: its number is free.
			if _, err := tx.Exec(ctx, `DELETE FROM `+search.ExtraDefinitions+` WHERE attr_no = ? AND state = ?`, no, search.ExtraRemoving); err != nil {
				return err
			}
			after, err := jobInTx(ctx, tx, id, "")
			if err != nil {
				return err
			}
			ended, more, err := k.endJob(ctx, tx, after.job, tenant.JobDone, "", now)
			if err != nil {
				return err
			}
			out = ended
			return tx.WriteEvents(ctx, append(events, more...)...)
		}
		after, err := jobInTx(ctx, tx, id, "")
		if err != nil {
			return err
		}
		out = after.job
		return tx.WriteEvents(ctx, events...)
	})
	return out, err
}

// countBackfillSeries counts the series a search backfill reads: those held
// and those a delete hid and has not purged.
func countBackfillSeries(ctx context.Context, tx SendingTx) (int64, error) {
	var held, hidden int64
	if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM series`, nil, &held); err != nil {
		return 0, err
	}
	if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM hidden_series`, nil, &hidden); err != nil {
		return 0, err
	}
	return held + hidden, nil
}

// fillExtras writes the rows of the extra attributes a search backfill
// fills for one series of a page, from the row read of its metadata: its
// held rows, or those of the hidden series a delete hid. Only those
// attributes' rows change; the series' own row is left as it is.
func fillExtras(ctx context.Context, tx SendingTx, extras []search.Extra, r tenant.SearchBackfillRow) error {
	cells := r.Row.Extra
	if r.Row.Header != nil {
		cells = search.ExtractExtras(r.Row.Header, extras)
	}
	for _, x := range extras {
		if err := putExtra(ctx, tx, r.Correction, r.ID, x, cells[x.Keyword]); err != nil {
			return err
		}
	}
	return nil
}

// backfillExtras gives a search backfill job's part the extra attributes it
// covers, from its fields: those it fills (being filled still) and the one
// it removes (after removeExtraPrefix).
func backfillExtras(ctx context.Context, tx SendingTx, bj *tenant.SearchBackfillJob) error {
	if len(bj.Fields) == 0 {
		return nil
	}
	all, err := extrasIn(ctx, tx, "")
	if err != nil {
		return err
	}
	for _, f := range bj.Fields {
		kw, removes := strings.CutPrefix(f, removeExtraPrefix)
		for _, x := range all {
			switch {
			case x.Keyword != kw:
			case removes && x.State == search.ExtraRemoving:
				bj.Removes = x.Extra
			case !removes && x.State == search.ExtraBuilding:
				bj.Extras = append(bj.Extras, x.Extra)
			}
		}
	}
	return nil
}

// searchRegistry returns the registry a search of the tenant compiles with:
// the built-in fields and each extra attribute a search may name
// (search.RegistryWith), and the keywords of those still being filled, which
// a search naming them is refused for. An attribute being removed is in
// neither: a search naming it is refused as naming no field.
func (r SearchReader[T]) searchRegistry(ctx context.Context) (*query.Registry, map[string]bool, error) {
	all, err := rows(ctx, r.Run, "the extra search attributes cannot be read", CatalogRead{SQL: `SELECT ` + extraColumns + ` FROM ` +
		search.ExtraDefinitions + ` ORDER BY attr_no`}, func(row Row, x *tenant.SearchExtra) error {
		var err error
		*x, err = scanExtra(row)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	extras := make([]search.Extra, 0, len(all))
	for _, x := range all {
		extras = append(extras, x.Extra)
	}
	// An attribute a later release made built in is left out, so the
	// tenant's searches keep compiling; its keyword names the built-in field.
	extras, dropped := search.UsableExtras(extras)
	for _, x := range dropped {
		warnDroppedExtra(x)
	}
	building := map[string]bool{}
	for _, x := range extras {
		if x.State == search.ExtraBuilding {
			building[x.Keyword] = true
		}
	}
	reg, err := search.RegistryWith(extras)
	if err != nil {
		return nil, nil, fault.Wrap(fault.Internal, err, "the extra search attributes do not make a registry")
	}
	return reg, building, nil
}

// droppedExtrasWarned holds the keywords of the extra attributes left out
// of a registry (search.UsableExtras) that have been logged, so each is
// logged once in a process rather than once a search.
var droppedExtrasWarned sync.Map

// warnDroppedExtra logs, once for each keyword, an extra attribute left out
// of the tenant's registry: its rows stay until it is removed, which frees
// its number.
func warnDroppedExtra(x search.Extra) {
	if _, seen := droppedExtrasWarned.LoadOrStore(x.Keyword, true); seen {
		return
	}
	slog.Warn("an extra search attribute breaks the rules of one now (built in by this release, or changed in the data dictionary) "+
		"and is left out of searches; remove it to free its number and its rows",
		"attribute", x.Keyword, "number", x.No)
}
