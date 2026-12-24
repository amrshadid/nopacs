// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// BenchmarkRecordReleasedFiles measures what the order a store gives a
// received file a release put back adds to recording a batch of 100 files:
// the same batch recorded as received, and recorded as released (one more
// write for each file, which gives it its place among the database's
// writes). On SQLite always, on Postgres when its service is named.
func BenchmarkRecordReleasedFiles(b *testing.B) {
	for _, be := range backends[:2] {
		for _, released := range []bool{false, true} {
			name := "received"
			if released {
				name = "released"
			}
			b.Run(be.name+"/"+name, func(b *testing.B) {
				opts := be.opts(b)
				opts.manual = true
				e := newEnv(b, opts)
				b.Cleanup(func() { _ = e.p.area.Close() })
				base := *e.landChecked(studyFiles[0]).d.received
				base.Released = released
				if released {
					base.Association = ""
				}
				next := 0
				b.ResetTimer()
				for range b.N {
					rows := make([]tenant.ReceivedFile, 100)
					for i := range rows {
						f := base
						f.SOPInstanceUID = fmt.Sprintf("2.25.9%d", next)
						f.SHA256 = tenant.SHA256(sha256.Sum256([]byte(f.SOPInstanceUID)))
						rows[i] = f
						next++
					}
					if _, err := e.store.AddReceivedFiles(e.ctx, rows, e.p.now(), nil); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
