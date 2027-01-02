// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/search"
)

// ShownLine is what was read of an instance's line of its series' metadata
// before the undo of its delete shows it again (Corrections.UndoDelete).
type ShownLine struct {
	// Line is the line, as JSON, or nil when there is none to give.
	Line []byte
	// Unread says there is no line because it was not read: a storage did
	// not answer. The attributes the undo then leaves with no value are
	// owed (SearchOwing). A line missing because the file gives no header
	// is not unread: no later read answers otherwise.
	Unread bool
}

// The wait before the next read of values owed, after a read that failed: a
// minute after the first, twice as long after each, six hours at most. A
// storage that is down for a day is so asked a handful of times, and one
// that comes back is read within six hours.
const (
	searchOwedFirstWait = time.Minute
	searchOwedMaxWait   = 6 * time.Hour
)

// MaxSearchOwedPage is the most series one page of SearchOwedDue answers.
const MaxSearchOwedPage = 200

// SearchOwedWait returns how long a series whose values were asked for
// attempts times, each read failing, waits for the next read.
func SearchOwedWait(attempts int) time.Duration {
	wait := searchOwedFirstWait
	for i := 1; i < attempts && wait < searchOwedMaxWait; i++ {
		wait *= 2
	}
	return min(wait, searchOwedMaxWait)
}

// SearchOwing is what the tenant's database keeps of the series whose
// search row lost values because a storage did not answer when they were to
// be read (a delete of the instance the row was read from, an undo). The
// debt is written in the transaction that leaves the row without them, and
// dropped in the one that writes them, so a restart between loses neither;
// it goes with its series, comes back with it by an undo, and never stands
// for a file that answered and holds no header.
type SearchOwing interface {
	// SearchOwedDue returns the series whose next read is due at now, the
	// one due longest first, after the place of after (the zero value from
	// the start), at most limit.
	SearchOwedDue(ctx context.Context, after SearchOwed, now time.Time, limit int) ([]SearchOwed, error)
	// FillSearchOwed gives a series the values read for it and drops its
	// debt, in one transaction, and reports whether it did. It writes
	// nothing, and leaves the series due, when the instance read is not the
	// lowest the series holds any more, or the object or the manifest it was
	// read under is not the catalog's: the values are then not the series'.
	// A series that owes nothing any more is left as it is.
	FillSearchOwed(ctx context.Context, f SearchOwedFill) (bool, error)
	// PostponeSearchOwed counts a read that failed and puts the next off
	// (SearchOwedWait). It does nothing when the series owes nothing any
	// more or another read was counted since s was listed.
	PostponeSearchOwed(ctx context.Context, s SearchOwed, now time.Time) error
	// SeriesOwingSearch returns how many series the catalog shows owe values.
	SeriesOwingSearch(ctx context.Context) (int64, error)
}

// SearchOwed is a series whose search values are owed, as SearchOwedDue
// answers it, with the instance they are read from now.
type SearchOwed struct {
	// ID is the series' id in the catalog, Path its labels and Storage the
	// storage that holds it.
	ID      int64
	Path    label.Path
	Storage string
	// Manifest is the SHA-256 of the series' manifest.
	Manifest SHA256
	// Lowest is the lowest SOP Instance UID the series holds, the one its
	// values are read from, or "" when it holds none; Key is the key of its
	// object.
	Lowest, Key string
	// Since is when the values were lost, Attempts how many reads failed
	// since, and NextTry when this one was due.
	Since    time.Time
	Attempts int
	NextTry  time.Time
}

// SearchOwedFill is what was read for a series whose values are owed.
type SearchOwedFill struct {
	// Owed is the series as it was listed.
	Owed SearchOwed
	// Row is the search row read from the header of Owed.Lowest, its source.
	Row search.Row
	// NoHeader says the file answered and holds no header that can be read,
	// so no later read would: the row then names the file with no value, a
	// row already read from it keeps what it has, and the debt ends.
	NoHeader bool
}

// Validate checks the fill's shape.
func (f SearchOwedFill) Validate() error {
	if f.Owed.ID < 1 {
		return fault.New(fault.Invalid, "a fill of owed search values names its series")
	}
	// A series that holds no instance has nothing to read: its fill drops
	// the debt alone.
	if f.Owed.Lowest != "" && !f.NoHeader && f.Row.Source != f.Owed.Lowest {
		return fault.New(fault.Invalid, "the search row of a fill is read from the instance listed")
	}
	return nil
}
