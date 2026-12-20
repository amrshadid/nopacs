// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
)

// SearchExtras is what the tenant's database keeps of its extra search
// attributes (search.Extra): DICOM attributes outside the built-in list that
// an admin adds to what the tenant's searches can name, each held as rows of
// one table under its own number, so adding one changes no schema.
//
// An attribute added to a tenant that holds series starts building, with a
// search backfill job (JobSearchBackfill) that reads each series' metadata
// file and writes only that attribute's rows; a search naming it is refused
// until the job ends and makes it ready. The archive step writes its rows for
// every series whose row it writes from the moment the attribute is
// committed, so no series archived meanwhile is missed. Removing one makes it
// removing at once (no search names it, no archive writes it), and a job of
// the same kind deletes its rows in pages, then the attribute: its number is
// then free for the next one added.
type SearchExtras interface {
	// SearchExtras returns the tenant's extra attributes in order of number.
	SearchExtras(ctx context.Context) ([]SearchExtra, error)
	// AddSearchExtra adds the attribute a names (search.CheckExtra) under the
	// lowest number free, in one transaction with its audit entry and, when
	// the tenant holds series (held, or hidden by a delete not purged), the
	// search backfill job of a.JobID that fills it, with the job's event; it
	// answers the attribute and the job (zero when none was made, the
	// attribute then ready). An add of one still building, whose job was
	// stopped, makes a new job that goes on filling it. An attribute the
	// rules refuse is Invalid; one the search tables hold already, or added
	// already and ready, a Conflict (search.ErrExtraBuiltIn in the chain of
	// the first); one being removed, the MaxExtras+1-th, an add while a
	// search backfill has not ended, or while a rebuild runs, a
	// precondition failure; a job id taken a Conflict.
	AddSearchExtra(ctx context.Context, a SearchExtraAdd, audit master.AuditEntry, guard Guard) (SearchExtra, Job, error)
	// RemoveSearchExtra makes the attribute r names removing and makes the
	// job of r.JobID that deletes its rows, in one transaction with its audit
	// entry and the job's event, and answers the job. One being removed
	// already, whose job was stopped, is given a new job that goes on
	// deleting its rows. One not added is NotFound; a remove while a search
	// backfill has not ended, or while a rebuild runs, a precondition
	// failure; a job id taken a Conflict.
	RemoveSearchExtra(ctx context.Context, r SearchExtraRemove, audit master.AuditEntry, guard Guard) (Job, error)
	// RemoveSearchExtraRows deletes at most MaxSearchExtraRemovePage series'
	// rows of the attribute the removal job id deletes, held and hidden, and
	// counts them as the job's; once none is left it deletes the attribute,
	// whose number is then free, and ends the job done, with its event. It
	// answers the job; one ended already is answered as it is. A job that
	// removes no attribute is a precondition failure.
	RemoveSearchExtraRows(ctx context.Context, id string, now time.Time) (Job, error)
}

// MaxSearchExtraRemovePage is the most series whose rows of an attribute one
// RemoveSearchExtraRows deletes: one transaction of a few tens of thousands
// of rows at most, so no writer of the search tables waits long.
const MaxSearchExtraRemovePage = 10000

// SearchExtra is one extra attribute of the tenant.
type SearchExtra struct {
	search.Extra
	// Added is when it was added, and AddedBy the key that added it, empty
	// for the local operator.
	Added   time.Time
	AddedBy string
}

// SearchExtraAdd is an extra attribute to add.
type SearchExtraAdd struct {
	// JobID is the id of the search backfill job made when the tenant holds
	// series.
	JobID string
	// Attribute names the attribute: its keyword or its tag.
	Attribute string
	// KeyID is the key that asked, empty for the local operator.
	KeyID string
	// Now is when.
	Now time.Time
	// JobDetail, when set, is the key of the audit entry's details that
	// holds JobID. The entry is written in the transaction that decides
	// whether a job is made, so the store takes that key out of the entry
	// when it makes none: an entry never names a job that does not exist.
	JobDetail string
}

// Validate returns an Invalid error unless a is well formed. Whether the
// attribute may be added is the store's to say (search.CheckExtra), with the
// tenant's attributes.
func (a SearchExtraAdd) Validate() error {
	if err := master.ValidateID("job id", a.JobID); err != nil {
		return err
	}
	if a.Attribute == "" || len(a.Attribute) > 128 {
		return invalid("an extra attribute is named by a keyword or a tag of 1 to 128 bytes")
	}
	if a.KeyID != "" {
		if err := master.ValidateID("key id", a.KeyID); err != nil {
			return err
		}
	}
	return master.ValidateTime("time", a.Now)
}

// SearchExtraRemove is an extra attribute to remove.
type SearchExtraRemove struct {
	// JobID is the id of the job that deletes its rows.
	JobID string
	// Attribute names the attribute: its keyword or its tag.
	Attribute string
	// KeyID is the key that asked, empty for the local operator.
	KeyID string
	// Now is when.
	Now time.Time
}

// Validate returns an Invalid error unless r is well formed.
func (r SearchExtraRemove) Validate() error {
	return SearchExtraAdd{JobID: r.JobID, Attribute: r.Attribute, KeyID: r.KeyID, Now: r.Now}.Validate()
}

// CheckSearchExtra returns what search.CheckExtra makes of the attribute a
// names, its refusal as the fault the port answers: Invalid for a rule, a
// Conflict for an attribute built in.
func CheckSearchExtra(attribute string) (search.Extra, error) {
	x, err := search.CheckExtra(attribute)
	switch {
	case errors.Is(err, search.ErrExtraBuiltIn):
		return x, fault.Wrap(fault.Conflict, err, err.Error())
	case err != nil:
		return x, fault.Wrap(fault.Invalid, err, err.Error())
	}
	return x, nil
}

// SearchExtraBoundError returns the precondition failure of an add past the
// bound of a tenant's extra attributes.
func SearchExtraBoundError() error {
	return Precondition("the tenant holds " + strconv.Itoa(search.MaxExtras) + " extra search attributes, the most it may; remove one first")
}
