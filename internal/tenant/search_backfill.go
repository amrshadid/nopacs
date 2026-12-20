// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
)

// JobSearchBackfill is the kind of a search backfill job: the series archived
// before a search attribute was added are given its column, read from each
// series' metadata file, and the attribute is then ready to search
// (SearchBackfills).
const JobSearchBackfill JobKind = "search_backfill"

// SearchBackfills is what the tenant's database keeps of search backfills.
// An attribute added to the search tables after series were archived starts
// in state building, which every search naming it refuses, since it would
// answer from the series archived since. The job reads each series' metadata
// file (outside the database, in the runner), and ApplySearchBackfill writes
// the rows read and the place reached in one transaction, so a restart goes
// on after the last page written and no series is written twice from a stale
// read: a row is written only where its source is the file the metadata
// holds first or a lower one (search.LowestOrSame), as an archive step
// writes it. The job's end sets every attribute the job covers to ready.
//
// The instance rows (search.InstanceRows) are filled the same way when they
// are building: a job covers them beside the attributes, reads every line
// of each series' metadata, and writes the row of each instance, held or
// hidden, that has none (SearchBackfillRow.Instances); its end makes them
// ready.
type SearchBackfills interface {
	// QueueSearchBackfill makes a search backfill job of q.ID (kind
	// JobSearchBackfill) covering every attribute in state building, in one
	// transaction with its audit entry and event, and answers it. The
	// attribute q names must be one of them: an attribute already ready is a
	// precondition failure (nothing to fill), one the search tables do not
	// hold is Invalid. It is refused while another search backfill has not
	// ended (one at a time) and while a rebuild runs.
	QueueSearchBackfill(ctx context.Context, q SearchBackfillQueue, audit master.AuditEntry, guard Guard) (Job, error)
	// SearchBackfillJob answers the search backfill job of that id: the job,
	// the attributes it covers and the last series it wrote; NotFound for none.
	SearchBackfillJob(ctx context.Context, id string) (SearchBackfillJob, error)
	// SearchBackfillSeries returns at most limit (1 to MaxSearchBackfillPage)
	// series with an id after the one given, in order of id: those the
	// catalog holds and those a delete hid and has not purged (their ids are
	// never a held series', which are not reused).
	SearchBackfillSeries(ctx context.Context, after int64, limit int) ([]SearchBackfillSeries, error)
	// ApplySearchBackfill writes the rows of a page of series and moves the
	// job's place past it, in one transaction, counting each series filled or
	// skipped; a job queued becomes running, with its event. The page must
	// begin where the job stands (A.After is the job's place), or it is
	// refused as a precondition failure and nothing is written, so a second
	// runner or a restart never writes a page twice. A series whose manifest is
	// no longer the one its row was read under (a file was added, removed or
	// edited meanwhile), or whose lowest held instance is no longer the one
	// listed (it was deleted, or shown again, meanwhile), refuses the whole
	// page with ErrSearchBackfillStale, writing nothing: the runner reads the
	// page again. A job ended refuses it.
	ApplySearchBackfill(ctx context.Context, a SearchBackfillApply) (SearchBackfillJob, error)
	// EndSearchBackfill ends the job once no series lies past its place: every
	// attribute it covers becomes ready, the search tables are analyzed, and
	// the job ends done, or partial when any series was skipped; one ended
	// already is answered as it is.
	EndSearchBackfill(ctx context.Context, id string, now time.Time) (Job, error)
	// StopSearchBackfill ends the job failed with reason (1 to
	// MaxFailureLength bytes); its attributes stay building. One ended
	// already is answered as it is.
	StopSearchBackfill(ctx context.Context, id, reason string, now time.Time) (Job, error)
}

// ErrSearchBackfillStale is in the chain of a page of a search backfill
// refused because a series of it changed after its metadata was read: what
// was read may no longer be what the series holds, and a row written from it
// would undo the change a correction or an archive step wrote.
var ErrSearchBackfillStale = errors.New("a series changed after its metadata was read")

// SearchBackfillStaleError returns the precondition failure of a page whose
// series with the id changed after it was read.
func SearchBackfillStaleError(seriesID int64) error {
	return fault.Wrap(fault.Precondition, ErrSearchBackfillStale, "series "+strconv.FormatInt(seriesID, 10)+" changed after its metadata was read; the page is read again")
}

// MaxSearchBackfillPage is the most series one SearchBackfillSeries call
// answers and one ApplySearchBackfill call writes.
const MaxSearchBackfillPage = 500

// MaxSearchBackfillInstances is the most instance rows one page of a search
// backfill carries (SearchBackfillRow.Instances) or writes (the series'
// SearchBackfillSeries.Instances, which a skipped series writes too) when
// it holds more than one series: a runner ends a page at the series that
// reaches it, so a page is a bounded write and a bounded read held in
// memory. A page of one series
// carries every instance of it, since its rows are written in the
// transaction that checks its manifest.
const MaxSearchBackfillInstances = 20000

// SearchBackfillQueue is a search backfill job to make.
type SearchBackfillQueue struct {
	// ID is the job's id, given by the caller.
	ID string
	// Field is the attribute (its keyword) the caller asked to fill, or
	// search.InstanceRows for the instance rows.
	Field string
	// KeyID is the key that asked, empty for the local operator.
	KeyID string
	// Now is when.
	Now time.Time
}

// Validate returns an Invalid error unless q is well formed.
func (q SearchBackfillQueue) Validate() error {
	if err := master.ValidateID("job id", q.ID); err != nil {
		return err
	}
	if !search.Known(q.Field) && q.Field != search.InstanceRows {
		return fault.New(fault.Invalid, "the search tables hold no attribute named "+strconv.Quote(q.Field))
	}
	if q.KeyID != "" {
		if err := master.ValidateID("key id", q.KeyID); err != nil {
			return err
		}
	}
	return master.ValidateTime("time", q.Now)
}

// SearchBackfillJob is a search backfill job's own part.
type SearchBackfillJob struct {
	// Job is the job.
	Job Job
	// Fields are the attributes the job covers, by keyword, in order.
	Fields []string
	// After is the id of the last series the job wrote: the next page begins
	// after it. Zero before the first.
	After int64
	// Skipped counts the series whose metadata could not be read, which keep
	// no value for the attributes.
	Skipped int64
	// Extras are the tenant's extra attributes the job fills (SearchExtras),
	// those of its fields still being filled: a page writes only their rows,
	// read from each row's header or its Extra (search.Row), and leaves the
	// series' own row as it is.
	Extras []search.Extra
	// Removes is the extra attribute the job removes, its number zero for a
	// job that removes none: the job reads no metadata, and its pages delete
	// the attribute's rows (SearchExtras.RemoveSearchExtraRows).
	Removes search.Extra
}

// FillsInstances reports whether the job covers the instance rows
// (search.InstanceRows): a runner then reads every line of each series'
// metadata, and gives each page the instance rows it read.
func (j SearchBackfillJob) FillsInstances() bool {
	return slices.Contains(j.Fields, search.InstanceRows)
}

// SearchBackfillSeries is a series the job reads.
type SearchBackfillSeries struct {
	// ID is the series' id in the catalog.
	ID int64
	// Path is its labels; Storage the storage its files are on.
	Path    label.Path
	Storage string
	// Correction, when not empty, names the delete that hid the series: the
	// series is one a delete hid and has not purged, whose row is in the hidden
	// tables, and which an undo brings back. Empty for a series held now.
	Correction string
	// Manifest is the SHA-256 of its manifest when it was listed, zero when
	// the catalog holds none: it changes with every file the series gains,
	// loses or has edited, so a row read from the metadata then and written
	// after the manifest changed is a stale one (ApplySearchBackfill).
	Manifest SHA256
	// Instances is how many instances the catalog counts in the series when
	// it was listed: the rows a job that fills the instance rows writes for
	// it, whether or not its metadata can be read.
	Instances int64
	// Lowest is the lowest SOP Instance UID the series held when it was
	// listed (for a hidden series, of the instances its delete hid with
	// it): the file its values are read from. Its metadata can name a lower
	// one, which a delete hid and has not purged. Empty when it holds none.
	Lowest string
}

// SearchBackfillRow is the row read for one series of a page, or the reason it
// could not be read.
type SearchBackfillRow struct {
	// ID is the series' id; Manifest the series' manifest SHA-256 as it was
	// listed (SearchBackfillSeries.Manifest), which the metadata was read under.
	ID         int64
	Correction string
	Manifest   SHA256
	// Lowest is the series' lowest instance as it was listed
	// (SearchBackfillSeries.Lowest), which the row was read from; empty to
	// leave it unchecked.
	Lowest string
	// Row is the row read from the series' metadata file. Ignored when
	// Skipped. For a job that fills extra attributes (SearchBackfillJob.Extras)
	// only their values are written, from its header or its Extra.
	Row search.Row
	// Skipped says the series' metadata could not be read (it is missing or
	// not in its form): the series keeps what its row holds and counts as
	// skipped.
	Skipped bool
	// Instances are the instance rows read from every line of the series'
	// metadata, in the order of the lines, for a job that fills the instance
	// rows (SearchBackfillJob.FillsInstances); none otherwise. Each instance
	// the catalog holds in the series, or a delete hid in it, that has no
	// row is given the row of its line, the catalog's columns only when no
	// line names it; a row already there, which the archive step or a
	// correction wrote from the same line, is kept.
	Instances []SearchBackfillInstance
}

// SearchBackfillInstance is one instance's row read by a search backfill.
type SearchBackfillInstance struct {
	// UID is its SOP Instance UID, as its line names it.
	UID string
	// Key is its whole key on the storage, as its line names it: an
	// instance a delete hid takes the line's row only when its own key is
	// this one, so a UID archived again after the delete does not lend its
	// values to the file the delete hid.
	Key string
	// Row is what its line's data set gives (search.ExtractInstanceJSON).
	Row search.InstanceRow
}

// SearchBackfillApply is one page of a backfill to write.
type SearchBackfillApply struct {
	// JobID is the job.
	JobID string
	// After is the place the page begins at: the job's After.
	After int64
	// Rows are the series of the page in order of id, each past After, the
	// last being the place the job reaches.
	Rows []SearchBackfillRow
	// Now is when.
	Now time.Time
}

// Validate returns an Invalid error unless a can be written.
func (a SearchBackfillApply) Validate() error {
	if err := master.ValidateID("job id", a.JobID); err != nil {
		return err
	}
	if len(a.Rows) == 0 || len(a.Rows) > MaxSearchBackfillPage {
		return invalid("a page of a search backfill holds 1 to " + strconv.Itoa(MaxSearchBackfillPage) + " series")
	}
	last := a.After
	instances := 0
	for _, r := range a.Rows {
		if r.ID <= last {
			return invalid("the series of a page of a search backfill are in order of id, past its start")
		}
		last = r.ID
		instances += len(r.Instances)
		for _, in := range r.Instances {
			if !uid.Valid(in.UID) {
				return invalid("an instance of a page of a search backfill is named by no SOP Instance UID")
			}
		}
	}
	if len(a.Rows) > 1 && instances > MaxSearchBackfillInstances {
		return invalid("a page of a search backfill of several series carries at most " + strconv.Itoa(MaxSearchBackfillInstances) + " instances")
	}
	return master.ValidateTime("time", a.Now)
}

// Reached returns the id of the last series of the page: where the job stands
// once it is written.
func (a SearchBackfillApply) Reached() int64 { return a.Rows[len(a.Rows)-1].ID }
