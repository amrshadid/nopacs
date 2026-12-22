// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// headFiles renders the head series s lays out, and the structure sets
// given, as Part 10 files' bytes, slices first in slice order.
func headFiles(t *testing.T, s testkit.HeadSpec, extra ...*dataset.Dataset) [][]byte {
	t.Helper()
	series, err := testkit.HeadSeries(s)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	for _, ds := range append(series, extra...) {
		out = append(out, datasetBytes(t, ds))
	}
	return out
}

// datasetBytes writes ds as a Part 10 file and returns its bytes.
func datasetBytes(t *testing.T, ds *dataset.Dataset) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file.dcm")
	if err := testkit.WriteDataset(path, ds); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// sendAll sends each file to the env's receiver.
func (e *env) sendAll(files [][]byte) {
	e.t.Helper()
	for _, b := range files {
		e.sendBytes(b, Received)
	}
}

// archivedFile is a file the archive holds, read whole: its data set, its
// content and its bytes.
type archivedFile struct {
	ds  *dataset.Dataset
	c   *header.Content
	raw []byte
}

// archivedFiles reads every instance file the env's main storage holds, by
// SOP Instance UID.
func (e *env) archivedFiles() map[string]archivedFile {
	e.t.Helper()
	out := map[string]archivedFile{}
	for _, key := range e.dataKeys("main") {
		if !strings.HasSuffix(key, ".dcm") {
			continue
		}
		rc, err := e.storage.Read(e.ctx, key, 0, -1)
		if err != nil {
			e.t.Fatal(err)
		}
		var buf bytes.Buffer
		_, err = buf.ReadFrom(rc)
		_ = rc.Close()
		if err != nil {
			e.t.Fatal(err)
		}
		c, err := header.Whole(bytes.NewReader(buf.Bytes()), int64(buf.Len()), 1<<30)
		if err != nil {
			e.t.Fatalf("%s: %v", key, err)
		}
		ds := c.Dataset()
		out[dsUID(ds, dsSOPInstanceUID)] = archivedFile{ds: ds, c: c, raw: buf.Bytes()}
	}
	return out
}

// onlySeries returns the one series the env's catalog holds.
func (e *env) onlySeries() tenant.CatalogSeries {
	e.t.Helper()
	page, err := e.store.ListSeries(e.ctx, tenant.SeriesFilter{}, master.Page{Limit: 10})
	if err != nil {
		e.t.Fatal(err)
	}
	if len(page.Items) != 1 {
		e.t.Fatalf("the catalog holds %d series, want 1", len(page.Items))
	}
	return page.Items[0]
}

// textOf returns the text of the element at t in ds, "" when absent.
func textOf(ds *dataset.Dataset, t tag.Tag) string {
	return strings.TrimRight(string(ds.GetValue(t)), "\x00 ")
}

// tagDeidMethodText is De-identification Method (0012,0063).
var tagDeidMethodText = tag.New(0x0012, 0x0063)

// TestDefaceOnRemovesTheFaceOfAHeadSeries guards the reception of a head MR
// under deface on at a receiver that archives as received: the series is
// archived with its face voxels set to the background and no voxel of the
// brain changed, and the catalog keeps the series' defacing with its
// measures. No file names a De-identification Method, since none was
// de-identified (PS3.15 E.1.1): the series' record alone says it was
// defaced. Without defaceSeries the files are archived as received and no
// record is kept; with the method written into them, each file would claim a
// record of de-identification it does not have.
func TestDefaceOnRemovesTheFaceOfAHeadSeries(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceOn})
	spec := testkit.DefaultHead()
	files := headFiles(t, spec)
	e.sendAll(files)
	if r := e.settle(1); !done(r[0]) {
		t.Fatalf("the reception ended %s", r[0].State)
	}
	if held := e.held(); len(held) != 0 {
		t.Fatalf("%d files held: %v", len(held), held[0].Details)
	}
	got, err := e.store.SeriesDefacing(e.ctx, spec.SeriesUID)
	if err != nil || got == nil {
		t.Fatalf("the series' defacing: %v, %v", got, err)
	}
	if !got.Defaced || got.Reason != "" || got.VoxelsChanged == 0 || got.HeadOverlap < 0.8 || !strings.Contains(got.Method, "defacing") {
		t.Fatalf("the series' defacing is %+v", *got)
	}
	archived := e.archivedFiles()
	if len(archived) != spec.Slices {
		t.Fatalf("%d files archived, want %d", len(archived), spec.Slices)
	}
	var faceVoxels, faceKept, brainVoxels int
	for k, b := range files {
		c, err := header.Whole(bytes.NewReader(b), int64(len(b)), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		uid := dsUID(c.Dataset(), dsSOPInstanceUID)
		a, ok := archived[uid]
		if !ok {
			t.Fatalf("slice %d is not archived", k)
		}
		if m := textOf(a.ds, tagDeidMethodText); m != "" {
			t.Fatalf("slice %d, archived with its identifiers, names De-identification Method %q", k, m)
		}
		if _, ok := a.ds.Get(tag.New(0x0012, 0x0064)); ok {
			t.Fatalf("slice %d, archived with its identifiers, holds a De-identification Method Code Sequence", k)
		}
		before, after := c.PixelValue(), a.c.PixelValue()
		if len(before) != len(after) {
			t.Fatalf("slice %d's pixels are %d bytes, were %d", k, len(after), len(before))
		}
		for j := range spec.Rows {
			for i := range spec.Cols {
				face, brain, err := spec.HeadRegion(i, j, k)
				if err != nil {
					t.Fatal(err)
				}
				at := 2 * (j*spec.Cols + i)
				was, is := binary.LittleEndian.Uint16(before[at:]), binary.LittleEndian.Uint16(after[at:])
				if brain > 0 {
					brainVoxels++
					if was != is {
						t.Fatalf("slice %d pixel (%d, %d) of the brain changed from %d to %d", k, i, j, was, is)
					}
				}
				if face >= 0.99 && brain == 0 && was != 0 {
					faceVoxels++
					if is != 0 {
						faceKept++
					}
				}
			}
		}
	}
	if brainVoxels == 0 || faceVoxels == 0 {
		t.Fatalf("the head holds %d brain and %d face voxels; the test reads none", brainVoxels, faceVoxels)
	}
	// The mask is placed by a fit, not by the rendering: a thin rim of the
	// face may stay where the fit sits a voxel off.
	if share := float64(faceKept) / float64(faceVoxels); share > 0.05 {
		t.Fatalf("%d of the %d face voxels kept their tissue (%.1f%%)", faceKept, faceVoxels, 100*share)
	}
	t.Logf("face voxels filled: %d of %d; brain voxels unchanged: %d; record %+v", faceVoxels-faceKept, faceVoxels, brainVoxels, *got)
}

// TestDefaceRecordsTheMethodInADeidentifiedSeries guards a head series a
// profile de-identifies under deface on: the defaced copy passes the check
// after again, carries the profile's method and the defacing's in
// De-identification Method and the Clean Recognizable Visual Features code
// (113102) in its code sequence, and leaves Burned In Annotation as the
// profile wrote it. Without engine.RecordDefacing no file names the
// defacing.
func TestDefaceRecordsTheMethodInADeidentifiedSeries(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceOn, deid: &deidOptions{}})
	spec := testkit.DefaultHead()
	spec.Slices = 100
	e.sendAll(headFiles(t, spec))
	r := e.settle(1)
	if held := e.held(); len(held) != 0 {
		t.Fatalf("%d files held: %s %v", len(held), held[0].Reason, held[0].Details)
	}
	if !done(r[0]) {
		t.Fatalf("the reception ended %s", r[0].State)
	}
	s := e.onlySeries()
	got, err := e.store.SeriesDefacing(e.ctx, s.SeriesUID)
	if err != nil || got == nil || !got.Defaced {
		t.Fatalf("the series' defacing: %v, %v", got, err)
	}
	for uid, a := range e.archivedFiles() {
		m := textOf(a.ds, tagDeidMethodText)
		if !strings.Contains(m, got.Method) || !strings.Contains(m, `\`) {
			t.Fatalf("%s's De-identification Method is %q, want the profile's and %q", uid, m, got.Method)
		}
		lower := strings.ToLower(m)
		if strings.Contains(lower, "anonymous") || strings.Contains(lower, "unrecognizable") {
			t.Fatalf("%s's method claims what no defacing gives: %q", uid, m)
		}
		var codes []string
		for _, it := range items(a.ds, tag.New(0x0012, 0x0064)) {
			codes = append(codes, textOf(it, tag.New(0x0008, 0x0100)))
		}
		if !strings.Contains(strings.Join(codes, " "), "113102") {
			t.Fatalf("%s's method codes are %v, want 113102 among them", uid, codes)
		}
	}
	if e.check.calls < 2*spec.Slices {
		t.Fatalf("the check after ran %d times for %d files, want each copy checked again", e.check.calls, spec.Slices)
	}
}

// TestDefaceRequiredHoldsAHeadItCannotDeface guards deface required: a
// stack whose slices stand farther off their normal than a gantry tilts and
// a ball that holds no head are each held deface_failed with the engine's reason,
// and nothing of them is archived. Without the hold they are archived with
// whatever face they have.
func TestDefaceRequiredHoldsAHeadItCannotDeface(t *testing.T) {
	for _, c := range []struct {
		name  string
		spec  func(*testkit.HeadSpec)
		cause []string
	}{
		{"tilted", func(s *testkit.HeadSpec) { s.Tilt = 1.5 }, []string{"tilt"}},
		{"ball", func(s *testkit.HeadSpec) { s.Ball = 70 }, []string{"no_head", "fit_too_poor", "mask_outside_head", "mask_in_brain", "partial_head", "uneven_spacing"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
			spec := testkit.DefaultHead()
			c.spec(&spec)
			e.sendAll(headFiles(t, spec))
			e.settle(1)
			held := e.held()
			if len(held) != spec.Slices {
				t.Fatalf("%d files held, want %d", len(held), spec.Slices)
			}
			for _, q := range held {
				if q.Reason != tenant.QuarantineDefaceFailed || !strings.Contains(" "+strings.Join(c.cause, " ")+" ", " "+q.Details["cause"]+" ") {
					t.Fatalf("a file is held %s %v, want deface_failed with one of %v", q.Reason, q.Details, c.cause)
				}
			}
			if n := len(e.archivedFiles()); n != 0 {
				t.Fatalf("%d files archived", n)
			}
		})
	}
}

// TestDefaceOnArchivesAFailureAsItCame guards deface on: a head stack the
// engine turns down (slices stacked farther off their normal than a gantry
// tilts) is archived as received, and the catalog
// keeps the reason with the method. Without the record the series reads as
// if no defacing had been tried.
func TestDefaceOnArchivesAFailureAsItCame(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceOn})
	spec := testkit.DefaultHead()
	spec.Tilt = 1.5
	files := headFiles(t, spec)
	e.sendAll(files)
	if r := e.settle(1); !done(r[0]) {
		t.Fatalf("the reception ended %s", r[0].State)
	}
	got, err := e.store.SeriesDefacing(e.ctx, spec.SeriesUID)
	if err != nil || got == nil {
		t.Fatalf("the series' defacing: %v, %v", got, err)
	}
	if got.Defaced || got.Reason != "tilt" || got.Method == "" {
		t.Fatalf("the series' defacing is %+v, want tilt", *got)
	}
	archived := e.archivedFiles()
	if len(archived) != spec.Slices {
		t.Fatalf("%d files archived, want %d", len(archived), spec.Slices)
	}
	for _, a := range archived {
		if m := textOf(a.ds, tagDeidMethodText); m != "" {
			t.Fatalf("a file archived as received names a method: %q", m)
		}
	}
}

// TestDefaceRequiredHoldsContoursOfADefacedSeries guards an RT Structure Set
// under deface required: one that comes with the head series it is drawn
// on, and one that comes later in a reception of its own, are each held
// deface_failed, contours_reference_defaced, while the head is archived
// defaced. Without holdContours the contours, whose outline of the body
// draws the face, are archived beside the defaced head.
func TestDefaceRequiredHoldsContoursOfADefacedSeries(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	spec := testkit.DefaultHead()
	rs, err := testkit.StructureSet(spec, "2.25.7700300", "2.25.7700300.1")
	if err != nil {
		t.Fatal(err)
	}
	e.sendAll(headFiles(t, spec, rs))
	e.settle(1)
	held := e.held()
	if len(held) != 1 || held[0].Reason != tenant.QuarantineDefaceFailed || held[0].Details["cause"] != tenant.DefaceCauseContours {
		t.Fatalf("held %v, want the structure set held for its contours", held)
	}
	if got, err := e.store.SeriesDefacing(e.ctx, spec.SeriesUID); err != nil || got == nil || !got.Defaced {
		t.Fatalf("the head's defacing: %v, %v", got, err)
	}

	later, err := testkit.StructureSet(spec, "2.25.7700301", "2.25.7700301.1")
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Hour)
	e.sendAll([][]byte{datasetBytes(t, later)})
	e.settle(2)
	held = e.held()
	if len(held) != 2 {
		t.Fatalf("%d files held, want the later structure set held too", len(held))
	}
	for _, q := range held {
		if q.Details["cause"] != tenant.DefaceCauseContours {
			t.Fatalf("a file is held %s %v", q.Reason, q.Details)
		}
	}
}

// TestDefaceReceiverOffOverridesTheTenant guards the precedence of the
// modes: a receiver whose off an admin of the installation set archives a
// head series as received where the tenant requires defacing, with no
// record; the setting is not read once such a receiver names a mode.
// Without the receiver's mode the series would be defaced.
func TestDefaceReceiverOffOverridesTheTenant(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	if _, err := e.store.UpdateReceiver(e.ctx, tenant.Receiver{Name: "dimse", Deface: tenant.DefaceOff, DefaceByInstallation: true},
		[]tenant.ReceiverField{tenant.FieldDeface}, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int64
	// Set before any file comes, so no step reads the field meanwhile.
	e.p.cfg.Deface = func(context.Context) (tenant.DefaceMode, error) { reads.Add(1); return tenant.DefaceRequired, nil }
	spec := testkit.DefaultHead()
	spec.Slices = 20
	files := headFiles(t, spec)
	e.sendAll(files)
	if r := e.settle(1); !done(r[0]) {
		t.Fatalf("the reception ended %s", r[0].State)
	}
	if got, err := e.store.SeriesDefacing(e.ctx, spec.SeriesUID); err != nil || got != nil {
		t.Fatalf("the series' defacing is %v, %v; want none", got, err)
	}
	if n := len(e.archivedFiles()); n != spec.Slices {
		t.Fatalf("%d files archived, want %d", n, spec.Slices)
	}
	if n := reads.Load(); n != 0 {
		t.Fatalf("the tenant's setting was read %d times though the receiver names a mode", n)
	}
}

// recordingMemory is a check.Memory that keeps the largest reservation
// asked of it.
type recordingMemory struct {
	inner check.Memory
	most  atomic.Int64
}

// Reserve records n and asks inner.
func (m *recordingMemory) Reserve(ctx context.Context, n int64) (func(), error) {
	if n > m.most.Load() {
		m.most.Store(n)
	}
	return m.inner.Reserve(ctx, n)
}

// fixedBudget is a Budget of de-identification's memory bounded at n.
func fixedBudget(n int64) *check.Budget {
	return check.NewBudget(func(context.Context) (int64, error) { return n, nil }, time.Hour)
}

// TestDefaceStaysWithinItsMemory guards the memory of defacing a series:
// the live heap the reception grows by while it defaces a head series stays
// under what the step reserved from de-identification's bound, measured
// (testkit.HeapPeak); and a series whose need is past the whole bound is
// held deface_failed, too_large, under required, without being read. Without
// the reservation the step takes no memory from the bound and the second
// series is defaced past it.
func TestDefaceStaysWithinItsMemory(t *testing.T) {
	mem := &recordingMemory{inner: fixedBudget(1 << 30)}
	e := newEnv(t, envOptions{deface: tenant.DefaceOn, defaceMemory: mem})
	spec := testkit.DefaultHead()
	files := headFiles(t, spec)
	runtime.GC()
	base := liveHeap()
	stop := testkit.HeapPeak()
	e.sendAll(files)
	e.settle(1)
	peak := stop()
	if got, err := e.store.SeriesDefacing(e.ctx, spec.SeriesUID); err != nil || got == nil || !got.Defaced {
		t.Fatalf("the series' defacing: %v, %v", got, err)
	}
	reserved := mem.most.Load()
	if reserved == 0 {
		t.Fatal("defacing reserved no memory")
	}
	grown := int64(peak) - int64(base) // #nosec G115 -- a live heap is far below 2^63 bytes
	t.Logf("live heap grew by %d MiB at most; the step reserved %d MiB", grown>>20, reserved>>20)
	if grown > reserved {
		t.Fatalf("the live heap grew by %d bytes, past the %d the step reserved", grown, reserved)
	}

	small := newEnv(t, envOptions{deface: tenant.DefaceRequired, defaceMemory: fixedBudget(reserved / 2)})
	small.sendAll(files)
	small.settle(1)
	held := small.held()
	if len(held) != spec.Slices || held[0].Details["cause"] != "too_large" {
		t.Fatalf("held %d files (%v), want every slice held too_large", len(held), held)
	}
}

// TestDefaceSettingReadFailsClosed guards the read of the tenant's setting
// deface: a read that fails before any succeeded fails the step (an
// error, never off), so a tenant that requires defacing archives no face
// for a setting it could not read; once read, a failing read keeps the mode
// last read, and the mode is read again only once HeaderLimitInterval has
// passed. Without the error the first failure would read as off.
func TestDefaceSettingReadFailsClosed(t *testing.T) {
	clock := &fakeClock{now: t0}
	var answer atomic.Value
	answer.Store(tenant.DefaceRequired)
	var fail atomic.Bool
	fail.Store(true)
	reads := 0
	p := &Pipeline{log: slog.New(slog.DiscardHandler), cfg: Config{Clock: clock, Deface: func(context.Context) (tenant.DefaceMode, error) {
		reads++
		if fail.Load() {
			return "", errors.New("the settings cannot be read")
		}
		return answer.Load().(tenant.DefaceMode), nil
	}}}
	ctx := context.Background()
	if m, err := p.tenantDeface(ctx); err == nil || fault.KindOf(err) != fault.Unavailable {
		t.Fatalf("a first read that fails gave %q, %v; want Unavailable", m, err)
	}
	fail.Store(false)
	if m, err := p.tenantDeface(ctx); err != nil || m != tenant.DefaceRequired {
		t.Fatalf("the read gave %q, %v", m, err)
	}
	fail.Store(true)
	clock.Advance(HeaderLimitInterval)
	if m, err := p.tenantDeface(ctx); err != nil || m != tenant.DefaceRequired {
		t.Fatalf("a later read that fails gave %q, %v; want the last mode", m, err)
	}
	fail.Store(false)
	answer.Store(tenant.DefaceOn)
	before := reads
	if m, _ := p.tenantDeface(ctx); m != tenant.DefaceRequired || reads != before {
		t.Fatalf("the mode was read again within the interval: %q after %d reads", m, reads-before)
	}
	clock.Advance(HeaderLimitInterval)
	if m, _ := p.tenantDeface(ctx); m != tenant.DefaceOn {
		t.Fatalf("after the interval the mode is %q, want on", m)
	}
}

// liveHeap is the live heap the collector's last cycle found.
func liveHeap() uint64 {
	s := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}
