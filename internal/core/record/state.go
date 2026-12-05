// SPDX-License-Identifier: Apache-2.0

package record

// State is how far a correction got. It only moves forward: prepared to
// committed or abandoned, committed to purging or (a delete or an edit)
// undone, purging to purged.
type State string

// The states of a correction.
const (
	// StatePrepared is decided and recorded; nothing is hidden yet.
	StatePrepared State = "prepared"
	// StateCommitted is published: the catalog shows the new state.
	StateCommitted State = "committed"
	// StatePurging has begun removing what the correction replaced.
	StatePurging State = "purging"
	// StatePurged is finished; its record is kept for good.
	StatePurged State = "purged"
	// StateUndone is a delete or an edit taken back before its purge began.
	StateUndone State = "undone"
	// StateAbandoned is a prepared correction recovery rolled back.
	StateAbandoned State = "abandoned"
)

// Valid reports whether s is one of the six states.
func (s State) Valid() bool {
	switch s {
	case StatePrepared, StateCommitted, StatePurging, StatePurged, StateUndone, StateAbandoned:
		return true
	}
	return false
}

// Published reports whether the state is one in which the correction was
// published: committed, purging or purged.
func (s State) Published() bool {
	return s == StateCommitted || s == StatePurging || s == StatePurged
}

// CanFollow reports whether a correction of that kind may go from state s to
// next: the forward moves only, and undone only for a delete, an edit or a
// move, whose superseded revisions or old tree are kept until its purge.
func (s State) CanFollow(next State, kind Kind) bool {
	switch s {
	case StatePrepared:
		return next == StateCommitted || next == StateAbandoned
	case StateCommitted:
		return next == StatePurging || (next == StateUndone && (kind == KindDelete || kind == KindEdit || kind == KindMove))
	case StatePurging:
		return next == StatePurged
	}
	return false
}

// Rank returns how far along the state machine s lies: 0 for prepared, 1
// for committed and abandoned, 2 for purging and undone, 3 for purged; -1
// for a state that is not one of the six. A state is reached only from
// states of a lower rank.
func (s State) Rank() int {
	switch s {
	case StatePrepared:
		return 0
	case StateCommitted, StateAbandoned:
		return 1
	case StatePurging, StateUndone:
		return 2
	case StatePurged:
		return 3
	}
	return -1
}

// After reports whether s is reached from prev by one or more forward moves
// of a correction of that kind (CanFollow): a record on a storage whose
// state is After its database row's is ahead of the row, which a crash
// between writing the record and committing the row leaves, and the row is
// moved forward to it; one that is not After and not equal is behind, and
// is written again from the row.
func (s State) After(prev State, kind Kind) bool {
	if s.Rank() <= prev.Rank() || prev.Rank() < 0 {
		return false
	}
	for _, next := range []State{StateCommitted, StateAbandoned, StatePurging, StateUndone, StatePurged} {
		if prev.CanFollow(next, kind) && (next == s || s.After(next, kind)) {
			return true
		}
	}
	return false
}
