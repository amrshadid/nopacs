// SPDX-License-Identifier: Apache-2.0

package jobmeet

import (
	"context"
	"fmt"
	"sort"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// replacedArchive is a stream over sequential UIDs in which one instance was
// replaced: its stream row carries the second revision's key, and a read of
// its first revision says it is superseded.
type replacedArchive struct {
	uids     []string
	replaced string
	key      string
}

func (a *replacedArchive) ResolveInstances(_ context.Context, refs []tenant.InstanceRef) ([]tenant.ResolvedInstance, error) {
	var out []tenant.ResolvedInstance
	for _, r := range refs {
		d, cur := tenant.ResolvedCurrent, 1
		if r.UID == a.replaced && r.Revision == 1 {
			d, cur = tenant.ResolvedSuperseded, 2
		}
		out = append(out, tenant.ResolvedInstance{Ref: r, Disposition: d, CurrentRevision: cur})
	}
	return out, nil
}

func (a *replacedArchive) JobSeriesInstances(_ context.Context, _ tenant.WorkFence, after string, limit int) ([]tenant.SeriesInstance, error) {
	var out []tenant.SeriesInstance
	for _, u := range a.uids {
		if u > after && len(out) < limit {
			in := tenant.SeriesInstance{SOPInstanceUID: u}
			if u == a.replaced {
				in.Key = a.key
			}
			out = append(out, in)
		}
	}
	return out, nil
}

func (a *replacedArchive) DeletedJobInstances(context.Context, tenant.WorkFence, string, int) ([]tenant.SeriesInstance, error) {
	return nil, nil
}

// TestMeetFindsTheReplacedRowAmongUIDsOfOneStem guards a unit that reads an
// instance replaced after its stream was read: its current row is found by
// UID however many other UIDs share its stem. Sequential UIDs put many rows
// between the UID and the UID without its last character (1.2.3.10 to
// 1.2.3.18 sort between 1.2.3.1 and 1.2.3.19), more than a bounded walk
// from there reaches; the instance was then sent as its old revision.
func TestMeetFindsTheReplacedRowAmongUIDsOfOneStem(t *testing.T) {
	var all []string
	for i := 1; i <= 300; i++ {
		all = append(all, fmt.Sprintf("1.2.3.%d", i))
	}
	sorted := append([]string(nil), all...)
	sort.Strings(sorted)
	for _, uid := range []string{"1.2.3.19", "1.2.3.100", "1.2.3.199", "1.2.3.10", "1.2.3.1", "1.2.3.300", "1.2.3.299"} {
		k, err := layout.RevisionKey(label.Path{Patient: "pat-01", Study: "stu-1", Series: "a"}, uid, 2)
		if err != nil {
			t.Fatal(err)
		}
		a := &replacedArchive{uids: sorted, replaced: uid, key: k}
		// The stream gave the row as it was before the replace: revision 1.
		old := tenant.SeriesInstance{SOPInstanceUID: uid}
		m, err := Meet(context.Background(), a, tenant.WorkFence{}, old)
		if err != nil {
			t.Fatal(err)
		}
		if m.Revision != 2 || m.Instance.Key != k || m.Deleted {
			t.Errorf("instance %s: met as revision %d (key %q, deleted %v), want revision 2 (key %q)", uid, m.Revision, m.Instance.Key, m.Deleted, k)
		}
	}
}

// TestBeforeSortsDirectlyBeforeItsUID guards the bound a refresh reads after:
// it is below the UID and no UID of digits and dots lies between.
func TestBeforeSortsDirectlyBeforeItsUID(t *testing.T) {
	for _, uid := range []string{"1.2.3.19", "1.2.3.10", "1.2.3.1", "1.2.3.0", "1.2.30", "1", "1.22222222222222222222222222222222222222222222222222222222222"} {
		b := before(uid)
		if b >= uid {
			t.Errorf("before(%q) = %q, not below it", uid, b)
		}
		for _, between := range []string{"1.2.3.18", "1.2.3.189", "1.2.3.18999", "1.2.3.1.5", "1.2.3.1", "1.2.3.100", "1.2.3.0.9"} {
			if between < uid && between > b {
				t.Errorf("%q lies between before(%q) = %q and the UID", between, uid, b)
			}
		}
	}
}
