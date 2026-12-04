// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// perFrameFile returns MR_small.dcm with a Per-frame Functional Groups
// Sequence (5200,9230, PS3.3 C.7.6.16) of n items, as an enhanced
// multi-frame object of n frames holds it: each a Frame Content Sequence
// (0020,9111) holding a Frame Acquisition DateTime (0018,9074), and an Image
// Comments (0020,4000) of 200 bytes, about 250 bytes an item in the file.
func perFrameFile(t *testing.T, n int) []byte {
	t.Helper()
	return rewrite(t, corpus(t, "MR_small.dcm"), "", func(ds *dataset.Dataset) {
		add := func(d *dataset.Dataset, tg tag.Tag, vr string, v string) {
			if err := d.Add(dataelem.NewDataElement(tg, dataelem.VR(vr), []byte(v))); err != nil {
				t.Fatal(err)
			}
		}
		groups := sequence.New()
		for i := range n {
			content := dataset.NewDataset()
			add(content, tag.New(0x0018, 0x9074), "DT", fmt.Sprintf("2026010112%04d", i%10000))
			frame := sequence.New()
			if err := frame.Append(content); err != nil {
				t.Fatal(err)
			}
			item := dataset.NewDataset()
			if err := item.AddSequence(tag.New(0x0020, 0x9111), frame); err != nil {
				t.Fatal(err)
			}
			add(item, tag.New(0x0020, 0x4000), "LT", strings.Repeat("a", 200))
			if err := groups.Append(item); err != nil {
				t.Fatal(err)
			}
		}
		if err := ds.AddSequence(tag.New(0x5200, 0x9230), groups); err != nil {
			t.Fatal(err)
		}
	})
}

// TestAHeaderPastTheBoundWhoseOutlineFitsIsArchived guards the outline
// read at reception: a file of 20,000 per-frame items (5 MB of header)
// received within a header bound of 1 MiB is archived as received, its
// series' line holding the frame table and no data set, where it was held
// as header_too_large; at a receiver that de-identifies, and at one that
// routes, which read the whole data set, the same file is held as
// header_too_large with the bound in its details and its bytes kept.
func TestAHeaderPastTheBoundWhoseOutlineFitsIsArchived(t *testing.T) {
	file := perFrameFile(t, 20000)
	limit := func(context.Context) (int64, error) { return 1 << 20, nil }
	t.Run("as received", func(t *testing.T) {
		e := newEnv(t, envOptions{headerLimit: limit})
		e.sendBytes(file, Received)
		rs := e.settle(1)
		if !done(rs[0]) || rs[0].Counts.FilesArchived != 1 || len(e.held()) != 0 {
			t.Fatalf("reception %s, %d archived, held %+v", rs[0].State, rs[0].Counts.FilesArchived, e.held())
		}
		_, lines := sidecarOf(t, e, seriesPaths(t, e, rs)[0])
		if len(lines) != 1 || !lines[0].DatasetOmitted || lines[0].PixelData == nil || len(lines[0].Frames) != 1 {
			t.Fatalf("line %+v, want one with its pixel data and frame and its data set omitted", lines)
		}
	})
	for name, opts := range map[string]envOptions{
		"de-identifying": {headerLimit: limit, deid: &deidOptions{}},
		"routing": {headerLimit: limit, routing: &tenant.RuleSet{Archive: []tenant.ArchiveRule{
			{Name: "mr", Storage: "lab-a", When: `Modality == "MR"`},
		}}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, opts)
			e.sendBytes(file, Received)
			e.waitFor("the hold", time.Second, func() bool { return len(e.held()) == 1 && e.p.batch.idle() })
			q := e.held()[0]
			if q.Reason != tenant.QuarantineHeaderTooLarge || !q.ContentKept || q.Details["limit"] != "1048576" {
				t.Fatalf("held %+v, want header_too_large with its bytes kept and the limit", q)
			}
		})
	}
}
