// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/auditseal"
	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The details of a restore's entry.
const (
	detailTenantID      = "tenant_id"
	detailSchemaVersion = "schema_version"
	detailRemoveTime    = "remove_time"
	detailCopyChecked   = "copy_checked"
)

// ownerSurveyor is what a Handoffs also does when it can read every owner
// record of a tenant's storages without stopping at the first that fails
// (backup.OwnerCheck.Survey): a restore's answer names each storage.
type ownerSurveyor interface {
	Survey(ctx context.Context, id, name string, st tenant.Store) ([]backup.StorageSurvey, error)
}

// removal is what the installation's log keeps of a tenant's removal.
// head is where its database stood, from this removal's entry or, when
// that recorded none, from headFrom, the newest earlier removal of the
// same id that did; head is empty when none did.
type removal struct {
	id, driver, location string
	at                   time.Time
	head                 registry.LogHead
	headFrom             time.Time
}

// removalOf returns the removal of the tenant named name that its entry
// recorded with the tenant's id: a done DeleteTenant entry of that name,
// read through the log's method filter, newest first. With id empty the
// newest is taken; otherwise the one whose tenant_id detail is id, so a
// name removed more than once can be taken back from an older removal.
// NotFound when there is none: the name was never removed (with that id),
// its removal is older than removals' entries naming the id, or retention
// pruned it.
func (c *core) removalOf(ctx context.Context, name, id string) (removal, error) {
	f := master.AuditFilter{TenantName: name, Method: nopacsv1connect.TenantServiceDeleteTenantProcedure, Outcome: master.OutcomeDone}
	page := master.Page{Limit: master.MaxPageLimit}
	var r removal
	var e master.AuditEntry
	for {
		entries, next, err := c.master.ListAudit(ctx, f, page)
		if err != nil {
			return removal{}, err
		}
		for _, x := range entries {
			got := x.Details[registry.DetailTenantID]
			if e.ID == "" {
				if got == "" && id == "" {
					return removal{}, noRemoval(name, id)
				}
				if got == "" || (id != "" && got != id) {
					continue
				}
				e = x
				r = removal{id: got, driver: x.Details[registry.DetailDatabaseType], location: x.Details[registry.DetailLocation], at: x.Time}
				if master.ValidateID("tenant id", r.id) != nil {
					return removal{}, fault.New(fault.Internal, "api: the removal's entry of the tenant "+name+" holds an id that is not valid")
				}
			} else if got != r.id {
				continue
			}
			// The head of this removal, or of the newest earlier one of the
			// same id when this one's database did not answer: its mark is
			// a lower bound of the database's at the newer removal.
			head, err := registry.LogHeadOf(r.id, x.Details)
			if err != nil {
				return removal{}, err
			}
			if !head.Empty() {
				r.head, r.headFrom = head, x.Time
				return r, nil
			}
		}
		if next == "" {
			break
		}
		page.Cursor = next
	}
	if e.ID == "" {
		return removal{}, noRemoval(name, id)
	}
	return r, nil
}

// noRemoval is removalOf's NotFound.
func noRemoval(name, id string) error {
	what := "no removal of a tenant named " + name
	if id != "" {
		what += " with the id " + id
	}
	return fault.New(fault.NotFound, what+" that recorded its id is in the installation's log: "+
		"it was never removed, or removed before removals recorded the id, or retention pruned the entry; "+
		"it comes back only by restoring the installation's backup")
}

// copyCheck says what the older-copy check of rm compares, or why it
// cannot be made, as TenantRestoreFound.copy_check says it.
func copyCheck(rm removal) (bool, string) {
	switch {
	case rm.head.Empty():
		return false, "not checked: no removal of this tenant recorded where its database stood (it did not answer when it was removed), " +
			"so an older copy of the database would not be refused; make sure this is the database the removal left"
	case !rm.headFrom.Equal(rm.at):
		return true, "checked against the earlier removal of " + rm.headFrom.UTC().Format(time.RFC3339) +
			": the removal of " + rm.at.UTC().Format(time.RFC3339) + " could not read the database, so changes made between the two are not checked"
	default:
		return true, "checked: the database reaches the change mark and audit log its removal found"
	}
}

// RestoreTenant registers again a tenant DeleteTenant removed, from the
// database it left, under the id it had (tenant.proto).
func (s tenantService) RestoreTenant(ctx context.Context, req *v1.RestoreTenantRequest) (*v1.RestoreTenantResponse, error) {
	return racing(ctx, req.GetIdempotencyKey(), req, s.serveRestoreTenant)
}

// serveRestoreTenant serves RestoreTenant once; racing serves it again
// after a race lost to another request with its idempotency key.
func (s tenantService) serveRestoreTenant(ctx context.Context, req *v1.RestoreTenantRequest) (*v1.RestoreTenantResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.TenantServiceRestoreTenantProcedure)
	if err != nil {
		return nil, err
	}
	name, address, validate := req.GetName(), req.GetDatabaseAddress(), req.GetValidateOnly()
	facts := access.Facts{Object: tenantObject(name), TenantName: name, Details: map[string]string{detailValidateOnly: strconv.FormatBool(validate)}}
	if err := tenantName("name", name); err != nil {
		return nil, c.failWith(d, nil, facts, err)
	}
	if len(address) > MaxDatabaseAddressLength {
		return nil, c.failWith(d, nil, facts, invalid("database_address", "is at most 4 KiB"))
	}
	if id := req.GetTenantId(); id != "" && master.ValidateID("tenant id", id) != nil {
		return nil, c.failWith(d, nil, facts, invalid("tenant_id", "is the tenant_id detail of a DeleteTenant entry"))
	}
	// A request sent again with its idempotency key is answered the tenant
	// the first restored, in its state now.
	var first string
	if d, first, err = c.keyedCreate(ctx, d, nil, req, req.GetIdempotencyKey(), validate); err != nil {
		return nil, c.failWith(d, nil, facts, err)
	} else if first != "" {
		t, err := c.master.TenantByName(ctx, strings.TrimPrefix(first, "tenant/"))
		if err != nil {
			return nil, c.failWith(d, nil, facts, err)
		}
		c.record(d, nil, master.OutcomeDone, "", repeatFacts(first))
		return &v1.RestoreTenantResponse{Tenant: c.tenantView(t)}, nil
	}
	if c.handoffs == nil {
		return nil, c.failWith(d, nil, facts, fault.New(fault.Unavailable, "this server restores no tenant"))
	}
	if err := c.exports.takeRestore(name); err != nil {
		return nil, c.failWith(d, nil, facts, err)
	}
	defer c.exports.endRestore(name)

	// A name taken is said as such, before the log is read: a tenant of that
	// name may have been removed and made again since.
	if _, err := c.master.TenantByName(ctx, name); err == nil {
		return nil, c.failWith(d, nil, facts, fault.New(fault.Conflict, "a tenant named "+name+" exists"))
	} else if fault.KindOf(err) != fault.NotFound {
		return nil, c.failWith(d, nil, facts, err)
	}
	rm, err := c.removalOf(ctx, name, req.GetTenantId())
	if err != nil {
		return nil, c.failWith(d, nil, facts, err)
	}
	facts.Details[detailTenantID] = rm.id
	facts.Details[detailRemoveTime] = rm.at.UTC().Format(time.RFC3339Nano)
	switch rm.driver {
	case master.SQLiteDriver:
		if address != "" {
			return nil, c.failWith(d, nil, facts, invalid("database_address", "is empty for a SQLite tenant: its file is in the data directory"))
		}
	case master.PostgresDriver:
		if address == "" {
			return nil, c.failWith(d, nil, facts, invalid("database_address", "is required for a Postgres tenant: the removal kept no address"))
		}
	default:
		return nil, c.failWith(d, nil, facts, fault.New(fault.Internal, "api: the removal's entry of the tenant "+name+" names no database type this server knows"))
	}
	nt := registry.NewTenant{ID: rm.id, Name: name, Driver: rm.driver, Address: address, Restore: true, Anchor: rm.head.Anchor}
	found, st, err := c.inspectRemoved(ctx, nt, rm)
	defer func() {
		if st != nil {
			_ = st.Close()
		}
	}()
	if err != nil {
		return nil, c.failWith(d, nil, facts, err)
	}
	facts.Details[detailSchemaVersion] = strconv.Itoa(int(found.GetSchemaVersion()))
	facts.Details[detailCopyChecked] = strconv.FormatBool(found.GetCopyChecked())
	if validate {
		// A storage that stops the restore is in the answer, for the person
		// deciding it; nothing is written.
		c.record(d, nil, master.OutcomeDone, "", facts)
		return &v1.RestoreTenantResponse{Found: found}, nil
	}
	for _, sv := range found.GetStorages() {
		if sv.GetProblem() != "" {
			return nil, c.failWith(d, nil, facts, fault.New(fault.KindOf(storageProblem(sv)), sv.GetProblem()+"; the tenant is not restored"))
		}
	}
	// The database was opened as its removal left it, perhaps by an earlier
	// version: what follows writes it, so it is brought to this version's
	// schema now, after every check and after the preview, which writes
	// nothing.
	if err := st.Migrate(ctx); err != nil {
		return nil, c.failWith(d, nil, facts, err)
	}
	// The owner records go one generation further before the tenant is
	// registered, as a reclaim takes them: nothing writes the tenant until
	// it is, and an export made before the removal then meets a later
	// generation than it holds and is refused at its import.
	if _, err := c.handoffs.Reclaim(ctx, rm.id, name, st); err != nil {
		return nil, c.failWith(d, nil, facts, err)
	}
	facts.Details[detailOwnerGenerations] = ownerGenerations(ctx, st)
	// The registry opens the database itself: this store closes first, so
	// a SQLite file is never held by two stores of one process.
	_ = st.Close()
	st = nil
	entry := d.Entry(master.OutcomeDone, "", facts)
	row, recorded, err := c.reg.Create(ctx, nt, entry, d.Actor(master.Installation, master.RoleAdmin))
	if err != nil {
		if !recorded {
			return nil, c.failWith(d, nil, facts, err)
		}
		return nil, c.toAPI(d, err)
	}
	return &v1.RestoreTenantResponse{Found: found, Tenant: c.tenantView(row)}, nil
}

// storageProblem returns the kind of the error a storage's problem stops a
// restore with: Unavailable for a storage that does not answer, which may
// answer later, and Precondition for an owner record that names another
// installation, tenant or generation.
func storageProblem(sv *v1.TenantRestoreStorage) error {
	if !sv.GetAnswers() {
		return fault.New(fault.Unavailable, sv.GetProblem())
	}
	return fault.New(fault.Precondition, sv.GetProblem())
}

// inspectRemoved opens the database the removal rm left for nt, checks it
// is that tenant of this installation at a schema this binary knows, and
// reads what the answer says of it. The store is returned open, also with
// an error once it was opened, for the caller to close.
func (c *core) inspectRemoved(ctx context.Context, nt registry.NewTenant, rm removal) (*v1.TenantRestoreFound, tenant.Store, error) {
	st, loc, err := c.reg.OpenRemoved(ctx, nt)
	if err != nil {
		return nil, nil, err
	}
	if nt.Driver == master.PostgresDriver && rm.location != "" && loc != rm.location {
		return nil, st, fault.New(fault.Precondition, "the address names "+loc+", and the tenant "+nt.Name+" was removed from "+rm.location+
			": give the address of the database its removal left")
	}
	version, err := st.Version(ctx)
	if err != nil {
		return nil, st, err
	}
	// A database made from another baseline, or upgraded by a newer
	// binary, is never opened and migrated as this tenant.
	if sc, ok := st.(interface{ CheckSchema(context.Context) error }); ok {
		if err := sc.CheckSchema(ctx); err != nil {
			return nil, st, fault.New(fault.Precondition, "the tenant's database is at a schema this server does not know: "+fault.Message(err))
		}
	}
	if err := c.reg.ProveRemoved(ctx, nt.ID, st); err != nil {
		return nil, st, err
	}
	verify := func(cp master.AuditCheckpoint) error { return auditseal.CheckSigned(c.keys, c.installation, nt.ID, cp) }
	if err := c.reg.CheckHead(ctx, st, rm.head, verify); err != nil {
		return nil, st, err
	}
	found := &v1.TenantRestoreFound{
		TenantId:           nt.ID,
		DatabaseType:       databaseType(nt.Driver),
		DataLocation:       loc,
		SchemaVersion:      int32(version),                      //nolint:gosec // G115: a schema version is small.
		KnownSchemaVersion: int32(c.reg.KnownSchema(nt.Driver)), //nolint:gosec // G115: a schema version is small.
		RemoveTime:         timestamp(rm.at),
	}
	found.CopyChecked, found.CopyCheck = copyCheck(rm)
	sur, ok := c.handoffs.(ownerSurveyor)
	if !ok {
		return found, st, nil
	}
	survey, err := sur.Survey(ctx, nt.ID, nt.Name, st)
	if err != nil {
		return nil, st, err
	}
	for _, sv := range survey {
		found.Storages = append(found.Storages, &v1.TenantRestoreStorage{Name: sv.Storage, Answers: sv.Answers, Problem: sv.Problem, OwnerGeneration: sv.Generation})
	}
	return found, st, nil
}
