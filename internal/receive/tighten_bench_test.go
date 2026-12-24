// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// seriesSize is the number of instances of the series BenchmarkTightenASeries
// revises.
const seriesSize = 500

// BenchmarkTightenASeries measures the core of revising a series under a
// newer profile version: each of 500 archived instances (a public CT slice
// de-identified by the first version) is read, run through the newer
// version's engine, written again and checked, as the revision does for
// each instance of the series, apart from the catalog and storage steps
// around it. One operation is the whole series; the bytes per operation
// are the archived bytes read.
func BenchmarkTightenASeries(b *testing.B) {
	v1ref, v2ref := tenant.ProfileRef{Name: "research", Version: 1}, tenant.ProfileRef{Name: "research", Version: 2}
	older := tightenEngine(b, v1ref)
	newer := tightenEngine(b, v2ref, tightenRule("kvp", "KVP", removeAction))
	archived := archivedByV1(b, older)
	o := tightenOptions()
	b.SetBytes(int64(len(archived)) * seriesSize)
	b.ResetTimer()
	for range b.N {
		for range seriesSize {
			got, err := TightenFile(b.Context(), newer, older, archived, engine.Reception{}, o)
			if err != nil || got.Hold != nil || got.Written == nil {
				b.Fatalf("tighten: hold %+v err %v", got.Hold, err)
			}
		}
	}
}
