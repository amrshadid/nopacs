// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/fault"
)

// schemaObjects lists the relations (tables, views, sequences, foreign
// tables) and functions of the current schema, each as "<kind>:<name>"
// (a function by its quoted name and argument types, which DiscardTenant
// puts after the schema's name), leaving out what belongs to an extension
// or to another object (an identity sequence, which goes with its table):
// what DiscardTenant may drop and how. It reads pg_catalog, which lists
// every object whatever the login may read.
const schemaObjects = `
SELECT c.relkind::text || ':' || c.relname FROM pg_catalog.pg_class c
  JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = current_schema() AND c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
   AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d
                    WHERE d.classid = 'pg_catalog.pg_class'::regclass AND d.objid = c.oid AND d.deptype IN ('e', 'i', 'a'))
UNION ALL
SELECT 'fn:' || quote_ident(p.proname) || '(' || pg_catalog.pg_get_function_identity_arguments(p.oid) || ')' FROM pg_catalog.pg_proc p
  JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
 WHERE n.nspname = current_schema()
   AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d
                    WHERE d.classid = 'pg_catalog.pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')`

// TenantOccupied reports whether the schema address names (the first of its
// search_path) already holds a tenant's tables: the migration runner's table
// or the record of the tenant the schema was made for (tenant_identity).
// Removing a tenant leaves its tables where they are, so a tenant created
// later on the same address asks this first and is refused rather than
// given what the removed tenant left. A schema that does not exist holds
// nothing. It also returns the schema's name, for a refusal to name, and
// what the schema holds that is not a tenant's (schemaObjects), which
// DiscardTenant keeps. An address that cannot be used fails as OpenTenant
// does, the address not repeated.
func TenantOccupied(ctx context.Context, address string) (occupied bool, schema string, present []string, err error) {
	var b base
	if err := b.connect(ctx, address, "tenant database", "tenant", poolOptions{maxConns: 1}); err != nil {
		return false, "", nil, err
	}
	defer func() { _ = b.shutdown() }() // Only read; a failed close loses nothing.
	var n int
	var current *string
	err = b.pool.QueryRow(ctx, `SELECT current_schema(), (SELECT count(*) FROM pg_catalog.pg_tables
		WHERE schemaname = current_schema() AND tablename IN ('schema_migrations', 'tenant_identity'))`).Scan(&current, &n)
	if err != nil {
		return false, "", nil, b.fail(ctx, err, "the tenant database cannot be checked")
	}
	if current != nil {
		schema = *current
	}
	if n > 0 {
		return true, schema, nil, nil
	}
	present, err = listObjects(ctx, b.pool)
	if err != nil {
		return false, "", nil, b.fail(ctx, err, "the tenant database cannot be checked")
	}
	return false, schema, present, nil
}

// DiscardTenant drops, in one transaction, every relation and function of
// schema that is not in present (TenantOccupied's list, taken before the
// creation of the tenant tenantID began): what that creation made there,
// such as the migration runner's table, which would otherwise refuse every
// later creation on the address. What the schema held before, and what
// belongs to an extension, is kept.
//
// It drops nothing that another tenant made. Two creations can find one
// schema free at once (two installations on one database, or two names on
// one address); the one whose claim loses is refused by the schema's
// identity record and fails, and dropping everything not in its list would
// take the winner's tables. So, in the transaction, it first refuses unless
// address still names schema; then it waits for the advisory lock Migrate
// holds while it runs (lockName), so no migration is half way; then it locks
// tenant_identity against a claim and reads it. A schema that records
// another tenant's id is left whole, as Precondition. One that records this
// tenant's id, or none, holds no other tenant's database: a tenant is ready
// only once its id is recorded there, and a claim still to come waits on
// the lock and then fails on the dropped table, so its creation fails and is
// undone instead of running on a half schema. Every statement names the
// schema, so a search_path that changed cannot point a drop elsewhere.
func DiscardTenant(ctx context.Context, address, tenantID, schema string, present []string) error {
	if schema == "" {
		return fault.New(fault.Precondition, "the schema the creation began in is not known; nothing was dropped")
	}
	var b base
	if err := b.connect(ctx, address, "tenant database", "tenant", poolOptions{maxConns: 1}); err != nil {
		return err
	}
	defer func() { _ = b.shutdown() }() // The transaction committed or not; the close changes neither.
	return b.write(ctx, "the tables a failed creation made cannot be dropped", func(tx pgx.Tx) error {
		var current *string
		if err := tx.QueryRow(ctx, `SELECT current_schema()`).Scan(&current); err != nil {
			return err
		}
		if current == nil || *current != schema {
			return fault.New(fault.Precondition, "the address names another schema than when the creation began; nothing was dropped")
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+lockName+`)`); err != nil {
			return err
		}
		qs := pgx.Identifier{schema}.Sanitize()
		var hasIdentity bool
		if err := tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, qs+".tenant_identity").Scan(&hasIdentity); err != nil {
			return err
		}
		if hasIdentity {
			if _, err := tx.Exec(ctx, `LOCK TABLE `+qs+`.tenant_identity IN ACCESS EXCLUSIVE MODE`); err != nil {
				return err
			}
			var recorded string
			err := tx.QueryRow(ctx, `SELECT id FROM `+qs+`.tenant_identity WHERE only_row`).Scan(&recorded)
			switch {
			case err == nil && recorded != tenantID:
				return fault.New(fault.Precondition, "the schema "+schema+" was claimed by another tenant; nothing was dropped")
			case err != nil && !isNoRow(err):
				return err
			}
		}
		now, err := listObjects(ctx, tx)
		if err != nil {
			return err
		}
		for _, o := range now {
			if slices.Contains(present, o) {
				continue
			}
			kind, name, _ := strings.Cut(o, ":")
			qualified := pgx.Identifier{schema, name}.Sanitize()
			var stmt string
			switch kind {
			case "r", "p":
				stmt = "DROP TABLE IF EXISTS " + qualified + " CASCADE"
			case "v":
				stmt = "DROP VIEW IF EXISTS " + qualified + " CASCADE"
			case "m":
				stmt = "DROP MATERIALIZED VIEW IF EXISTS " + qualified + " CASCADE"
			case "S":
				stmt = "DROP SEQUENCE IF EXISTS " + qualified + " CASCADE"
			case "f":
				stmt = "DROP FOREIGN TABLE IF EXISTS " + qualified + " CASCADE"
			case "fn":
				// The name is already quoted with its argument types
				// (schemaObjects); only the schema is put before it.
				stmt = "DROP FUNCTION IF EXISTS " + qs + "." + name + " CASCADE"
			default:
				continue
			}
			if _, err := tx.Exec(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	})
}

// objectQuerier is what listObjects reads through: a pool or a transaction.
type objectQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// listObjects runs schemaObjects.
func listObjects(ctx context.Context, q objectQuerier) ([]string, error) {
	rows, err := q.Query(ctx, schemaObjects)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
