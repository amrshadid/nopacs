// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// How a checked Relocation is written into the restored databases.

// storageMove is what a relocation changes of one S3 storage's row: its
// endpoint, normalized, and its bucket; "" keeps the row's.
type storageMove struct {
	endpoint, bucket string
}

// endpointOr returns the move's endpoint, or was when it keeps it.
func (m storageMove) endpointOr(was string) string {
	if m.endpoint != "" {
		return m.endpoint
	}
	return was
}

// bucketOr returns the move's bucket, or was when it keeps it.
func (m storageMove) bucketOr(was string) string {
	if m.bucket != "" {
		return m.bucket
	}
	return was
}

// storageMoves returns what r changes of each S3 storage, by tenant name
// then storage name, and the changes as the report names them, by tenant
// name, then in the order of p's storages. Each endpoint is the normalized
// one, as the tenant's database stores it.
func (r Relocation) storageMoves(p places) (map[string]map[string]storageMove, []Relocated) {
	moves := map[string]map[string]storageMove{}
	var out []Relocated
	for _, name := range slices.Sorted(maps.Keys(p.storages)) {
		for _, s := range p.storages[name] {
			if s.Type != tenant.StorageS3 {
				continue
			}
			var mv storageMove
			endpoint, _ := tenant.NormalizeEndpoint(s.S3.Endpoint)
			ref := name + "/" + s.Name
			for _, e := range r.Endpoints {
				from, _ := tenant.NormalizeEndpoint(e.From)
				to, err := tenant.NormalizeEndpoint(e.To)
				if from == endpoint && err == nil {
					mv.endpoint = to
					out = append(out, Relocated{What: "endpoint", Name: ref, From: endpoint, To: to})
				}
			}
			for _, b := range r.Buckets {
				if b.Tenant == name && b.Storage == s.Name {
					mv.bucket = b.Bucket
					out = append(out, Relocated{What: "bucket", Name: ref, From: s.S3.Bucket, To: b.Bucket})
				}
			}
			if mv != (storageMove{}) {
				if moves[name] == nil {
					moves[name] = map[string]storageMove{}
				}
				moves[name][s.Name] = mv
			}
		}
	}
	return moves, out
}

// relocatedSource is the snapshot.Source of a tenant's section that a
// restore loads onto copies: each S3 storage's row moved (storageMoves) on
// its way to the database. The row is written as the load writes every
// other, not through the port's change of a storage, which refuses to move
// a storage a reception not ended names: the backup's unfinished receptions
// name theirs, and the reconcile marks them lost after.
type relocatedSource struct {
	snapshot.Source
	moves map[string]storageMove
	// nameAt, endpointAt and bucketAt are the columns of the storages
	// table being read; nameAt is -1 for any other table.
	nameAt, endpointAt, bucketAt int
}

// NextTable implements snapshot.Source.
func (s *relocatedSource) NextTable() (snapshot.Table, bool, error) {
	t, ok, err := s.Source.NextTable()
	s.nameAt = -1
	if !ok || err != nil || t.Name != "storages" {
		return t, ok, err
	}
	at := func(name string) int {
		return slices.IndexFunc(t.Columns, func(c snapshot.Column) bool { return c.Name == name })
	}
	s.nameAt, s.endpointAt, s.bucketAt = at("name"), at("s3_endpoint"), at("s3_bucket")
	if s.nameAt < 0 || s.endpointAt < 0 || s.bucketAt < 0 {
		return t, false, fault.New(fault.Invalid, "backup: the backup's storages table lacks a column a restore onto copies writes")
	}
	return t, ok, nil
}

// NextRow implements snapshot.Source.
func (s *relocatedSource) NextRow(values []any) (bool, error) {
	ok, err := s.Source.NextRow(values)
	if !ok || err != nil || s.nameAt < 0 {
		return ok, err
	}
	name, _ := values[s.nameAt].(string)
	mv, found := s.moves[name]
	if !found {
		return true, nil
	}
	if mv.endpoint != "" {
		values[s.endpointAt] = mv.endpoint
	}
	if mv.bucket != "" {
		values[s.bucketAt] = mv.bucket
	}
	return true, nil
}

// relocating returns the wrap of the load of the section of the tenant
// named tenantName that moves its S3 storages as r says, or nil when r
// moves none of them.
func (r Relocation) relocating(p places, tenantName string) func(snapshot.Source) snapshot.Source {
	moves, _ := r.storageMoves(p)
	if len(moves[tenantName]) == 0 {
		return nil
	}
	return func(src snapshot.Source) snapshot.Source {
		return &relocatedSource{Source: src, moves: moves[tenantName], nameAt: -1}
	}
}

// relocate applies r, checked against p (check), to the restored master
// before any owner record or storage is read: storage.directory-roots and
// storage.s3-endpoints, each with its audit entry. The S3 storages' rows
// were moved as their tenants' databases were loaded (relocating). It
// returns every change, roots first, as the report and the restore's audit
// entry name them.
func relocate(ctx context.Context, cfg RestoreConfig, m master.Store, r Relocation, p places, now time.Time) ([]Relocated, error) {
	if r.IsZero() {
		return nil, nil
	}
	roots, endpoints, err := r.check(p)
	if err != nil {
		return nil, err
	}
	user, method := restoreUser, restoreMethod
	if cfg.reconcileOnly {
		user, method = reconcileUser, reconcileMethod
	}
	entry := func(object, reason string) master.AuditEntry {
		return master.AuditEntry{ID: randid.ID(), Time: now, LocalUser: user, Method: method, Object: object, Outcome: master.OutcomeDone,
			Reason: reason}
	}
	var out []Relocated
	if len(r.Roots) > 0 {
		was, _ := settings.ParseDirectoryRoots(p.roots)
		for _, mv := range r.Roots {
			old, _ := was.Lookup(mv.Name)
			out = append(out, Relocated{What: "root", Name: mv.Name, From: old.Path, To: mv.Path})
		}
		if err := m.SetSetting(ctx, settings.StorageDirectoryRoots, roots.String(),
			entry(settings.StorageDirectoryRoots, "a restore reads the storages under each root named at the copy given"), master.LocalOperator()); err != nil {
			return out, prefixed(err, "backup: storage.directory-roots cannot be pointed at the copies given: ")
		}
	}
	if len(r.Endpoints) > 0 {
		if err := m.SetSetting(ctx, settings.StorageS3Endpoints, endpoints.String(),
			entry(settings.StorageS3Endpoints, "a restore reads the S3 storages at each endpoint named at the endpoint given"), master.LocalOperator()); err != nil {
			return out, prefixed(err, "backup: storage.s3-endpoints cannot be pointed at the endpoints given: ")
		}
	}
	_, moved := r.storageMoves(p)
	return append(out, moved...), nil
}

// relocateInPlace points each S3 storage r moves at its copy in the tenant's
// database a site restored in place (tenant.InPlaceRelocating), p being
// what r was checked against: a reconcile loads no rows, so the move a
// restore makes as it loads them (relocating) is written here, the storage's
// files, its replicas and its primary's included, after the reconcile's
// marker is written. Each tenant's moves are one write judged on their end
// state, so a set that swaps two storages' places is not refused half way.
func relocateInPlace(ctx context.Context, r Relocation, p places, tenants []openedTenant, now time.Time) error {
	moves, _ := r.storageMoves(p)
	for _, t := range tenants {
		mv := moves[t.row.Name]
		if len(mv) == 0 {
			continue
		}
		ri, ok := t.store.(tenant.InPlaceRelocating)
		if !ok {
			return fault.New(fault.Internal, "backup: this database type cannot be reconciled")
		}
		set := make([]tenant.StorageMove, 0, len(mv))
		for _, name := range slices.Sorted(maps.Keys(mv)) {
			set = append(set, tenant.StorageMove{Storage: name, Endpoint: mv[name].endpoint, Bucket: mv[name].bucket})
		}
		if err := ri.RelocateStorages(ctx, set, now); err != nil {
			return prefixed(err, "backup: the storages of the tenant "+t.row.Name+" cannot be pointed at their copies: ")
		}
	}
	return nil
}
