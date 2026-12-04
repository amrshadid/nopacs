// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/driver/postgres"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/registry"
)

// TestRegistryRefusesRemovedTenantsTables guards that a tenant created on
// Postgres, under the name of a removed tenant and with a new id, is refused
// as Precondition and before anything is written while the removed
// tenant's tables are still in the schema its address names: the refusal
// names the database's location, the master holds no tenant of that name,
// and the old tables keep their data. Given an empty schema instead, as the
// refusal says, the same creation succeeds and shows none of that data.
func TestRegistryRefusesRemovedTenantsTables(t *testing.T) {
	ctx := context.Background()
	in := newInstallation(t)
	db := in.database()
	if _, _, err := in.create("lab", db); err != nil {
		t.Fatal(err)
	}
	in.waitState("lab", master.StateReady)
	st, err := in.r.Store("lab")
	if err != nil {
		t.Fatal(err)
	}
	marker := in.audit("nopacs.test/OldTenantMarker")
	marker.TenantName = "lab"
	if err := st.AppendAudit(ctx, marker); err != nil {
		t.Fatal(err)
	}
	removed, err := in.r.Remove(ctx, "lab", in.audit("DeleteTenant"), master.LocalOperator())
	if err != nil {
		t.Fatal(err)
	}

	again := func(address string) (bool, error) {
		_, recorded, err := in.r.Create(ctx, registry.NewTenant{ID: "id-new-lab", Name: "lab", Driver: driver.PostgresDriver, Address: address},
			in.audit("CreateTenant"), master.LocalOperator())
		return recorded, err
	}
	recorded, err := again(in.address(db))
	if fault.KindOf(err) != fault.Precondition {
		t.Fatalf("Create over the removed tenant's tables = %v (kind %v), want precondition", err, fault.KindOf(err))
	}
	if msg := fault.Message(err); !strings.HasPrefix(msg, fault.ReasonTenantDataLeft+": ") || !strings.Contains(msg, removed.Location+", schema public") ||
		strings.Contains(msg, in.pw) || strings.Contains(msg, in.role) {
		t.Errorf("the refusal %q does not give its reason and name the location %q with its schema, or names the login", msg, removed.Location)
	}
	if recorded {
		t.Error("a creation refused before anything was written says it recorded its request")
	}
	if _, merr := in.master.TenantByName(ctx, "lab"); fault.KindOf(merr) != fault.NotFound {
		t.Errorf("the master has a tenant lab after the refusal (%v)", merr)
	}
	if _, known := in.r.State("lab"); known {
		t.Error("the registry knows lab after the refusal")
	}
	var kept int
	owner := connect(t, in.address(db))
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM audit WHERE method = $1`, marker.Method).Scan(&kept); err != nil {
		t.Fatalf("the removed tenant's log cannot be read: %v", err)
	}
	if kept != 1 {
		t.Errorf("the removed tenant's log holds %d marker entries after the refusal, want 1", kept)
	}

	run(t, owner, `CREATE SCHEMA fresh`)
	if _, err := again(atDatabase(t, in.base, db, in.role, in.pw, "fresh")); err != nil {
		t.Fatalf("Create on an empty schema: %v", err)
	}
	st, err = in.r.Store("lab")
	if err != nil {
		t.Fatal(err)
	}
	entries, _, err := st.ListAudit(ctx, master.AuditFilter{}, master.Page{Limit: master.MaxPageLimit})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range entries {
		if a.Method == marker.Method {
			t.Error("the new tenant lab shows the removed tenant's data")
		}
	}
}

// TestRegistryFailedCreationLeavesTheSchemaFree guards that a creation on
// Postgres that fails after its database answered (its migration meets a
// table already named like one of its views) drops what it made in the
// schema and keeps what was there before: the migration runner's table is
// gone, the schema's own tables and their rows stay, the request's entry
// says the remains were discarded, and once the clash is cleared a creation
// of the same name with a new id succeeds instead of being refused.
func TestRegistryFailedCreationLeavesTheSchemaFree(t *testing.T) {
	ctx := context.Background()
	in := newInstallation(t)
	db := in.database()
	owner := connect(t, in.address(db))
	run(t, owner, `CREATE TABLE keep_me (x int)`, `INSERT INTO keep_me VALUES (7)`, `CREATE TABLE series_search_view (x int)`)

	create := func(id string) (string, error) {
		a := in.audit("CreateTenant")
		_, _, err := in.r.Create(ctx, registry.NewTenant{ID: id, Name: "lab", Driver: driver.PostgresDriver, Address: in.address(db)}, a, master.LocalOperator())
		return a.ID, err
	}
	entryID, err := create("id-first-lab")
	if err == nil {
		t.Fatal("the creation whose migration meets a clashing table succeeded")
	}
	t.Logf("failed: %s", fault.Message(err))
	var n int
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename IN ('schema_migrations', 'tenant_identity')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("the failed creation left %d of its tables", n)
	}
	var kept int
	if err := owner.QueryRow(ctx, `SELECT x FROM keep_me`).Scan(&kept); err != nil || kept != 7 {
		t.Errorf("the schema's own table reads %d, %v after the undoing; want 7", kept, err)
	}
	entries, _, err := in.master.ListAudit(ctx, master.AuditFilter{TenantName: "lab"}, master.Page{Limit: master.MaxPageLimit})
	if err != nil {
		t.Fatal(err)
	}
	discarded := ""
	for _, a := range entries {
		if a.ID == entryID {
			discarded = a.Details[registry.DetailDiscarded]
		}
	}
	if discarded != "true" {
		t.Errorf("the failed request's entry says discarded %q, want true", discarded)
	}

	run(t, owner, `DROP TABLE series_search_view`)
	if _, err := create("id-second-lab"); err != nil {
		t.Fatalf("creating the name again after the failure: %v", err)
	}
	if err := owner.QueryRow(ctx, `SELECT x FROM keep_me`).Scan(&kept); err != nil || kept != 7 {
		t.Errorf("the schema's own table reads %d, %v after the creation; want 7", kept, err)
	}
}

// TestRegistryConcurrentCreationsOnOneDatabase guards two creations of
// different names on one database address at once: exactly one succeeds,
// the other is refused, and the winner's tables and data stay whole. Both
// would otherwise find the schema free; the loser's claim is refused by the
// schema's identity record, and undoing it dropped every table the winner
// had made, leaving a ready tenant whose store failed on a missing table.
// It runs a few rounds, as the race is not met every time.
func TestRegistryConcurrentCreationsOnOneDatabase(t *testing.T) {
	ctx := context.Background()
	in := newInstallation(t)
	for round := range 4 {
		db := in.database()
		names := []string{fmt.Sprintf("aaa%d", round), fmt.Sprintf("bbb%d", round)}
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, name := range names {
			wg.Go(func() { _, _, errs[i] = in.create(name, db) })
		}
		wg.Wait()
		var winner, loser string
		var refusal error
		switch {
		case errs[0] == nil && errs[1] == nil:
			t.Fatalf("round %d: both creations on one database succeeded", round)
		case errs[0] != nil && errs[1] != nil:
			t.Fatalf("round %d: neither creation succeeded: %v; %v", round, errs[0], errs[1])
		case errs[0] == nil:
			winner, loser, refusal = names[0], names[1], errs[1]
		default:
			winner, loser, refusal = names[1], names[0], errs[0]
		}
		t.Logf("round %d: %s won; %s: %s", round, winner, loser, fault.Message(refusal))
		if _, merr := in.master.TenantByName(ctx, loser); fault.KindOf(merr) != fault.NotFound {
			t.Errorf("round %d: the master has a row for the refused %s (%v)", round, loser, merr)
		}
		st, err := in.r.Store(winner)
		if err != nil {
			t.Fatalf("round %d: the winner's store: %v", round, err)
		}
		marker := in.audit("nopacs.test/WinnerMarker")
		marker.TenantName = winner
		if err := st.AppendAudit(ctx, marker); err != nil {
			t.Errorf("round %d: the winner %s cannot write after the other's failure: %v", round, winner, err)
			continue
		}
		entries, _, err := st.ListAudit(ctx, master.AuditFilter{}, master.Page{Limit: master.MaxPageLimit})
		if err != nil || !slices.ContainsFunc(entries, func(a master.AuditEntry) bool { return a.ID == marker.ID }) {
			t.Errorf("round %d: the winner's log does not read back its entry (%v)", round, err)
		}
		var tables int
		owner := connect(t, in.address(db))
		if err := owner.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename IN ('schema_migrations', 'tenant_identity', 'audit')`).Scan(&tables); err != nil || tables != 3 {
			t.Errorf("round %d: the winner's schema holds %d of its three marker tables (%v)", round, tables, err)
		}
	}
}

// TestDiscardTenantKeepsAnotherTenantsSchema guards that the undoing of a
// failed creation drops nothing in a schema that records another tenant's
// id, or when the address now names another schema than the creation found
// free: both are Precondition and every table stays. Given the id the
// schema records and its own schema, it drops what is not in the list it
// was given, and keeps what is.
func TestDiscardTenantKeepsAnotherTenantsSchema(t *testing.T) {
	ctx := context.Background()
	in := newInstallation(t)
	db := in.database()
	if _, _, err := in.create("first", db); err != nil {
		t.Fatal(err)
	}
	address := in.address(db)
	owner := connect(t, address)
	run(t, owner, `CREATE TABLE keep_me (x int)`)
	count := func() int {
		t.Helper()
		var n int
		if err := owner.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()

	if err := postgres.DiscardTenant(ctx, address, "id-other", "public", nil); fault.KindOf(err) != fault.Precondition {
		t.Errorf("Discard for another tenant's id = %v, want precondition", err)
	}
	if n := count(); n != before {
		t.Errorf("Discard for another tenant's id left %d of %d tables", n, before)
	}
	if err := postgres.DiscardTenant(ctx, address, "id-first", "elsewhere", nil); fault.KindOf(err) != fault.Precondition {
		t.Errorf("Discard for another schema = %v, want precondition", err)
	}
	if n := count(); n != before {
		t.Errorf("Discard for another schema left %d of %d tables", n, before)
	}
	if err := postgres.DiscardTenant(ctx, address, "id-first", "public", []string{"r:keep_me"}); err != nil {
		t.Fatalf("Discard for the schema's own tenant: %v", err)
	}
	if n := count(); n != 1 {
		t.Errorf("Discard for the schema's own tenant left %d tables, want keep_me alone", n)
	}
}
