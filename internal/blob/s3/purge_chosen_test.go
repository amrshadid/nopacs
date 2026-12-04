// SPDX-License-Identifier: Apache-2.0

package s3

import (
	"context"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/blob"
)

// TestPurgeChosenOverridesTheSetting guards the per-call choice a delete's
// purge passes (blob.VersionChooser): on a store that keeps versions, a
// purge chosen to remove them deletes every version and delete marker of
// the key; on one that purges versions, a purge chosen to keep them only
// hides the key and deletes none; PurgeOlderChosen follows the same choice;
// and PurgesVersions answers the store's own setting.
func TestPurgeChosenOverridesTheSetting(t *testing.T) {
	ctx := context.Background()
	const key = "data/s/a/b/1.2.3.dcm"
	t.Run("kept by the setting, removed by the choice", func(t *testing.T) {
		f := newFakeS3(t)
		deleted := versionedBucket(f, "Enabled", key, false, nil)
		s := openFake(t, f, func(c *Config) { c.KeepVersions = true })
		if s.PurgesVersions() {
			t.Fatal("a store that keeps versions says it purges them")
		}
		r, err := s.PurgeChosen(ctx, key, true)
		if err != nil || len(r) != 3 {
			t.Fatalf("PurgeChosen(versions) = %+v, %v; want the three versions removed", r, err)
		}
		for _, x := range r {
			if x.Disposition != blob.Removed {
				t.Errorf("version %s answered %s, want removed", x.Version, x.Disposition)
			}
		}
		if got := deleted(); len(got) != 3 {
			t.Fatalf("the versions deleted are %q, want v1, v2 and m1", got)
		}
		older, err := s.PurgeOlderChosen(ctx, key, true)
		if err != nil || len(older) != 2 || older[0].Disposition != blob.Removed {
			t.Fatalf("PurgeOlderChosen(versions) = %+v, %v; want the two older versions removed", older, err)
		}
	})
	t.Run("purged by the setting, kept by the choice", func(t *testing.T) {
		f := newFakeS3(t)
		deleted := versionedBucket(f, "Enabled", key, false, nil)
		s := openFake(t, f, nil)
		if !s.PurgesVersions() {
			t.Fatal("a store that purges versions says it keeps them")
		}
		if _, err := s.Put(ctx, key, strings.NewReader("bytes")); err != nil {
			t.Fatal(err)
		}
		r, err := s.PurgeChosen(ctx, key, false)
		if err != nil || len(r) != 1 || r[0].Disposition != blob.Hidden {
			t.Fatalf("PurgeChosen(keep) = %+v, %v; want hidden", r, err)
		}
		older, err := s.PurgeOlderChosen(ctx, key, false)
		if err != nil || len(older) != 1 || older[0].Disposition != blob.Hidden {
			t.Fatalf("PurgeOlderChosen(keep) = %+v, %v; want hidden", older, err)
		}
		if got := deleted(); len(got) != 0 {
			t.Fatalf("a purge chosen to keep versions deleted %q", got)
		}
	})
}
