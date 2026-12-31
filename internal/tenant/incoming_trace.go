// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
)

// MaxIncomingTraces is the most paths one IncomingTraces asks about.
const MaxIncomingTraces = 1000

// ReleaseOverwrite is the mode a record keeps whose file a correction put in
// place of an archived instance (a replace). No release names it: the
// record is decided by the correction's publish.
const ReleaseOverwrite ReleaseMode = "overwrite"

// IncomingTrace is one thing the tenant's database still says of a place in
// the incoming area: a quarantine record decided, a received file of a
// failed reception, or a place a purging delete cleared. A place may have
// several, and one the database never heard of, or whose rows ended with
// their reception, has none.
type IncomingTrace struct {
	// Path is the place.
	Path string
	// Began is when the row that named the place was made: the record held,
	// or the file received. Zero for a place a purging delete cleared.
	Began time.Time
	// RecordID is the quarantine record's id and Decided its state,
	// released or rejected; both are empty when the trace is not a
	// record's. DecidedAt is when, and Mode its release's mode.
	// ReleasedFrom is the record whose release the file was held again
	// after, empty for none.
	RecordID     string
	Decided      QuarantineState
	DecidedAt    time.Time
	Mode         ReleaseMode
	ReleasedFrom string
	// Via is the receiver whose rules the released file runs by: the one
	// the release names, or the record's own.
	Via string
	// Released says the received file is one a release put back: its row was
	// written by the check after the release, or copied from such a row by a
	// retry. False for a file received as it came, and for a record.
	Released bool
	// Discarded says the failed reception that received the file was
	// discarded.
	Discarded bool
	// Joined is the reception the file went on to, and JoinedState its
	// state: the one the record's release joined, or the one that retried
	// the failed reception. Both are empty when there is none.
	Joined      string
	JoinedState reception.State
	// Dropped says a discard rule dropped the file and the drop is
	// recorded: only the removal of its bytes is left.
	Dropped bool
	// Withdrawn says a purging delete cleared the row that kept the place.
	Withdrawn bool
	// Order is where the row that named the place stands in the order the
	// database gave its writes, and DecidedOrder where the record's
	// decision stands: a wall clock set back or ahead between two writes
	// does not change it. Zero is unknown: a row written before the
	// database kept the order, and DecidedOrder of a record not decided.
	// A store need not order a received file no release put back, which no
	// judgment compares by when it was made.
	Order, DecidedOrder int64
}

// LetGo reports whether the trace shows that the bytes at its place were let
// go by a decision the database recorded, so that a copy still there is only
// a removal that did not happen: its record was rejected, or put in place of
// an archived instance; its reception was discarded; a purging delete
// cleared it; or the reception it went on to ended done or quarantined,
// having archived each of its files, found it held already, or held it under
// a record of its own. Anything else shows nothing of the kind. A record
// released into no reception is such a case (awaitsCheck). So is a
// reception that failed: its files are owed until it is retried or
// discarded.
//
// It speaks for its own decision only. A place outlives one decision: a
// file held again, or received again by a release, keeps its place, so
// whether the bytes there were let go is JudgeIncoming's to say, from every
// trace of the place.
func (t IncomingTrace) LetGo() bool {
	switch {
	case t.Withdrawn, t.Discarded, t.Dropped, t.Decided == QuarantineRejected:
		return true
	case t.Decided == QuarantineReleased && t.Mode == ReleaseOverwrite:
		return true
	}
	return t.JoinedState == reception.Done || t.JoinedState == reception.Quarantined
}

// awaitsCheck reports whether the trace is a record released into no
// reception: its file was to be checked again by the rules of Via, and the
// trace alone does not say that it was.
func (t IncomingTrace) awaitsCheck() bool {
	return t.Decided == QuarantineReleased && t.Mode != ReleaseOverwrite && t.Joined == ""
}

// follows reports whether t came of the release r: a record made by the
// check after it, or a record or received file made later than it. Later
// is by the database's order when both writes have one, since a wall clock
// set back or ahead between them dates one on the wrong side; by their
// times otherwise, for rows written before the order was kept. One made at
// the same instant does not count, so a doubt keeps the file. Nor does a
// received file no release put back, whatever its time: it is the file as it
// first came, and a clock set back between would date it after the release.
// Nor does the record released itself, which such a clock may have decided
// before it was made.
func (t IncomingTrace) follows(r IncomingTrace) bool {
	if t.RecordID == r.RecordID {
		return false
	}
	return t.ReleasedFrom == r.RecordID || ((t.RecordID != "" || t.Released) && later(t.Order, r.DecidedOrder, t.Began, r.DecidedAt))
}

// later reports whether the write of order a and time at came after the
// one of order b and time bt: by order when both are known, by time
// otherwise. Neither is later than itself. Across writes of both kinds it
// is not transitive: a decision made before the order was kept is compared
// by time, and a clock moved since may rank it against ordered writes
// otherwise than their order ranks them, as every comparison did before.
func later(a, b int64, at, bt time.Time) bool {
	if a != 0 && b != 0 {
		return a > b
	}
	return at.After(bt)
}

// IncomingVerdict is what the traces of one place say together.
type IncomingVerdict struct {
	// LetGo says the bytes there were let go by the last decision made of
	// them, so a copy still there is only a removal that did not happen.
	LetGo bool
	// Dropped says a discard rule dropped the file, which no other record
	// of the place follows: a file dropped is never recorded as received or
	// held.
	Dropped bool
	// Release is the record released into no reception whose file was still
	// to be checked, nil for none: the file there is owed its check, by the
	// rules of Release.Via.
	Release *IncomingTrace
}

// JudgeIncoming returns the verdict of each place traces names. The latest
// decision at a place rules. A release into no reception that nothing
// follows is the latest, whatever the place's other traces say: a reception
// that ended, or was discarded, before the release let go of nothing of it.
// No decision is final for a place: a record rejected, or put in place of
// an instance, and a place a delete cleared, may have a twin, since a
// retry's reception receives the same places as the one that failed, whose
// records stay. Without such a release, any trace that shows the bytes let
// go rules. A place missing from the answer has no trace.
func JudgeIncoming(traces []IncomingTrace) map[string]IncomingVerdict {
	places := map[string][]IncomingTrace{}
	for _, t := range traces {
		places[t.Path] = append(places[t.Path], t)
	}
	out := make(map[string]IncomingVerdict, len(places))
	for path, at := range places {
		var v IncomingVerdict
		for i, t := range at {
			v.LetGo, v.Dropped = v.LetGo || t.LetGo(), v.Dropped || t.Dropped
			if !t.awaitsCheck() || slices.ContainsFunc(at, func(o IncomingTrace) bool { return o.follows(t) }) {
				continue
			}
			if v.Release == nil || later(t.DecidedOrder, v.Release.DecidedOrder, t.DecidedAt, v.Release.DecidedAt) {
				v.Release = &at[i]
			}
		}
		v.LetGo = v.LetGo && v.Release == nil
		out[path] = v
	}
	return out
}

// ValidateIncomingTraces returns an Invalid error unless paths are within
// MaxIncomingTraces.
func ValidateIncomingTraces(paths []string) error {
	if len(paths) > MaxIncomingTraces {
		return invalid("at most " + strconv.Itoa(MaxIncomingTraces) + " places are looked up at once")
	}
	return nil
}
