// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"time"

	"github.com/amrshadid/nopacs/internal/auditseal"
	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/snapshot"
)

// auditRows hands the rows of a tenant's audit log and its checkpoints, as
// an import reads them from the export and before it drops their seqs and
// checkpoints, to the chain that recomputes the exporting installation's
// log (auditseal.SourceChain).
type auditRows struct {
	chain *auditseal.SourceChain
	// cols are the current table's columns by name, nil for a table that is
	// neither the log nor its checkpoints.
	cols  map[string]int
	table string
}

// begin takes the next table's columns.
func (a *auditRows) begin(t snapshot.Table) {
	a.table, a.cols = t.Name, nil
	if t.Name != "audit" && t.Name != "audit_checkpoints" {
		return
	}
	a.cols = make(map[string]int, len(t.Columns))
	for i, c := range t.Columns {
		a.cols[c.Name] = i
	}
}

// row takes one row of the current table.
func (a *auditRows) row(values []any) error {
	if a.cols == nil {
		return nil
	}
	if a.table == "audit" {
		seq, err := a.int("seq", values, true)
		if err != nil {
			return err
		}
		e, err := a.entry(values)
		if err != nil {
			return err
		}
		return a.chain.Entry(seq, e)
	}
	cp, err := a.checkpoint(values)
	if err != nil {
		return err
	}
	a.chain.Checkpoint(cp)
	return nil
}

// badRow is the refusal of an audit row that is not of its columns' kinds.
func badRow(table string) error {
	return fault.New(fault.Invalid, "backup: a row of "+table+" in the export is not of its columns' kinds")
}

// int returns the integer column name of values; 0 for NULL when nullable.
func (a *auditRows) int(name string, values []any, nullable bool) (int64, error) {
	i, ok := a.cols[name]
	if !ok {
		return 0, badRow(a.table)
	}
	switch x := values[i].(type) {
	case int64:
		return x, nil
	case nil:
		if nullable {
			return 0, nil
		}
	}
	return 0, badRow(a.table)
}

// text returns the text column name of values.
func (a *auditRows) text(name string, values []any) (string, error) {
	i, ok := a.cols[name]
	if !ok {
		return "", badRow(a.table)
	}
	switch x := values[i].(type) {
	case string:
		return x, nil
	case []byte:
		return string(x), nil
	}
	return "", badRow(a.table)
}

// bytes returns the bytes column name of values.
func (a *auditRows) bytes(name string, values []any) ([]byte, error) {
	i, ok := a.cols[name]
	if !ok {
		return nil, badRow(a.table)
	}
	if b, ok := values[i].([]byte); ok {
		return b, nil
	}
	return nil, badRow(a.table)
}

// time returns the time column name of values, kept as microseconds or as
// a time.
func (a *auditRows) time(name string, values []any) (time.Time, error) {
	i, ok := a.cols[name]
	if !ok {
		return time.Time{}, badRow(a.table)
	}
	switch x := values[i].(type) {
	case int64:
		return time.UnixMicro(x).UTC(), nil
	case time.Time:
		return x.UTC(), nil
	}
	return time.Time{}, badRow(a.table)
}

// entry returns the audit row in values as the store reads it back.
func (a *auditRows) entry(values []any) (master.AuditEntry, error) {
	var e master.AuditEntry
	var err error
	texts := []struct {
		name string
		dst  *string
	}{{"id", &e.ID}, {"key_id", &e.KeyID}, {"local_user", &e.LocalUser}, {"remote_addr", &e.RemoteAddress}, {"method", &e.Method},
		{"tenant_name", &e.TenantName}, {"object", &e.Object}, {"reason", &e.Reason}, {"request_id", &e.RequestID}}
	for _, t := range texts {
		if *t.dst, err = a.text(t.name, values); err != nil {
			return e, err
		}
	}
	outcome, err := a.text("outcome", values)
	if err != nil {
		return e, err
	}
	e.Outcome = master.Outcome(outcome)
	if e.Time, err = a.time("at", values); err != nil {
		return e, err
	}
	details, err := a.text("details", values)
	if err != nil {
		return e, err
	}
	if e.Details, err = sqlkit.DecodeDetails(details); err != nil {
		return e, fault.Wrap(fault.Invalid, err, "backup: an audit entry's details in the export cannot be read")
	}
	return e, nil
}

// checkpoint returns the checkpoint row in values.
func (a *auditRows) checkpoint(values []any) (master.AuditCheckpoint, error) {
	var c master.AuditCheckpoint
	var err error
	if c.To, err = a.int("to_seq", values, false); err != nil {
		return c, err
	}
	if c.From, err = a.int("from_seq", values, false); err != nil {
		return c, err
	}
	if c.Installation, err = a.text("installation", values); err != nil {
		return c, err
	}
	if c.Log, err = a.text("log", values); err != nil {
		return c, err
	}
	digests := []struct {
		name string
		dst  *master.AuditDigest
	}{{"head", &c.Head}, {"previous", &c.Previous}, {"digest", &c.Digest}}
	for _, d := range digests {
		b, err := a.bytes(d.name, values)
		if err != nil || len(b) != master.AuditDigestSize {
			return c, badRow(a.table)
		}
		*d.dst = master.AuditDigest(b)
	}
	if c.Time, err = a.time("at", values); err != nil {
		return c, err
	}
	kv, err := a.int("key_version", values, false)
	if err != nil || kv < 1 || kv > 1<<31-1 {
		return c, badRow(a.table)
	}
	c.KeyVersion = uint32(kv)
	if c.Signature, err = a.bytes("signature", values); err != nil {
		return c, err
	}
	i, ok := a.cols["pruned"]
	if !ok {
		return c, badRow(a.table)
	}
	switch x := values[i].(type) {
	case int64:
		c.Pruned = x != 0
	case bool:
		c.Pruned = x
	default:
		return c, badRow(a.table)
	}
	return c, nil
}
