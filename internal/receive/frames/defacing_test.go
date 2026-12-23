// SPDX-License-Identifier: Apache-2.0

package frames

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// defCatalog is upCatalog with the defacing records the tenant port keeps,
// by Series Instance UID.
type defCatalog struct {
	*upCatalog
	records map[string]tenant.SeriesDefacing
	// onRecord, when set, is called with the Series Instance UID at each
	// read of one series' record.
	onRecord func(seriesUID string)
}

// SeriesDefacing answers the series' record, nil for none.
func (c *defCatalog) SeriesDefacing(_ context.Context, seriesUID string) (*tenant.SeriesDefacing, error) {
	if c.onRecord != nil {
		c.onRecord(seriesUID)
	}
	d, ok := c.records[seriesUID]
	if !ok {
		return nil, nil
	}
	return &d, nil
}

// SeriesDefacings answers the records of the series named that have one.
func (c *defCatalog) SeriesDefacings(_ context.Context, seriesUIDs []string) (map[string]tenant.SeriesDefacing, error) {
	out := map[string]tenant.SeriesDefacing{}
	for _, uid := range seriesUIDs {
		if d, ok := c.records[uid]; ok {
			out[uid] = d
		}
	}
	return out, nil
}

// defacedRecord is the record of a series defaced.
var defacedRecord = tenant.SeriesDefacing{Defaced: true, Method: "template", HeadOverlap: 0.9, MaskInView: 0.4, VoxelsChanged: 4096}

// headerAndLines reads the i-th series' sidecar back: its version, header
// and lines.
func (u *upArchive) headerAndLines(i int) (int, *sidecar.SeriesHeader, []sidecar.Instance) {
	u.t.Helper()
	b := u.sidecarBytes(i)
	rd := sidecar.NewReader(bytes.NewReader(b))
	var lines []sidecar.Instance
	for {
		in, _, err := rd.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			u.t.Fatalf("series %d: %v", i, err)
		}
		lines = append(lines, in)
	}
	return rd.Version(), rd.Series(), lines
}

// olderV3 is an archive of n series whose sidecars are of version 3 with
// headers that hold no defacing record, as the archive step wrote them
// before headers held one, and whose catalog keeps a record for the series
// in defaced.
func olderV3(t *testing.T, n int, defaced ...int) (*upArchive, *defCatalog) {
	t.Helper()
	u := newUpArchive(t, n)
	if rep, err := Upgrade(u.ctx, u.config()); err != nil || int(rep.SeriesDone) != n {
		t.Fatalf("the sidecars made version 3: %+v %v", rep, err)
	}
	cat := &defCatalog{upCatalog: u.cat, records: map[string]tenant.SeriesDefacing{}}
	for _, i := range defaced {
		cat.records[fmt.Sprintf("1.2.3.%d", i)] = defacedRecord
	}
	return u, cat
}

// defacingConfig is the pass's configuration over the archive, with the
// catalog that keeps the records.
func (u *upArchive) defacingConfig(cat *defCatalog) UpgradeConfig {
	cfg := u.config()
	cfg.Catalog = cat
	return cfg
}

// TestFillDefacingWritesTheRecordIntoOlderHeaders guards the pass that keeps
// a series' defacing for a rebuild: a version 3 header written before
// headers held the record is given the catalog's, its lines kept as they
// were, under the series' lock; a series with no record is not read past
// the catalog's answer, and a pass run again writes nothing.
func TestFillDefacingWritesTheRecordIntoOlderHeaders(t *testing.T) {
	u, cat := olderV3(t, 5, 2, 4)
	before := map[int][]sidecar.Instance{}
	heads := map[int]sidecar.SeriesHeader{}
	for i := 1; i <= 5; i++ {
		_, h, lines := u.headerAndLines(i)
		if h.Defacing != nil {
			t.Fatalf("series %d holds a defacing record before the pass", i)
		}
		before[i], heads[i] = lines, *h
	}
	untouched := map[int][]byte{1: u.sidecarBytes(1), 3: u.sidecarBytes(3), 5: u.sidecarBytes(5)}
	u.store.reads = map[string][]int64{}
	rep, err := FillDefacing(u.ctx, u.defacingConfig(cat))
	if err != nil || rep.SeriesDone != 2 || rep.SeriesChecked != 2 || rep.InstancesDone != 6 || rep.SeriesLeft != 0 || rep.SeriesWaiting != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	for _, i := range []int{2, 4} {
		version, h, lines := u.headerAndLines(i)
		want := heads[i]
		want.Defacing = sidecar.DefacingOf(&defacedRecord)
		if version != sidecar.Version || !reflect.DeepEqual(*h, want) {
			t.Errorf("series %d: version %d header %+v, want %+v", i, version, *h, want)
		}
		if !reflect.DeepEqual(lines, before[i]) {
			t.Errorf("series %d: the lines changed", i)
		}
	}
	for i, b := range untouched {
		if !bytes.Equal(u.sidecarBytes(i), b) {
			t.Errorf("series %d, with no record, was rewritten", i)
		}
		key, _ := layout.MetadataKey(label.Path{Patient: "SUB", Study: "SES", Series: seriesLabel(i)})
		if len(u.store.reads[key]) != 0 {
			t.Errorf("series %d, with no record, had its metadata read %v", i, u.store.reads[key])
		}
	}
	if u.store.unlocked != 0 {
		t.Errorf("%d sidecars were written without the series' lock", u.store.unlocked)
	}
	puts := map[string]int{}
	for k, v := range u.store.puts {
		puts[k] = v
	}
	rep, err = FillDefacing(u.ctx, u.defacingConfig(cat))
	if err != nil || rep.SeriesDone != 0 || rep.SeriesChecked != 2 {
		t.Fatalf("second pass: %+v %v", rep, err)
	}
	if !reflect.DeepEqual(u.store.puts, puts) {
		t.Error("a second pass wrote")
	}
}

// TestFillDefacingResumesAndWaits guards the pass's restart and its order
// after the rewrite to version 3: a pass cut off by its context leaves the
// series before it given their record and the rest as they were, and a pass
// run again does only the rest; a series whose sidecar is still of version
// 2 is counted waiting and left to the rewrite, which writes the whole
// header.
func TestFillDefacingResumesAndWaits(t *testing.T) {
	u, cat := olderV3(t, 4, 1, 3, 4)
	// The fourth series' sidecar is of version 2 again, as one the rewrite
	// left.
	u.addSeries(4)
	u.cat.seriesList = u.cat.seriesList[:4]
	third := u.sidecarBytes(3)
	ctx, cancel := context.WithCancel(u.ctx)
	cat.onRecord = func(seriesUID string) {
		if seriesUID == "1.2.3.3" {
			cancel()
		}
	}
	rep, err := FillDefacing(ctx, u.defacingConfig(cat))
	if err == nil || rep.SeriesDone != 1 {
		t.Fatalf("cut off: %+v %v", rep, err)
	}
	if _, h, _ := u.headerAndLines(1); h.Defacing == nil {
		t.Error("the series done before the cut has no record")
	}
	if !bytes.Equal(u.sidecarBytes(3), third) {
		t.Error("the series cut off was changed")
	}
	cat.onRecord = nil
	first, _ := layout.MetadataKey(label.Path{Patient: "SUB", Study: "SES", Series: seriesLabel(1)})
	putsFirst := u.store.puts[first]
	rep, err = FillDefacing(u.ctx, u.defacingConfig(cat))
	if err != nil || rep.SeriesDone != 1 || rep.SeriesWaiting != 1 || rep.SeriesLeft != 0 {
		t.Fatalf("resumed: %+v %v", rep, err)
	}
	if _, h, _ := u.headerAndLines(3); h.Defacing == nil {
		t.Error("the series cut off has no record after the pass resumed")
	}
	if u.store.puts[first] != putsFirst {
		t.Error("the series done before the cut was rewritten again")
	}
	if version, _, _ := u.headerAndLines(4); version != sidecar.VersionFrames {
		t.Errorf("the series of version 2 was rewritten to version %d by the defacing pass", version)
	}
}
