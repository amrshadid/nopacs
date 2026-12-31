// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// recordingTx is a transaction of an empty database that keeps the text of
// each statement it is asked for, a lock and an audit entry as one each.
type recordingTx struct {
	SendingTx
	statements []string
	// args are the parameters of its first statement that reads many rows.
	args []any
}

func (t *recordingTx) add(q string) { t.statements = append(t.statements, q) }

// LockOwner implements SendingTx.
func (t *recordingTx) LockOwner(context.Context, string, string) error {
	t.add("lock an owner")
	return nil
}

// Exec implements SendingTx.
func (t *recordingTx) Exec(_ context.Context, q string, _ ...any) (int64, error) {
	t.add(q)
	return 1, nil
}

// Query implements SendingTx.
func (t *recordingTx) Query(_ context.Context, q string, args []any, _ func(Row) error) error {
	t.add(q)
	if t.args == nil {
		t.args = args
	}
	return nil
}

// QueryRow implements SendingTx.
func (t *recordingTx) QueryRow(_ context.Context, q string, _ []any, _ ...any) (bool, error) {
	t.add(q)
	return false, nil
}

// Audited implements SendingTx.
func (t *recordingTx) Audited(context.Context, master.AuditEntry, tenant.Guard) error {
	t.add("write an audit entry")
	return nil
}

// TestRetrieveLabelsStatements guards two things of the labels a retrieve
// gives, taken in one transaction that others wait for. Before any row of a
// patient, every waiting study a label could change is locked, in the order of
// their ids: a commit locks its study and then the study's patient, so a
// transaction that took a patient and then another study could wait for that
// commit while the commit waits for it. And what one label costs is bounded:
// each statement is a round trip to a database server.
func TestRetrieveLabelsStatements(t *testing.T) {
	const labels, most = 100, 27
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	q := tenant.RetrieveQueue{Now: now}
	for i := range labels {
		key := fmt.Sprintf("%064x", i+1)
		q.Labels = append(q.Labels, tenant.RetrieveLabels{Audit: createAudit(), Study: tenant.NewPreparedStudy{ID: tenant.NewStudyID(),
			NewPatientID: tenant.NewPatientID(), PatientLabel: fmt.Sprintf("pat-%d", i), Label: "V1", UIDGiven: true, Source: tenant.PreparedByRetrieve,
			UID:     tenant.NewPreparedUID(key, strings.Replace(key, "0", "f", 1), fmt.Sprintf("2.25.%d", 2*i+1), fmt.Sprintf("2.25.%d", 2*i+2)),
			Expires: now.Add(time.Hour), Now: now}})
	}
	tx := &recordingTx{}
	k := Sending{D: SendingDialect{Time: func(t time.Time) any { return t }, Bool: func(b bool) any { return b }, Lock: " FOR NO KEY UPDATE"}}
	if _, err := k.giveRetrieveLabels(context.Background(), tx, q); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d labels take %d statements", labels, len(tx.statements))
	if n := len(tx.statements); n < labels || n > most*labels {
		t.Errorf("%d labels take %d statements, want at most %d for each", labels, n, most)
	}
	first := tx.statements[0]
	if !strings.Contains(first, "FROM prepared_studies") || !strings.HasSuffix(first, "ORDER BY id FOR NO KEY UPDATE") {
		t.Errorf("the first statement does not lock the waiting studies by id: %s", first)
	}
	if n := tenant.MaxRetrieveLabels; tx.args[1] != fmt.Sprintf("%064x", 2) || tx.args[n+2] != "pat-1" || tx.args[n+3] != "v1" || tx.args[n-1] != "" {
		t.Errorf("the studies locked are not those of the labels: %v", tx.args)
	}
}
