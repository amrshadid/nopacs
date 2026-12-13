// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestInstancesMadeBeforeTheCRC32ColumnReadUnknown guards the migration that
// adds the CRC-32 column: a tenant database at the schema before it keeps
// its instance rows through the migration, they answer an unknown CRC-32
// with their checksum intact, and a fill then records one.
func TestInstancesMadeBeforeTheCRC32ColumnReadUnknown(t *testing.T) {
	ctx := context.Background()
	s, err := OpenTenant(ctx, filepath.Join(t.TempDir(), "tenant.db"), "t1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	before := len(tenantMigrations) - 1
	if tenantMigrations[before].Name != "0011_instance_crc32.sql" {
		t.Fatalf("migration %d is %s; the test expects the CRC-32 one to be the last", before+1, tenantMigrations[before].Name)
	}
	if err := s.MigrateTo(ctx, before); err != nil {
		t.Fatal(err)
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
	got, err := s.InstanceChecksums(ctx, []string{"1.2.3"})
	if err != nil {
		t.Fatal(err)
	}
	c, ok := got["1.2.3"]
	if !ok || c.CRC32.Known || c.ArchivedSHA256 != tenant.SHA256(sum) {
		t.Fatalf("an instance made before the column answers %+v, %v; want its checksum and an unknown CRC-32", c, ok)
	}
	if filled, err := s.FillInstanceCRC32(ctx, "1.2.3", tenant.SHA256(sum), 0xDEADBEEF); err != nil || !filled {
		t.Fatalf("FillInstanceCRC32 = %v, %v; want true", filled, err)
	}
	got, _ = s.InstanceChecksums(ctx, []string{"1.2.3"})
	if got["1.2.3"].CRC32 != tenant.KnownCRC32(0xDEADBEEF) {
		t.Fatalf("after a fill the CRC-32 is %+v", got["1.2.3"].CRC32)
	}
}
