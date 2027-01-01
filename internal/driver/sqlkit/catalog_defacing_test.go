// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestKeptOfReadsABoundedPart guards how much of the archive one page of the
// series without a defacing record reads. Where every series has a record a
// page would otherwise read them all to answer nothing: it must stop at the
// bound, answer the rows it found, none included, with the key of the last
// row it read, and lose and repeat no row over the pages that follow.
func TestKeptOfReadsABoundedPart(t *testing.T) {
	const rowsHeld = 2*tenant.MaxDefacingExamined + 345
	// The only rows kept: in the first part, at its very end, and in the last.
	kept := map[int64]bool{7: true, 8: true, tenant.MaxDefacingExamined: true, rowsHeld: true}
	read := 0
	list := func(after *CatalogKey, size int) ([]seriesRow, []bool, error) {
		from := int64(0)
		if after != nil {
			from = after.ID
		}
		var out []seriesRow
		var keep []bool
		for id := from + 1; id <= rowsHeld && len(out) < size; id++ {
			out, keep = append(out, seriesRow{key: CatalogKey{ID: id}}), append(keep, kept[id])
		}
		read += len(out)
		return out, keep, nil
	}
	for _, limit := range []int{1, 2, 100} {
		var got []int64
		var after *CatalogKey
		pages, empty := 0, 0
		for {
			read = 0
			items, next, err := keptOf(after, limit, list)
			if err != nil {
				t.Fatal(err)
			}
			if read > tenant.MaxDefacingExamined || len(items) > limit {
				t.Fatalf("limit %d: a page read %d rows and answered %d", limit, read, len(items))
			}
			for _, r := range items {
				got = append(got, r.key.ID)
			}
			if pages++; next == nil {
				break
			}
			if len(items) == 0 {
				empty++
			}
			if after = next; pages > 20 {
				t.Fatalf("limit %d: the list does not end", limit)
			}
		}
		if len(got) != 4 || got[0] != 7 || got[1] != 8 || got[2] != tenant.MaxDefacingExamined || got[3] != rowsHeld {
			t.Errorf("limit %d: the pages answer the rows %v", limit, got)
		}
		if empty == 0 {
			t.Errorf("limit %d: no page of a part without a row to keep was empty with a key", limit)
		}
	}
}
