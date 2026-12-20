// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// DatasetRows are the statements that fill a tenant's catalog for
// BenchCreateDataset, what differs between the databases given by the
// driver.
type DatasetRows struct {
	// Exec runs one statement on the tenant's database.
	Exec func(statement string) error
	// Sum is the expression of 32 bytes for the row number x, and Now that of
	// a time column.
	Sum, Now string
	// Override is the clause that writes an id the database makes itself.
	Override string
}

// fill writes n instances, 200 a series and 5 series a study, through SQL: the
// port's own way to archive them would take most of the run.
func (r DatasetRows) fill(b *testing.B, n int) {
	b.Helper()
	numbers := func(n int) string {
		return `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < ` + strconv.Itoa(n) + `) `
	}
	studies, series := n/1000, n/200
	ref := func(prefix, x string) string {
		return `'` + prefix + `' || substr(CAST(1000000000000000000 + ` + x + ` AS TEXT), 2, 18)`
	}
	for _, s := range []string{
		`INSERT INTO patients (id, label, folded, created, updated, ref)` + r.Override + ` VALUES (1, 'p', 'p', ` + r.Now + `, ` + r.Now + `, 'pt123456789012345678')`,
		numbers(studies) + `INSERT INTO studies (id, study_uid, patient_id, label, folded, storage, created, updated, ref, patient_ref)` + r.Override +
			` SELECT x, '1.2.826.0.1.3680043.8.498.1.' || x, 1, 's' || x, 's' || x, 'main', ` + r.Now + `, ` + r.Now + `, ` + ref("st", "x") + `, 'pt123456789012345678' FROM c`,
		numbers(series) + `INSERT INTO series (id, study_id, series_uid, study_uid, label, folded, instances, bytes, created, updated, patient_label, study_label, storage, ref, patient_ref, study_ref)` +
			r.Override + ` SELECT x, (x - 1) / 5 + 1, '1.2.826.0.1.3680043.8.498.2.' || x, '1.2.826.0.1.3680043.8.498.1.' || ((x - 1) / 5 + 1), 'r' || x, 'r' || x, 200, 1, ` +
			r.Now + `, ` + r.Now + `, 'p', 's' || ((x - 1) / 5 + 1), 'main', ` + ref("se", "x") + `, 'pt123456789012345678', ` + ref("st", "(x - 1) / 5 + 1") + ` FROM c`,
		numbers(n) + `INSERT INTO instances (series_id, sop_instance_uid, reception_id, sha256, storage_key, byte_offset, byte_length, size, held_at)
			SELECT (x - 1) / 200 + 1, '1.2.826.0.1.3680043.8.498.3.' || ((x * 7919) % 1000003) || '.' || x, 'rc', ` + r.Sum + `, '', 0, 524288, 524288, ` + r.Now + ` FROM c`,
	} {
		if err := r.Exec(s); err != nil {
			b.Fatal(err)
		}
	}
}

// writeUntil writes an audit entry every two milliseconds until stop closes
// and keeps the longest wait for one in longest.
func (e *env) writeUntil(stop <-chan struct{}, longest *time.Duration) error {
	for {
		start := time.Now()
		if err := e.s.AppendAudit(e.ctx, e.audit()); err != nil {
			return err
		}
		*longest = max(*longest, time.Since(start))
		select {
		case <-stop:
			return nil
		case <-time.After(2 * time.Millisecond):
		}
	}
}

// BenchCreateDataset measures one snapshot and its delete of 1,000, 20,000 and 200,000
// instances on a store open returns filled, and, as ms/longest-write, the
// longest an audit entry written beside it every two milliseconds waited: what
// a reception's own writes wait for while a large snapshot is made.
func BenchCreateDataset(b *testing.B, open func(b *testing.B) (tenant.Pipeline, DatasetRows)) {
	for _, n := range []int{1000, 20000, 200000} {
		b.Run("instances="+strconv.Itoa(n), func(b *testing.B) {
			store, rows := open(b)
			rows.fill(b, n)
			e := &env{s: store, ctx: context.Background()}
			var longest, deletes time.Duration
			i := 0
			for b.Loop() {
				i++
				d := newDataset("bench-" + strconv.Itoa(i))
				d.MaxMembers = 1000000
				stop, ended := make(chan struct{}), make(chan error, 1)
				go func() { ended <- e.writeUntil(stop, &longest) }()
				made, err := store.CreateDataset(e.ctx, d, e.audit())
				close(stop)
				if werr := <-ended; werr != nil || err != nil {
					b.Fatal(err, werr)
				}
				if made.Members != int64(n) {
					b.Fatalf("the snapshot holds %d members, want %d", made.Members, n)
				}
				start := time.Now()
				if err := store.DeleteDataset(e.ctx, d.ID, e.audit()); err != nil {
					b.Fatal(err)
				}
				deletes += time.Since(start)
			}
			b.ReportMetric(float64(longest.Microseconds())/1000, "ms/longest-write")
			b.ReportMetric(float64(deletes.Microseconds())/1000/float64(i), "ms/delete")
		})
	}
}
