// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"bytes"
	"context"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// The values sealed with the installation key (master.SealedStore) on a SQL
// database. A column a migration adds for such a value is added to the list
// of its database here: the drivers' tests fail for a column of bytes that
// is in neither list and not said to hold something else. A rotation of the
// key file takes its places from these lists, and a tenant's export and
// import from the tenant's.

// SealedColumn is a column that holds sealed values, NULL for none.
type SealedColumn struct {
	// Kind is the place's name.
	Kind master.SealedKind
	// Table and Column are where the value is.
	Table, Column string
	// Row are the columns that name the row: its primary key, or what names
	// one row with it.
	Row []string
	// Number is the one of Row that holds a whole number, "" for none; it is
	// read and compared as text, as the others are.
	Number string
}

// names returns the expressions, each text, of the columns that name the
// row.
func (c SealedColumn) names() []string {
	out := slices.Clone(c.Row)
	for i, name := range out {
		if name == c.Number {
			out[i] = "CAST(" + name + " AS TEXT)"
		}
	}
	return out
}

// MasterSealed are the sealed values' columns of the master database. The
// key check, a setting's text, is not among them: package server seals and
// checks it.
var MasterSealed = []SealedColumn{
	{Kind: master.SealedTenantAddress, Table: "tenants", Column: "address", Row: []string{"id"}},
	{Kind: master.SealedWebhookCredential, Table: "webhooks", Column: "credential", Row: []string{"name"}},
	{Kind: master.SealedWebhookSecret, Table: "webhook_secrets", Column: "sealed", Row: []string{"name", "version"}, Number: "version"},
	{Kind: master.SealedBackupSecret, Table: "backup_bucket", Column: "secret", Row: []string{"name"}},
}

// TenantSealed are the sealed values' columns of a tenant's database.
var TenantSealed = []SealedColumn{
	{Kind: master.SealedTenantSecret, Table: "tenant_secrets", Column: "sealed", Row: []string{"name"}},
	{Kind: master.SealedStorageSecret, Table: "storages", Column: "s3_secret", Row: []string{"name"}},
	{Kind: master.SealedSenderCredential, Table: "senders", Column: "credential", Row: []string{"name"}},
	{Kind: master.SealedWebhookCredential, Table: "webhooks", Column: "credential", Row: []string{"name"}},
	{Kind: master.SealedWebhookSecret, Table: "webhook_secrets", Column: "sealed", Row: []string{"name", "version"}, Number: "version"},
	{Kind: master.SealedNodeCredential, Table: "nodes", Column: "credential", Row: []string{"name"}},
	{Kind: master.SealedRetrieveSelection, Table: "retrieve_jobs", Column: "selection", Row: []string{"job_id"}},
	{Kind: master.SealedCommitmentRequest, Table: "commitments", Column: "request", Row: []string{"receiver", "id"}},
	{Kind: master.SealedWorklistStep, Table: "worklist_steps", Column: "sealed", Row: []string{"id"}},
}

// SealedPage is how many values a driver reads at once (Sealed.Page), so a
// database with many (a worklist's steps) is not held in memory whole.
const SealedPage = 200

// Sealed is master.SealedStore on a SQL database.
type Sealed struct {
	// Host runs the transactions.
	Host SendingHost
	// Columns are the database's: MasterSealed or TenantSealed.
	Columns []SealedColumn
	// Page is how many values are read at once, at least 1.
	Page int
}

// SealedValues implements master.SealedStore.
func (k Sealed) SealedValues(ctx context.Context, fn func(master.SealedValue) error) error {
	return k.Host.Read(ctx, "the sealed values cannot be read", func(tx SendingTx) error {
		for _, c := range k.Columns {
			if err := c.each(ctx, tx, k.Page, fn); err != nil {
				return err
			}
		}
		return nil
	})
}

// ResealValues implements master.SealedStore.
func (k Sealed) ResealValues(ctx context.Context, reseal func(master.SealedValue) ([]byte, error), audit master.AuditEntry) (int64, error) {
	if err := audit.WithResealed(1 << 62).Validate(); err != nil {
		return 0, err
	}
	var replaced int64
	err := k.Host.Write(ctx, "the sealed values cannot be sealed again", func(tx SendingTx) error {
		replaced = 0
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		for _, c := range k.Columns {
			if err := c.each(ctx, tx, k.Page, func(v master.SealedValue) error {
				again, err := reseal(v)
				if err != nil || again == nil {
					return err
				}
				replaced++
				return c.replace(ctx, tx, v, again)
			}); err != nil {
				return err
			}
		}
		if replaced == 0 {
			return nil
		}
		return tx.Audited(ctx, audit.WithResealed(replaced), nil)
	})
	if err != nil {
		return 0, err
	}
	return replaced, nil
}

// each calls fn with every value of the column, a page of limit at a time in the
// order of its rows' names; no statement is open while fn runs, so fn may
// write.
func (c SealedColumn) each(ctx context.Context, tx SendingTx, limit int, fn func(master.SealedValue) error) error {
	names := strings.Join(c.names(), ", ")
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(c.Row)), ", ")
	from := `SELECT ` + names + `, ` + c.Column + ` FROM ` + c.Table + ` WHERE ` + c.Column + ` IS NOT NULL`
	var after []any
	for {
		query, args := from, after
		if after != nil {
			query += ` AND (` + names + `) > (` + marks + `)`
		}
		query += ` ORDER BY ` + names + ` LIMIT ?`
		var page []master.SealedValue
		err := tx.Query(ctx, query, append(args[:len(args):len(args)], limit), func(r Row) error {
			v := master.SealedValue{Kind: c.Kind, Row: make([]string, len(c.Row))}
			dest := make([]any, 0, len(c.Row)+1)
			for i := range v.Row {
				dest = append(dest, &v.Row[i])
			}
			err := r.Scan(append(dest, &v.Sealed)...)
			page = append(page, v)
			return err
		})
		if err != nil {
			return err
		}
		for _, v := range page {
			if len(v.Sealed) == 0 {
				continue // No value, as NULL is.
			}
			if err := fn(v); err != nil {
				return err
			}
		}
		if len(page) < limit {
			return nil
		}
		after = after[:0]
		for _, s := range page[len(page)-1].Row {
			after = append(after, s)
		}
	}
}

// replace stores again in the place of v, when the row still holds v's
// bytes, and reads it back: a value that was lost or changed on its way is
// an error, which undoes the transaction, and the old one stays.
func (c SealedColumn) replace(ctx context.Context, tx SendingTx, v master.SealedValue, again []byte) error {
	where := make([]string, len(c.Row))
	row := make([]any, len(c.Row))
	for i, name := range c.names() {
		where[i], row[i] = name+` = ?`, v.Row[i]
	}
	cond := strings.Join(where, ` AND `)
	args := append(append([]any{again}, row...), v.Sealed)
	n, err := tx.Exec(ctx, `UPDATE `+c.Table+` SET `+c.Column+` = ? WHERE `+cond+` AND `+c.Column+` = ?`, args...)
	if err != nil {
		return err
	}
	var stored []byte
	found, err := tx.QueryRow(ctx, `SELECT `+c.Column+` FROM `+c.Table+` WHERE `+cond, row, &stored)
	if err != nil {
		return err
	}
	if n != 1 || !found || !bytes.Equal(stored, again) {
		return fault.New(fault.Internal, "a value of "+c.Table+" sealed again does not read back as it was written; nothing in this database was changed")
	}
	return nil
}
