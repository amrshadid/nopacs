// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// errInserted stops a create that found nothing in its way.
var errInserted = errors.New("the record was stored")

// racingTx is a transaction whose statements each read the database as of
// their own moment, as Postgres's read committed does: another transaction's
// commit lands before the read numbered cut. held says, for a statement and
// its arguments, whether it finds a row before that commit and after it.
type racingTx struct {
	SendingTx
	cut, reads int
	held       func(query string, args []any) (before, after bool)
}

// LockOwner locks nothing: a commit does not take the lock.
func (*racingTx) LockOwner(context.Context, string, string) error { return nil }

// Exec stops at the first write.
func (*racingTx) Exec(context.Context, string, ...any) (int64, error) { return 0, errInserted }

// Query finds nothing.
func (t *racingTx) Query(context.Context, string, []any, func(Row) error) error {
	t.reads++
	return nil
}

// QueryRow answers as held says; a text column of a row found is "HELD".
func (t *racingTx) QueryRow(_ context.Context, query string, args []any, dest ...any) (bool, error) {
	before, after := t.held(query, args)
	found := after
	if t.reads < t.cut {
		found = before
	}
	t.reads++
	if found {
		for _, d := range dest {
			if s, ok := d.(*string); ok {
				*s = "HELD"
			}
		}
	}
	return found, nil
}

// racingHost runs a change once in tx.
type racingHost struct {
	SendingHost
	tx *racingTx
}

// Write implements SendingHost.
func (h racingHost) Write(_ context.Context, _ string, fn func(SendingTx) error) error {
	return fn(h.tx)
}

// TestPreparedMeetsACommitBetweenReads guards the order a create reads in,
// where each statement sees the database as of its own moment: whichever two
// reads a commit lands between, what it moved from a waiting record or a
// reception not ended into the catalog is found in one of them, so the create
// is refused: the labels, the Study Instance UID, and the patient's label in
// another letter case.
func TestPreparedMeetsACommitBetweenReads(t *testing.T) {
	const uid, plain = "2.25.1", "2.25.2"
	has := func(args []any, want string) bool {
		for _, a := range args {
			if a == want {
				return true
			}
		}
		return false
	}
	key := strings.Repeat("a", 64)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	study := func(k Sending) error {
		_, err := k.CreatePreparedStudy(context.Background(), tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(),
			PatientLabel: "pat-01", Label: "stu-1", UID: tenant.NewPreparedUID(key, strings.Repeat("b", 64), uid, plain), Source: tenant.PreparedByAPI,
			Expires: now.Add(time.Hour), Now: now}, createAudit(), nil)
		return err
	}
	patient := func(k Sending) error {
		_, err := k.CreatePreparedPatient(context.Background(), tenant.NewPreparedPatient{ID: tenant.NewPatientID(), Label: "pat-01",
			Source: tenant.PreparedByAPI, Expires: now.Add(time.Hour), Now: now}, createAudit(), nil)
		return err
	}
	for _, c := range []struct {
		what   string
		create func(Sending) error
		held   func(q string, args []any) (before, after bool)
	}{
		{"files of another UID archived under the labels", study, func(q string, args []any) (bool, bool) {
			arriving := strings.Contains(q, "FROM receptions") && has(args, "stu-1")
			archived := strings.Contains(q, "FROM studies") && has(args, "stu-1")
			return arriving, archived
		}},
		{"files of the UID archived under other labels", study, func(q string, args []any) (bool, bool) {
			return strings.Contains(q, "FROM receptions") && has(args, uid), strings.Contains(q, "FROM studies") && has(args, uid)
		}},
		{"a waiting study of the labels filled", study, func(q string, args []any) (bool, bool) {
			return strings.Contains(q, "SELECT label FROM prepared_studies"), strings.Contains(q, "FROM studies") && has(args, "stu-1")
		}},
		{"a waiting study of the UID filled", study, func(q string, args []any) (bool, bool) {
			return strings.Contains(q, "FROM prepared_studies") && has(args, key), strings.Contains(q, "FROM studies") && has(args, uid)
		}},
		{"the waiting patient of another case filled, for a study", study, func(q string, _ []any) (bool, bool) {
			return strings.Contains(q, "SELECT label, id FROM prepared_patients"), strings.Contains(q, "SELECT label, ref FROM patients")
		}},
		{"the waiting patient filled, for a patient", patient, func(q string, _ []any) (bool, bool) {
			return strings.Contains(q, "SELECT label, id FROM prepared_patients"), strings.Contains(q, "SELECT label, ref FROM patients")
		}},
	} {
		run := func(cut int, held func(string, []any) (bool, bool)) (int, error) {
			tx := &racingTx{cut: cut, held: held}
			err := c.create(Sending{Host: racingHost{tx: tx}, D: SendingDialect{Time: func(t time.Time) any { return t }, Bool: func(b bool) any { return b }}})
			return tx.reads, err
		}
		reads, err := run(0, func(string, []any) (bool, bool) { return false, false })
		if !errors.Is(err, errInserted) || reads < 3 {
			t.Fatalf("%s: with nothing held %d reads answer %v; the check would prove nothing", c.what, reads, err)
		}
		for cut := range reads + 1 {
			if _, err := run(cut, c.held); fault.KindOf(err) != fault.Conflict && fault.KindOf(err) != fault.Precondition {
				t.Errorf("%s: with the commit before read %d of %d the create answers %v, want a refusal", c.what, cut, reads, err)
			}
		}
	}
}

// createAudit returns a valid audit entry of a create.
func createAudit() master.AuditEntry {
	return master.AuditEntry{ID: "a1", Time: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Method: "CreatePreparedStudy", Outcome: master.OutcomeDone}
}
