// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"encoding/binary"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// heldNow lists the records of the tenant still held.
func (e *env) heldNow() []tenant.QuarantinedFile {
	e.t.Helper()
	qs, _, err := e.store.ListQuarantined(e.ctx, tenant.QuarantineFilter{State: tenant.QuarantineHeld}, master.Page{Limit: 1000})
	if err != nil {
		e.t.Fatal(err)
	}
	return qs
}

// faceCount compares the slices from..to-1 of files, as sent, with the
// archived copy of each, and returns how many face voxels the rendering put
// there, how many of them kept their tissue, and how many brain voxels
// changed. A slice not archived fails the test.
func faceCount(t *testing.T, e *env, spec testkit.HeadSpec, files [][]byte, from, to int) (face, kept, brainChanged int) {
	t.Helper()
	archived := e.archivedFiles()
	for k := from; k < to; k++ {
		b := files[k]
		c, err := header.Whole(bytes.NewReader(b), int64(len(b)), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		a, ok := archived[dsUID(c.Dataset(), dsSOPInstanceUID)]
		if !ok {
			t.Fatalf("slice %d is not archived", k)
		}
		before, after := c.PixelValue(), a.c.PixelValue()
		for j := range spec.Rows {
			for i := range spec.Cols {
				f, brain, err := spec.HeadRegion(i, j, k)
				if err != nil {
					t.Fatal(err)
				}
				at := 2 * (j*spec.Cols + i)
				was, is := binary.LittleEndian.Uint16(before[at:]), binary.LittleEndian.Uint16(after[at:])
				if brain > 0 && was != is {
					brainChanged++
				}
				if f >= 0.99 && brain == 0 && was != 0 {
					face++
					if is != 0 {
						kept++
					}
				}
			}
		}
	}
	return face, kept, brainChanged
}

// requireDefacedWhole checks that every slice of files is archived, none
// held, the series recorded defaced, its face filled and its brain as it
// was, slices first..split-1 (the part that came first) among them.
func requireDefacedWhole(t *testing.T, e *env, spec testkit.HeadSpec, files [][]byte, split int) {
	t.Helper()
	if held := e.heldNow(); len(held) != 0 {
		t.Fatalf("%d files still held, the first %s %v", len(held), held[0].Reason, held[0].Details)
	}
	if n := len(e.archivedFiles()); n != len(files) {
		t.Fatalf("%d files archived, want %d", n, len(files))
	}
	got, err := e.store.SeriesDefacing(e.ctx, spec.SeriesUID)
	if err != nil || got == nil || !got.Defaced {
		t.Fatalf("the series' defacing: %+v, %v", got, err)
	}
	face, kept, brain := faceCount(t, e, spec, files, 0, split)
	if face == 0 {
		t.Fatal("the first part holds no face voxels; the test reads none")
	}
	if brain != 0 || float64(kept) > 0.05*float64(face) {
		t.Fatalf("the first part keeps %d of its %d face voxels, and %d brain voxels changed", kept, face, brain)
	}
	t.Logf("the first part's face voxels filled: %d of %d", face-kept, face)
}

// TestDefaceRequiredDecidesASeriesSentInTwoReceptions guards a head series
// that comes in two receptions where defacing is required: its first 19
// slices, too short to be a volume, are held awaiting_series and nothing of
// them is archived; when the other 91 come, the held slices are taken into
// their reception and the 110 are defaced as one volume, every face voxel
// of the first part filled. Without the hold the first part is archived with
// its face; without gatherDefaceParts it stays held while the rest is
// archived.
func TestDefaceRequiredDecidesASeriesSentInTwoReceptions(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	spec := testkit.DefaultHead()
	files := headFiles(t, spec)
	e.sendAll(files[:19])
	e.settle(1)
	held := e.heldNow()
	if len(held) != 19 {
		t.Fatalf("%d files held, want the 19 of the first part", len(held))
	}
	for _, q := range held {
		if q.Reason != tenant.QuarantineDefaceFailed || q.Cause() != tenant.DefaceCauseAwaiting {
			t.Fatalf("a file is held %s %v, want deface_failed awaiting_series", q.Reason, q.Details)
		}
	}
	if n := len(e.archivedFiles()); n != 0 {
		t.Fatalf("%d files of the first part archived", n)
	}
	e.clock.Advance(time.Hour)
	e.sendAll(files[19:])
	e.settle(2)
	requireDefacedWhole(t, e, spec, files, 19)
	// The entry of each part taken in is read by a masked key that is an
	// admin, and exported sealed: it names the cause as such a key reads it,
	// so neither says that the files are slices and no scouts.
	entries, _, err := e.store.ListAudit(e.ctx, master.AuditFilter{Method: auditMethodGathered}, master.Page{Limit: 100})
	if err != nil || len(entries) != 19 {
		t.Fatalf("%d entries of parts taken in (%v), want 19", len(entries), err)
	}
	for _, a := range entries {
		if a.Details["cause"] != "not_a_volume" {
			t.Fatalf("an entry names the cause %q, want not_a_volume", a.Details["cause"])
		}
	}
}

// TestDefaceRequiredDecidesASeriesWhoseFirstPartWasHeldAcrossARestart
// guards the same two receptions with the pipeline stopped and started
// between them: the held part is in the database, not in memory, and is
// decided with the rest. Without gatherDefaceParts it stays held.
func TestDefaceRequiredDecidesASeriesWhoseFirstPartWasHeldAcrossARestart(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	spec := testkit.DefaultHead()
	files := headFiles(t, spec)
	e.sendAll(files[:19])
	e.settle(1)
	if n := len(e.heldNow()); n != 19 {
		t.Fatalf("%d files held, want 19", n)
	}
	if err := e.p.Stop(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.start()
	e.clock.Advance(time.Hour)
	e.sendAll(files[19:])
	e.settle(2)
	requireDefacedWhole(t, e, spec, files, 19)
}

// switchMemory is a check.Memory that turns every reservation down as too
// large while refuse is set, and grants it otherwise.
type switchMemory struct {
	refuse atomic.Bool
}

// Reserve refuses while refuse is set.
func (m *switchMemory) Reserve(context.Context, int64) (func(), error) {
	if m.refuse.Load() {
		return nil, &check.Refusal{Cause: check.CauseTooLarge}
	}
	return func() {}, nil
}

// TestDefaceReleaseOfOneHeldSliceDecidesTheWholeSeries guards a release of
// held deface_failed files where defacing is required: a whole series held
// too_large, once the memory is there, is released one slice, and that
// slice's reception takes in the series' 109 other held slices, so the 110
// are defaced as one volume and none is archived with its face. Without
// gatherDefaceParts the one slice is judged alone, too short to be a volume.
func TestDefaceReleaseOfOneHeldSliceDecidesTheWholeSeries(t *testing.T) {
	mem := &switchMemory{}
	mem.refuse.Store(true)
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired, defaceMemory: mem})
	spec := testkit.DefaultHead()
	files := headFiles(t, spec)
	e.sendAll(files)
	e.settle(1)
	held := e.heldNow()
	if len(held) != spec.Slices || held[0].Cause() != "too_large" {
		t.Fatalf("held %d files (%v), want every slice held too_large", len(held), held)
	}
	mem.refuse.Store(false)
	e.clock.Advance(time.Hour)
	if _, err := e.p.Release(e.ctx, tenant.Release{ID: held[0].ID, Mode: tenant.ReleaseAsIs}, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.settle(2)
	requireDefacedWhole(t, e, spec, files, spec.Slices)
}

// TestDefaceOnRecordsASeriesPartlyDefaced guards the series' record under
// deface on when its parts come apart. Five slices from the top of the head,
// too short to be a volume, are archived as they came; when the other 105
// are defaced into the same series, the series is recorded partly_defaced,
// not defaced, since five of its instances keep what they came with. The
// other way round, a part archived as it came into a series defaced whole
// turns its record to partly_defaced too. Without the check of the catalog,
// either series would read as defaced while instances of it keep their
// face.
func TestDefaceOnRecordsASeriesPartlyDefaced(t *testing.T) {
	for _, c := range []struct {
		name          string
		first, second func([][]byte) [][]byte
	}{
		{"undefaced part first", func(f [][]byte) [][]byte { return f[105:] }, func(f [][]byte) [][]byte { return f[:105] }},
		{"defaced part first", func(f [][]byte) [][]byte { return f[:105] }, func(f [][]byte) [][]byte { return f[105:] }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, envOptions{deface: tenant.DefaceOn})
			spec := testkit.DefaultHead()
			files := headFiles(t, spec)
			e.sendAll(c.first(files))
			e.settle(1)
			e.clock.Advance(time.Hour)
			e.sendAll(c.second(files))
			e.settle(2)
			if held := e.heldNow(); len(held) != 0 {
				t.Fatalf("%d files held under on", len(held))
			}
			if n := len(e.archivedFiles()); n != spec.Slices {
				t.Fatalf("%d files archived, want %d", n, spec.Slices)
			}
			got, err := e.store.SeriesDefacing(e.ctx, spec.SeriesUID)
			if err != nil || got == nil {
				t.Fatalf("the series' defacing: %+v, %v", got, err)
			}
			if got.Defaced || got.Reason != tenant.DefaceCausePartly {
				t.Fatalf("the series' defacing is %+v, want partly_defaced", *got)
			}
		})
	}
}

// TestDefaceTenantRequiredOverridesAReceiverOffNoInstallationAdminSet guards
// the tenant's required as a floor: a receiver set off by a tenant's admin
// while the tenant did not require defacing (no mark of the installation's
// admin) no longer archives faces once the tenant requires it, and its
// series is defaced. Without the floor the receiver's off wins and the head
// is archived as received.
func TestDefaceTenantRequiredOverridesAReceiverOffNoInstallationAdminSet(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	if _, err := e.store.UpdateReceiver(e.ctx, tenant.Receiver{Name: "dimse", Deface: tenant.DefaceOff},
		[]tenant.ReceiverField{tenant.FieldDeface}, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	spec := testkit.DefaultHead()
	files := headFiles(t, spec)
	e.sendAll(files)
	e.settle(1)
	requireDefacedWhole(t, e, spec, files, spec.Slices)
}
