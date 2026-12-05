// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob/dir"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRelabeledMetadataKeepsARunOnlyOfItsLabel guards the run a series'
// metadata records through a relabel of the series, as its catalog row
// keeps it: a new label its run's base still makes keeps the run, one it
// does not drops it, and a relabel above the series keeps it, so a catalog
// rebuilt from the storage answers the run the catalog does.
func TestRelabeledMetadataKeepsARunOnlyOfItsLabel(t *testing.T) {
	ctx := context.Background()
	st, err := dir.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	from := label.Path{Patient: "pat-r", Study: "stu-r", Series: "ser_02"}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	h := sidecar.SeriesHeader{StudyUID: "2.25.1.1", SeriesUID: "2.25.2.1", Values: sidecar.Values{Modality: "MR"}, Created: at, Updated: at,
		Visit: 1, Run: sidecar.RunOf(tenant.SeriesRun{Base: "ser_{@run}", Number: 2})}
	uid := "2.25.3.1"
	key, err := layout.InstanceKey(from, uid)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	w := sidecar.NewWriterV3(&buf, h)
	if err := w.Add(sidecar.Instance{SOPInstanceUID: uid, Key: key, Size: 10, SHA256: strings.Repeat("ab", 32), Reception: "rc-1", HeldAt: at,
		Dataset: json.RawMessage(`{"00080018":{"vr":"UI","Value":["` + uid + `"]}}`)}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	sk, _ := layout.MetadataKey(from)
	if _, err := st.Put(ctx, sk, bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		to   label.Path
		want *sidecar.Run
	}{
		{label.Path{Patient: "pat-r", Study: "stu-r", Series: "ser_2"}, h.Run},
		{label.Path{Patient: "pat-r", Study: "stu-r", Series: "localizer"}, nil},
		{label.Path{Patient: "pat-s", Study: "stu-r", Series: "ser_02"}, h.Run},
	} {
		if _, _, _, err := copyMetadata(ctx, st, from, c.to, "", func(tenant.SHA256) error { return nil }); err != nil {
			t.Fatalf("%s: %v", c.to, err)
		}
		nk, _ := layout.MetadataKey(c.to)
		rc, err := st.Read(ctx, nk, 0, -1)
		if err != nil {
			t.Fatal(err)
		}
		rd := sidecar.NewReader(rc)
		if _, _, err := rd.Next(); err != nil {
			t.Fatal(err)
		}
		_ = rc.Close()
		got := rd.Series()
		if got == nil {
			t.Fatalf("%s: the copy has no header", c.to)
		}
		if (got.Run == nil) != (c.want == nil) || (got.Run != nil && *got.Run != *c.want) {
			t.Errorf("relabeled to %s the metadata records run %+v, want %+v", c.to, got.Run, c.want)
		}
	}
}
