// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// sendFrom sends each file to the env's receiver as caller sent it.
func (e *env) sendFrom(caller tenant.Caller, files [][]byte) {
	e.t.Helper()
	for _, b := range files {
		if out := e.p.Accept(e.ctx, Arrival{Receiver: "dimse", Body: bytes.NewReader(b), Caller: caller}); out.Status != Received {
			e.t.Fatalf("outcome %v (%s), want received", out.Status, out.Reason)
		}
	}
}

// sopOf returns the SOP Instance UID of a file's bytes.
func sopOf(t *testing.T, b []byte) string {
	t.Helper()
	c, err := header.Whole(bytes.NewReader(b), int64(len(b)), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	return dsUID(c.Dataset(), dsSOPInstanceUID)
}

// releaseUndefaced releases the held file of SOP Instance UID sop to be
// archived as it came, and returns its record as it was held.
func (e *env) releaseUndefaced(held []tenant.QuarantinedFile, sop string) tenant.QuarantinedFile {
	e.t.Helper()
	for _, q := range held {
		if q.SOPInstanceUID != sop {
			continue
		}
		if _, err := e.p.Release(e.ctx, tenant.Release{ID: q.ID, Mode: tenant.ReleaseAsIs, Undefaced: true,
			Reason: "the face is needed for the study"}, e.audit(), nil); err != nil {
			e.t.Fatal(err)
		}
		return q
	}
	e.t.Fatalf("no held file of SOP Instance UID %s", sop)
	return tenant.QuarantinedFile{}
}

// TestDefaceReleaseUndefacedArchivesAHeldSliceAsItCame guards the release
// of a held short series' slice undefaced where defacing is required: the
// slice released so is archived with its pixels as they came, its
// reception ends done, the series is recorded not defaced for that reason
// (released_undefaced), and the other held slices of its series stay held
// rather than being taken into its reception and held again. It holds for
// a sender that names its AE title and for one that names none, whose
// reception's route then holds nothing but the release: the series'
// metadata keeps no route for it. Without the mark the released slice is
// judged alone, too short to be a volume, and held again.
func TestDefaceReleaseUndefacedArchivesAHeldSliceAsItCame(t *testing.T) {
	for _, c := range []struct {
		name   string
		caller tenant.Caller
	}{
		{"with an AE title", tenant.Caller{CallingAETitle: "SCANNER", Address: "192.0.2.7:40000"}},
		{"with no AE title", tenant.Caller{Address: "192.0.2.7:40000"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
			spec := testkit.DefaultHead()
			files := headFiles(t, spec)
			e.sendFrom(c.caller, files[:19])
			e.settle(1)
			held := e.heldNow()
			if len(held) != 19 || held[0].Cause() != tenant.DefaceCauseAwaiting {
				t.Fatalf("held %d files (%v), want the 19 held awaiting_series", len(held), held)
			}
			e.clock.Advance(time.Hour)
			q := e.releaseUndefaced(held, sopOf(t, files[0]))
			for _, r := range e.settle(2) {
				if r.Arrival == 2 && r.State != reception.Done {
					t.Fatalf("reception %d ended %s, want done", r.Arrival, r.State)
				}
			}
			archived := e.archivedFiles()
			if len(archived) != 1 {
				t.Fatalf("%d files archived, want the one released", len(archived))
			}
			still := map[string]bool{}
			for _, h := range e.heldNow() {
				still[h.ID] = true
			}
			for _, h := range held {
				if h.ID != q.ID && !still[h.ID] {
					t.Fatalf("the held file %s left its hold (%d held now), want the other 18 held as they were", h.ID, len(still))
				}
			}
			if len(still) != 18 {
				t.Fatalf("%d files held, want the other 18 still held", len(still))
			}
			sent, err := header.Whole(bytes.NewReader(files[0]), int64(len(files[0])), 1<<30)
			if err != nil {
				t.Fatal(err)
			}
			a, ok := archived[q.SOPInstanceUID]
			if !ok {
				t.Fatalf("the released file %s is not the one archived", q.SOPInstanceUID)
			}
			if !bytes.Equal(a.c.PixelValue(), sent.PixelValue()) {
				t.Fatal("the released slice's pixels were changed; it is to be archived as it came")
			}
			got, err := e.store.SeriesDefacing(e.ctx, spec.SeriesUID)
			if err != nil || got == nil {
				t.Fatalf("the series' defacing: %+v, %v", got, err)
			}
			if got.Defaced || got.Reason != tenant.DefaceCauseReleasedUndefaced {
				t.Fatalf("the series' defacing is %+v, want not defaced, released_undefaced", *got)
			}
		})
	}
}

// TestDefaceRequiredHoldsContoursOfAPartlyDefacedHead guards an RT
// Structure Set drawn on a head most of which was defaced after one slice
// was released undefaced: the edge slice of a short part is released so,
// the rest of the series comes and is defaced (the series recorded
// partly_defaced, voxels changed), and a structure set that comes after is
// held contours_reference_defaced, since its outline of the body draws the
// face the defaced slices no longer have. Without it the set is archived,
// the series reading as not defaced.
func TestDefaceRequiredHoldsContoursOfAPartlyDefacedHead(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceRequired})
	spec := testkit.DefaultHead()
	files := headFiles(t, spec)
	e.sendAll(files[:19])
	e.settle(1)
	e.clock.Advance(time.Hour)
	e.releaseUndefaced(e.heldNow(), sopOf(t, files[0]))
	e.settle(2)
	e.clock.Advance(time.Hour)
	e.sendAll(files[19:])
	e.settle(3)
	got, err := e.store.SeriesDefacing(e.ctx, spec.SeriesUID)
	if err != nil || got == nil || got.Reason != tenant.DefaceCausePartly || got.VoxelsChanged == 0 {
		t.Fatalf("the series' defacing: %+v, %v; want partly_defaced with voxels changed", got, err)
	}
	if held := e.heldNow(); len(held) != 0 {
		t.Fatalf("%d slices held, the first %v; want the series archived", len(held), held[0].Details)
	}
	rs, err := testkit.StructureSet(spec, "2.25.7700320", "2.25.7700320.1")
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Hour)
	e.sendAll([][]byte{datasetBytes(t, rs)})
	e.settle(4)
	held := e.heldNow()
	if len(held) != 1 || held[0].Cause() != tenant.DefaceCauseContours {
		t.Fatalf("held %v, want the structure set held for the partly defaced head's contours", held)
	}
}

// TestReleasedUndefacedMatchesTheFileNotItsUID guards the mark's key: only
// the released file with the UID and checksum the route keeps is archived
// as it came; a released file of the same UID and other bytes, and a file
// of that key that was not released, are defaced as any.
func TestReleasedUndefacedMatchesTheFileNotItsUID(t *testing.T) {
	r := tenant.Reception{Route: tenant.ReceptionRoute{ReleasedUndefaced: []string{tenant.UndefacedKey("2.25.1", tenant.SHA256{1})}}}
	for _, c := range []struct {
		name string
		f    tenant.ReceivedFile
		want bool
	}{
		{"the file released", tenant.ReceivedFile{SOPInstanceUID: "2.25.1", SHA256: tenant.SHA256{1}, Released: true}, true},
		{"another released file of its UID", tenant.ReceivedFile{SOPInstanceUID: "2.25.1", SHA256: tenant.SHA256{2}, Released: true}, false},
		{"the same bytes, not released", tenant.ReceivedFile{SOPInstanceUID: "2.25.1", SHA256: tenant.SHA256{1}}, false},
	} {
		if got := releasedUndefaced(r, c.f); got != c.want {
			t.Errorf("%s: released undefaced %v, want %v", c.name, got, c.want)
		}
	}
}
