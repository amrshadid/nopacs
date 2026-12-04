// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRecordCarriesIDs guards that a correction's record names the stable
// ids its row recorded, and the id of the patient it goes to, so a restore
// that rebuilds the correction from the record alone has the ids its later
// events name; and that a correction with none writes none.
func TestRecordCarriesIDs(t *testing.T) {
	c := tenant.Correction{ID: "01jd5x7k2m3n4p5q6r7s8t9v0w", Kind: record.KindMove, State: record.StatePrepared, Level: record.LevelStudy,
		Created: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), ToID: "pat_zyxwvutsrqponmlk",
		TargetIDs: tenant.CatalogIDs{Patient: "pat_abcdefghijklmnop", Study: "stu_abcdefghijklmnop"}}
	r := recordOf(c, nil, "")
	if r.TargetIDs == nil || r.TargetIDs.Patient != c.TargetIDs.Patient || r.TargetIDs.Study != c.TargetIDs.Study ||
		r.TargetIDs.Series != "" || r.ToID != c.ToID {
		t.Fatalf("the record holds %+v and %q; want the row's %+v and %q", r.TargetIDs, r.ToID, c.TargetIDs, c.ToID)
	}
	c.TargetIDs, c.ToID = tenant.CatalogIDs{}, ""
	if r := recordOf(c, nil, ""); r.TargetIDs != nil || r.ToID != "" {
		t.Fatalf("a correction with no ids wrote %+v and %q", r.TargetIDs, r.ToID)
	}
}
