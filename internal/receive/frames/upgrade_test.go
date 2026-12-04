// SPDX-License-Identifier: Apache-2.0

package frames

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

var (
	upT0       = time.Date(2026, 11, 18, 9, 0, 0, 123456000, time.UTC)
	profileRef = tenant.ProfileRef{Name: "research", Version: 2}
	profileSum = strings.Repeat("5a", 32)
)

// upCatalog is a catalog of series with their studies, instances and the
// profile versions, answering as the tenant port does, two to a page.
type upCatalog struct {
	mu         sync.Mutex
	seriesList []tenant.CatalogSeries
	studies    map[string]tenant.CatalogStudy
	route      tenant.ReceptionRoute
	held       map[string][]tenant.SeriesInstance
	versions   map[string][]tenant.ProfileVersion
	// onHeld, when set, is called with the series' label at each read of its
	// instances; an error it returns fails the read.
	onHeld func(series string) error
	// heldReads counts the reads of instances.
	heldReads int
	// rewrites counts the sidecars rewritten that the pass told.
	rewrites int
}

// RecordSidecarRewritten counts what the pass told of a sidecar it rewrote.
func (c *upCatalog) RecordSidecarRewritten(context.Context, string, string, tenant.SHA256, time.Time) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rewrites++
	return true, nil
}

// RecordSidecarResealed counts what the pass told of a sidecar it
// rewrote with its manifest sealed again.
func (c *upCatalog) RecordSidecarResealed(ctx context.Context, seriesUID, storage string, sidecar, _, _ tenant.SHA256,
	now time.Time) (bool, error) {
	return c.RecordSidecarRewritten(ctx, seriesUID, storage, sidecar, now)
}

// ForgetSidecar drops nothing: the series of this catalog keep no metadata
// digest.
func (c *upCatalog) ForgetSidecar(context.Context, string, string) (bool, error) { return false, nil }

func (c *upCatalog) ListSeries(_ context.Context, _ tenant.SeriesFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	start := 0
	for i, s := range c.seriesList {
		if page.Cursor != "" && s.Label == page.Cursor {
			start = i + 1
		}
	}
	end := min(start+2, len(c.seriesList))
	out := tenant.CatalogPage[tenant.CatalogSeries]{Items: c.seriesList[start:end]}
	if end < len(c.seriesList) {
		out.Next = c.seriesList[end-1].Label
	}
	return out, nil
}

func (c *upCatalog) CatalogSeries(_ context.Context, p label.Path) (tenant.CatalogSeries, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.seriesList {
		if s.Label == p.Series {
			return s, nil
		}
	}
	return tenant.CatalogSeries{}, fault.New(fault.NotFound, "no such series")
}

func (c *upCatalog) CatalogStudy(_ context.Context, patient, study string) (tenant.CatalogStudy, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := c.studies[patient+"/"+study]; ok {
		return s, nil
	}
	return tenant.CatalogStudy{}, fault.New(fault.NotFound, "no such study")
}

func (c *upCatalog) CatalogLabels(context.Context, string, []string) (tenant.CatalogLabels, error) {
	return tenant.CatalogLabels{Study: &tenant.StudyLabels{Route: c.route}}, nil
}

func (c *upCatalog) ListHeldInstances(_ context.Context, p label.Path, page master.Page) ([]tenant.SeriesInstance, string, error) {
	c.mu.Lock()
	c.heldReads++
	hook := c.onHeld
	rows := c.held[p.Series]
	c.mu.Unlock()
	if hook != nil {
		if err := hook(p.Series); err != nil {
			return nil, "", err
		}
	}
	start := 0
	for i, r := range rows {
		if page.Cursor != "" && r.SOPInstanceUID == page.Cursor {
			start = i + 1
		}
	}
	end := min(start+2, len(rows))
	next := ""
	if end < len(rows) {
		next = rows[end-1].SOPInstanceUID
	}
	return rows[start:end], next, nil
}

func (c *upCatalog) ListProfileVersions(_ context.Context, name string, _ master.Page) ([]tenant.ProfileVersion, string, error) {
	vs, ok := c.versions[name]
	if !ok {
		return nil, "", fault.New(fault.NotFound, "no such profile")
	}
	return vs, "", nil
}

// upArchive is an archive of n series of three instances each in one
// study: a version 2 sidecar on the storage for each, and the catalog's
// series and rows. The second instance of every series was de-identified under
// profileRef, with a received checksum of its own.
type upArchive struct {
	*archive
	cat *upCatalog
}

// seriesLabel names the i-th series.
func seriesLabel(i int) string { return fmt.Sprintf("ser-%02d", i) }

func newUpArchive(t *testing.T, n int) *upArchive {
	t.Helper()
	u := &upArchive{archive: newArchive(t), cat: &upCatalog{
		studies:  map[string]tenant.CatalogStudy{"SUB/SES": {PatientLabel: "SUB", Label: "SES", StudyUID: "1.2.3", StudyDate: "20240131", Receiver: "scanner-a"}},
		route:    tenant.ReceptionRoute{Route: "trial", Profile: profileRef},
		held:     map[string][]tenant.SeriesInstance{},
		versions: map[string][]tenant.ProfileVersion{"research": {{Name: "research", Version: 2, Checksum: profileSum}, {Name: "research", Version: 1, Checksum: strings.Repeat("11", 32)}}},
	}}
	for i := 1; i <= n; i++ {
		u.addSeries(i)
	}
	return u
}

// sum returns a checksum made of b.
func sum(b byte) tenant.SHA256 {
	var s tenant.SHA256
	for i := range s {
		s[i] = b
	}
	return s
}

// addSeries writes the i-th series' version 2 sidecar and lists the series.
func (u *upArchive) addSeries(i int) {
	u.t.Helper()
	path := label.Path{Patient: "SUB", Study: "SES", Series: seriesLabel(i)}
	created := upT0.Add(time.Duration(i) * time.Hour)
	u.cat.seriesList = append(u.cat.seriesList, tenant.CatalogSeries{PatientLabel: "SUB", StudyLabel: "SES", Label: path.Series, SeriesUID: fmt.Sprintf("1.2.3.%d", i),
		Storage: "main", Receiver: receiverOf(i), Created: created, Updated: created.Add(time.Minute),
		Values: tenant.SeriesValues{Modality: "CT", SeriesNumber: seriesNumber(i), HasSeriesNumber: true}})
	var b bytes.Buffer
	w := sidecar.NewWriter(&b)
	var rows []tenant.SeriesInstance
	for j := 1; j <= 3; j++ {
		uid := fmt.Sprintf("1.2.3.%d.%d", i, j)
		key, err := layout.InstanceKey(path, uid)
		if err != nil {
			u.t.Fatal(err)
		}
		row := tenant.SeriesInstance{SOPInstanceUID: uid, ReceptionID: fmt.Sprintf("rcp-%d", i), Storage: "main", Key: key, Size: 1000,
			SHA256: sum(byte(j)), Held: created.Add(time.Duration(j) * time.Second)}
		line := sidecar.Instance{SOPInstanceUID: uid, Key: key, Size: 1000, SHA256: sum(byte(j)).String(), TransferSyntax: "1.2.840.10008.1.2.1", DatasetOmitted: true}
		if j == 2 {
			row.ArchivedSHA256, row.Profile = sum(0xAA), profileRef
			line.SHA256, line.Profile = row.ArchivedSHA256.String(), profileRef.String()
		}
		rows = append(rows, row)
		if err := w.Add(line); err != nil {
			u.t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		u.t.Fatal(err)
	}
	u.put(path, b.Bytes())
	u.cat.held[path.Series] = rows
}

// receiverOf is the receiver the catalog holds for the i-th series: none for
// the fourth, as for a series archived before the catalog kept its receiver.
func receiverOf(i int) string {
	if i == 4 {
		return ""
	}
	return "scanner-b"
}

// seriesNumber is the series number the catalog holds for the i-th series: i,
// which the tests keep small.
func seriesNumber(i int) int32 {
	if i < 0 || i > math.MaxInt32 {
		panic("a series' index is a series number")
	}
	return int32(i)
}

// put writes the series' sidecar.
func (u *upArchive) put(path label.Path, b []byte) {
	u.t.Helper()
	key, _ := layout.MetadataKey(path)
	if _, err := u.store.Store.Put(u.ctx, key, bytes.NewReader(b)); err != nil {
		u.t.Fatal(err)
	}
}

// sidecarBytes returns the series' sidecar.
func (u *upArchive) sidecarBytes(i int) []byte {
	u.t.Helper()
	b, _, _ := u.sidecarOf(label.Path{Patient: "SUB", Study: "SES", Series: seriesLabel(i)})
	return b
}

// config returns the pass's configuration over the archive.
func (u *upArchive) config() UpgradeConfig {
	return UpgradeConfig{
		Catalog:     u.cat,
		OpenStorage: func(context.Context, string) (blob.Store, error) { return u.store, nil },
		Lock:        u.locks.lock,
		Clock:       u.clock,
	}
}

// wantV3 checks that the i-th series' sidecar is what the pass writes from
// the catalog: the header, and each line with the catalog's reception,
// time, received checksum and profile checksum, nothing the catalog does not
// know.
func (u *upArchive) wantV3(i int) {
	u.t.Helper()
	path := label.Path{Patient: "SUB", Study: "SES", Series: seriesLabel(i)}
	b, version, _ := u.sidecarOf(path)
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
	created := upT0.Add(time.Duration(i) * time.Hour)
	number := seriesNumber(i)
	wantHead := sidecar.SeriesHeader{StudyUID: "1.2.3", SeriesUID: fmt.Sprintf("1.2.3.%d", i), StudyReceiver: "scanner-a", Receiver: receiverOf(i),
		Route:  &sidecar.Route{Name: "trial", Profile: profileRef.String()},
		Values: sidecar.Values{StudyDate: "20240131", Modality: "CT", SeriesNumber: &number}, Created: created, Updated: created.Add(time.Minute)}
	if version != sidecar.Version || !reflect.DeepEqual(rd.Series(), &wantHead) || len(lines) != 3 {
		u.t.Fatalf("series %d: version %d header %+v (want %+v), %d lines", i, version, rd.Series(), wantHead, len(lines))
	}
	for j, in := range lines {
		want := sidecar.Instance{SOPInstanceUID: in.SOPInstanceUID, Key: in.Key, Size: 1000, SHA256: sum(byte(j + 1)).String(), TransferSyntax: "1.2.840.10008.1.2.1",
			DatasetOmitted: true, Reception: fmt.Sprintf("rcp-%d", i), HeldAt: created.Add(time.Duration(j+1) * time.Second), ReceivedSyntax: "1.2.840.10008.1.2.1"}
		if j == 1 {
			want.SHA256, want.ReceivedSHA256, want.Profile, want.ProfileSHA256 = sum(0xAA).String(), sum(2).String(), profileRef.String(), profileSum
			want.ReceivedSyntax = ""
		}
		if !reflect.DeepEqual(in, want) {
			u.t.Errorf("series %d line %d is\n%+v\nwant\n%+v", i, j, in, want)
		}
	}
}

// TestUpgradeRewritesFromTheCatalog guards the rewrite: every series'
// version 2 sidecar becomes version 3 with the header and each line's values
// from the catalog (the reception, the time held, the received checksum of
// a de-identified instance, its profile version's checksum, the syntax of
// one archived as received), each replaced once and under the series' lock,
// and a pass run again reads only the first bytes of each and writes
// nothing.
func TestUpgradeRewritesFromTheCatalog(t *testing.T) {
	u := newUpArchive(t, 5)
	rep, err := Upgrade(u.ctx, u.config())
	if err != nil || rep.SeriesDone != 5 || rep.InstancesDone != 15 || rep.SeriesChecked != 5 || rep.SeriesLeft != 0 || rep.SeriesWaiting != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	for i := 1; i <= 5; i++ {
		u.wantV3(i)
	}
	if u.store.unlocked != 0 {
		t.Errorf("%d sidecars were written without the series' lock", u.store.unlocked)
	}
	for key, n := range u.store.puts {
		if strings.HasPrefix(key, layout.MetaRoot) && n != 1 {
			t.Errorf("%s was put %d times", key, n)
		}
	}
	puts := map[string]int{}
	for k, v := range u.store.puts {
		puts[k] = v
	}
	before := u.sidecarBytes(3)
	u.store.reads = map[string][]int64{}
	rep, err = Upgrade(u.ctx, u.config())
	if err != nil || rep.SeriesDone != 0 || rep.SeriesChecked != 5 {
		t.Fatalf("second pass: %+v %v", rep, err)
	}
	if !reflect.DeepEqual(u.store.puts, puts) || !bytes.Equal(before, u.sidecarBytes(3)) {
		t.Error("a second pass wrote")
	}
	for key, reads := range u.store.reads {
		if len(reads) != 1 || reads[0] != int64(sidecar.HeadLength) {
			t.Errorf("%s was read %v, want one read of the first %d bytes", key, reads, sidecar.HeadLength)
		}
	}
	if len(u.store.reads) != 5 {
		t.Errorf("%d objects were read, want the 5 sidecars' first bytes", len(u.store.reads))
	}
	if u.cat.heldReads != 5*2 {
		t.Errorf("the catalog's rows were read %d times, want two pages a series once", u.cat.heldReads)
	}
}

// TestUpgradeResumesAfterAnInterruption guards the pass's restart: a pass
// cut off by its context in the middle of a series leaves the series before it
// rewritten and the rest as they were, a pass run again does the rest and
// does not rewrite the series done, and a put cut off midway leaves the
// sidecar it was replacing whole.
func TestUpgradeResumesAfterAnInterruption(t *testing.T) {
	u := newUpArchive(t, 5)
	original := map[int][]byte{}
	for i := 1; i <= 5; i++ {
		original[i] = u.sidecarBytes(i)
	}

	ctx, cancel := context.WithCancel(u.ctx)
	u.cat.onHeld = func(series string) error {
		if series == seriesLabel(3) {
			cancel()
		}
		return nil
	}
	rep, err := Upgrade(ctx, u.config())
	if err == nil || rep.SeriesDone != 2 {
		t.Fatalf("cut off: %+v %v", rep, err)
	}
	u.wantV3(1)
	u.wantV3(2)
	for i := 3; i <= 5; i++ {
		if !bytes.Equal(u.sidecarBytes(i), original[i]) {
			t.Errorf("series %d changed though the pass was cut off before it", i)
		}
	}

	// A put cut off midway on the fourth series' sidecar.
	u.cat.onHeld = nil
	fourth, _ := layout.MetadataKey(label.Path{Patient: "SUB", Study: "SES", Series: seriesLabel(4)})
	failing := true
	u.store.failPut = func(key string) bool { return failing && key == fourth }
	rep, err = Upgrade(u.ctx, u.config())
	if err == nil || rep.SeriesDone != 1 {
		t.Fatalf("put cut off: %+v %v", rep, err)
	}
	u.wantV3(3)
	if !bytes.Equal(u.sidecarBytes(4), original[4]) || !bytes.Equal(u.sidecarBytes(5), original[5]) {
		t.Error("a sidecar whose replacement was cut off is not as it was")
	}

	failing = false
	puts := map[string]int{}
	for k, v := range u.store.puts {
		puts[k] = v
	}
	rep, err = Upgrade(u.ctx, u.config())
	if err != nil || rep.SeriesDone != 2 || rep.InstancesDone != 6 {
		t.Fatalf("resumed: %+v %v", rep, err)
	}
	for i := 1; i <= 5; i++ {
		u.wantV3(i)
	}
	for _, i := range []int{1, 2, 3} {
		key, _ := layout.MetadataKey(label.Path{Patient: "SUB", Study: "SES", Series: seriesLabel(i)})
		if u.store.puts[key] != puts[key] {
			t.Errorf("series %d, done before, was rewritten again", i)
		}
	}
}

// TestUpgradeLeavesWhatTheCatalogDisagreesWith guards that a series whose
// sidecar and rows are not the same instances with the same bytes is left as
// it is and counted, with the rest of the pass going on: a line with no row,
// a row with no line, another checksum, another profile version.
func TestUpgradeLeavesWhatTheCatalogDisagreesWith(t *testing.T) {
	u := newUpArchive(t, 6)
	u.cat.held[seriesLabel(1)] = u.cat.held[seriesLabel(1)][:2]
	extra := u.cat.held[seriesLabel(2)][2]
	extra.SOPInstanceUID = "1.2.3.2.9"
	u.cat.held[seriesLabel(2)] = append(append([]tenant.SeriesInstance{}, u.cat.held[seriesLabel(2)]...), extra)
	u.cat.held[seriesLabel(3)] = append([]tenant.SeriesInstance{}, u.cat.held[seriesLabel(3)]...)
	u.cat.held[seriesLabel(3)][0].SHA256, u.cat.held[seriesLabel(3)][0].ArchivedSHA256 = sum(0xEE), tenant.SHA256{}
	u.cat.held[seriesLabel(4)] = append([]tenant.SeriesInstance{}, u.cat.held[seriesLabel(4)]...)
	u.cat.held[seriesLabel(4)][1].Profile = tenant.ProfileRef{Name: "research", Version: 1}
	original := map[int][]byte{}
	for i := 1; i <= 6; i++ {
		original[i] = u.sidecarBytes(i)
	}
	rep, err := Upgrade(u.ctx, u.config())
	if err != nil || rep.SeriesDone != 2 || rep.SeriesLeft != 4 {
		t.Fatalf("%+v %v", rep, err)
	}
	for _, i := range []int{1, 2, 3, 4} {
		if !bytes.Equal(u.sidecarBytes(i), original[i]) {
			t.Errorf("series %d, which the catalog disagrees with, was changed", i)
		}
	}
	u.wantV3(5)
	u.wantV3(6)
}

// TestUpgradeWaitsForFrameTables guards that a sidecar that still has no
// frame tables (version 1) is left to the pass that gives them, counted, and
// not rewritten without them.
func TestUpgradeWaitsForFrameTables(t *testing.T) {
	u := newUpArchive(t, 2)
	path := label.Path{Patient: "SUB", Study: "SES", Series: seriesLabel(1)}
	old := []byte(`{"version":1,"instances":[` + "\n" + `{"sop_instance_uid":"1.2.3.1.1","key":"` + u.cat.held[seriesLabel(1)][0].Key + `","size":1000,"sha256":"` +
		sum(1).String() + `","pixel_data":null,"dataset":null,"dataset_omitted":true}` + "\n" + `]}` + "\n")
	u.put(path, old)
	rep, err := Upgrade(u.ctx, u.config())
	if err != nil || rep.SeriesWaiting != 1 || rep.SeriesDone != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	if !bytes.Equal(u.sidecarBytes(1), old) {
		t.Error("a sidecar of version 1 was rewritten")
	}
}

// TestUpgradeStopsOnAFailureToRead guards that a catalog or a storage that
// does not answer stops the pass with its error and leaves the sidecar as
// it was, for the next pass: it is not taken for a disagreement.
func TestUpgradeStopsOnAFailureToRead(t *testing.T) {
	u := newUpArchive(t, 3)
	before := u.sidecarBytes(2)
	boom := errors.New("the database is gone")
	u.cat.onHeld = func(series string) error {
		if series == seriesLabel(2) {
			return boom
		}
		return nil
	}
	rep, err := Upgrade(u.ctx, u.config())
	if err == nil || fault.KindOf(err) != fault.Unavailable || rep.SeriesDone != 1 || rep.SeriesLeft != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	if !bytes.Equal(u.sidecarBytes(2), before) {
		t.Error("the sidecar changed")
	}
	u.cat.onHeld = nil
	u.store.failRead = func(key string) error {
		if strings.Contains(key, seriesLabel(3)) && strings.HasSuffix(key, layout.MetadataName) {
			return errors.New("the storage is gone")
		}
		return nil
	}
	rep, err = Upgrade(u.ctx, u.config())
	if err == nil || fault.KindOf(err) != fault.Unavailable || rep.SeriesDone != 1 {
		t.Fatalf("a storage that does not answer: %+v %v", rep, err)
	}
}

// TestUpgradeLeavesAProfileVersionTheCatalogLacks guards that a line whose
// profile version the catalog no longer lists is written without that
// version's checksum rather than refused, and that the profile's versions
// are read once for all the series that name it.
func TestUpgradeLeavesAProfileVersionTheCatalogLacks(t *testing.T) {
	u := newUpArchive(t, 3)
	u.cat.versions = map[string][]tenant.ProfileVersion{}
	rep, err := Upgrade(u.ctx, u.config())
	if err != nil || rep.SeriesDone != 3 {
		t.Fatalf("%+v %v", rep, err)
	}
	b, _, lines := u.sidecarOf(label.Path{Patient: "SUB", Study: "SES", Series: seriesLabel(2)})
	if lines[1].Profile != profileRef.String() || lines[1].ProfileSHA256 != "" || !bytes.Contains(b, []byte(`"profile":"research@2"`)) {
		t.Errorf("line %+v", lines[1])
	}
}
