// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestPackagesTablesComeWithTheirMigration guards the migration that adds
// the download package tables: a tenant database at the schema before it
// has none, keeps its instance rows through the migration, and then stores
// a package holding such an instance and reads it back whole.
func TestPackagesTablesComeWithTheirMigration(t *testing.T) {
	ctx := context.Background()
	s, err := OpenTenant(ctx, filepath.Join(t.TempDir(), "tenant.db"), "t1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	const before = 11
	if len(tenantMigrations) <= before || tenantMigrations[before].Name != "0012_download_packages.sql" {
		t.Fatalf("the test expects the download packages migration to be the 12th")
	}
	if err := s.MigrateTo(ctx, before); err != nil {
		t.Fatal(err)
	}
	var tables int
	if err := s.p.write.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name IN ('packages', 'package_members', 'package_left_out')`).Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("before the migration %d package tables exist (%v), want none", tables, err)
	}
	sum := make([]byte, 32)
	sum[0] = 9
	if _, err := s.p.write.ExecContext(ctx, `INSERT INTO instances (series_id, sop_instance_uid, reception_id, sha256, storage_key,
		byte_offset, byte_length, size, held_at) VALUES (1, '1.2.3', 'r1', ?, '', 0, 10, 10, 0)`, sum); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	token := tenant.SHA256{1}
	p := tenant.NewPackage{ID: "pkg1", OwnerKey: "key-1", Expires: now.Add(time.Hour), State: tenant.PackageReady, Format: tenant.PackageTar,
		Layout: tenant.PackagePlain, FixedTime: now, SafePathVersion: 1, TokenSHA256: token, ETag: "e1"}
	members := []tenant.PackageMember{{Ord: 0, Part: 0, SOPInstanceUID: "1.2.3", Path: "a/b.dcm", Size: 10, SHA256: tenant.SHA256(sum),
		CRC32: tenant.KnownCRC32(0xDEADBEEF)}}
	audit := master.AuditEntry{ID: "a1", Time: now, Method: "CreatePackage", Outcome: master.OutcomeDone}
	made, err := s.CreatePackage(ctx, p, members, nil, now, audit)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.PackageByToken(ctx, token)
	if err != nil || got.ID != made.ID || got.Files != 1 || got.Bytes != 10 || got.Parts != 1 {
		t.Fatalf("PackageByToken = %+v, %v; want the package made, one file of 10 bytes", got, err)
	}
	read, _, err := s.PackageMembers(ctx, "pkg1", -1, master.Page{Limit: 10})
	if err != nil || len(read) != 1 || read[0] != members[0] {
		t.Fatalf("PackageMembers = %+v, %v; want %+v", read, err, members)
	}
}
