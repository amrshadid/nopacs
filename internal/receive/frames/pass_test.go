// SPDX-License-Identifier: Apache-2.0

package frames

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
)

// The series of the tests' archive.
var (
	seriesA = label.Path{Patient: "S1", Study: "E1", Series: "A"}
	seriesB = label.Path{Patient: "S1", Study: "E1", Series: "B"}
	seriesC = label.Path{Patient: "S2", Study: "E1", Series: "C"}
)

// The files of series A: RLE of two frames, JPEG of three frames of three
// fragments with an empty Basic Offset Table, JPEG 2000, and native.
var filesA = []file{
	{name: "SC_rgb_rle_2frame.dcm", uid: "1.2.3.1"},
	{name: "jpeg_3frame_nobot.dcm", uid: "1.2.3.2"},
	{name: "MR_small_jp2klossless.dcm", uid: "1.2.3.3"},
	{name: "MR_small.dcm", uid: "1.2.3.4"},
}

// TestPassGivesOldSeriesTheirTables guards the pass over an archive made
// before frame tables: each series whose sidecar is version 1 becomes version
// 2 with every line's table equal to the one read from its file itself
// (several frames, several fragments a frame, native), a file missing from
// the storage gets an empty table, a series already of this version is left
// byte for byte, every rewrite is made under the series' lock, and the
// progress is one event a series rewritten and one at the end.
func TestPassGivesOldSeriesTheirTables(t *testing.T) {
	a := newArchive(t)
	filesC := []file{{name: "MR_small_RLE.dcm", uid: "1.2.5.1"}, {name: "MR_small.dcm", uid: "1.2.5.2", missing: true}}
	a.series(seriesA, true, filesA...)
	a.series(seriesB, false, file{name: "MR_small.dcm", uid: "1.2.4.1"})
	a.series(seriesC, true, filesC...)
	before, _, _ := a.sidecarOf(seriesB)
	rep, err := Run(a.ctx, a.config())
	if err != nil {
		t.Fatal(err)
	}
	if rep != (Report{SeriesChecked: 3, SeriesDone: 2, InstancesDone: 6}) {
		t.Errorf("report %+v", rep)
	}
	a.wantTables(seriesA, filesA...)
	a.wantTables(seriesC, filesC...)
	if after, _, _ := a.sidecarOf(seriesB); !bytes.Equal(before, after) {
		t.Errorf("a series of this version was rewritten")
	}
	if a.store.unlocked != 0 {
		t.Errorf("%d sidecars were written without the series' lock", a.store.unlocked)
	}
	ev := a.feed.events
	if len(ev) != 3 || ev[0].SeriesLabel != "A" || ev[0].Instances != 4 || ev[1].SeriesLabel != "C" || ev[1].SeriesDone != 2 ||
		!ev[2].Finished || ev[2].InstancesDone != 6 {
		t.Errorf("events %+v", ev)
	}
	_, _, lines := a.sidecarOf(seriesA)
	if len(lines[1].Frames) != 3 || len(lines[1].Frames[0]) != 3 {
		t.Errorf("the JPEG of three fragments a frame has the table %+v", lines[1].Frames)
	}
}

// TestPassRunAgainChangesNothing guards that a pass is idempotent: a
// second pass rewrites nothing, writes no event, and reads only the first
// bytes of each series' sidecar, never an instance file.
func TestPassRunAgainChangesNothing(t *testing.T) {
	a := newArchive(t)
	a.series(seriesA, true, filesA...)
	a.series(seriesC, true, file{name: "MR_small_RLE.dcm", uid: "1.2.5.1"})
	if _, err := Run(a.ctx, a.config()); err != nil {
		t.Fatal(err)
	}
	firstA, _, _ := a.sidecarOf(seriesA)
	firstC, _, _ := a.sidecarOf(seriesC)
	events := len(a.feed.events)
	a.store.reads, a.store.puts = map[string][]int64{}, map[string]int{}
	rep, err := Run(a.ctx, a.config())
	if err != nil {
		t.Fatal(err)
	}
	if rep != (Report{SeriesChecked: 2}) || len(a.feed.events) != events || len(a.store.puts) != 0 {
		t.Fatalf("a second pass: %+v, %d events, puts %v", rep, len(a.feed.events)-events, a.store.puts)
	}
	for key, reads := range a.store.reads {
		if !strings.HasSuffix(key, layout.MetadataName) || len(reads) != 1 || reads[0] != int64(sidecar.HeadLength) {
			t.Errorf("a second pass read %s: %v", key, reads)
		}
	}
	if len(a.store.reads) != 2 {
		t.Errorf("a second pass read %d objects, want the 2 sidecars' first bytes", len(a.store.reads))
	}
	if b, _, _ := a.sidecarOf(seriesA); !bytes.Equal(b, firstA) {
		t.Error("series A changed")
	}
	if b, _, _ := a.sidecarOf(seriesC); !bytes.Equal(b, firstC) {
		t.Error("series C changed")
	}
}

// TestPassStoppedMidwayResumes guards that a pass stopped in the middle of
// a series, by the end of its context while reading an instance or by a
// process cut off while its sidecar is written, leaves that sidecar as it
// was (version 1), keeps the series done before it, and that the next pass
// finishes it without rewriting a series done.
func TestPassStoppedMidwayResumes(t *testing.T) {
	for _, how := range []string{"while reading an instance", "while writing the sidecar"} {
		t.Run(how, func(t *testing.T) {
			a := newArchive(t)
			filesC := []file{{name: "MR_small_RLE.dcm", uid: "1.2.5.1"}, {name: "SC_rgb_rle_2frame.dcm", uid: "1.2.5.2"}}
			a.series(seriesA, true, filesA...)
			a.series(seriesC, true, filesC...)
			keyA, _ := layout.MetadataKey(seriesA)
			keyC, _ := layout.MetadataKey(seriesC)
			instC, _ := layout.InstanceKey(seriesC, "1.2.5.2")
			ctx, cancel := context.WithCancel(a.ctx)
			defer cancel()
			switch how {
			case "while reading an instance":
				a.store.failRead = func(key string) error {
					if key == instC {
						cancel()
						return context.Canceled
					}
					return nil
				}
			default:
				a.store.failPut = func(key string) bool { return key == keyC }
			}
			oldC, _, _ := a.sidecarOf(seriesC)
			rep, err := Run(ctx, a.config())
			if err == nil {
				t.Fatal("the pass stopped midway reported no failure")
			}
			if rep.SeriesDone != 1 {
				t.Errorf("the stopped pass did %d series, want 1", rep.SeriesDone)
			}
			if b, version, _ := a.sidecarOf(seriesC); version != 1 || !bytes.Equal(b, oldC) {
				t.Fatalf("the series the pass stopped in is version %d and changed %v", version, !bytes.Equal(b, oldC))
			}
			a.wantTables(seriesA, filesA...)
			a.store.failRead, a.store.failPut = nil, nil
			a.store.puts = map[string]int{}
			rep, err = Run(a.ctx, a.config())
			if err != nil {
				t.Fatal(err)
			}
			if rep.SeriesDone != 1 || a.store.puts[keyA] != 0 || a.store.puts[keyC] != 1 {
				t.Errorf("the resumed pass: %+v, puts %v", rep, a.store.puts)
			}
			a.wantTables(seriesC, filesC...)
		})
	}
}

// TestPassInBatches guards a series done in several batches: a pass stopped
// after the first batch leaves the sidecar at version 1 with that batch's
// lines given their tables and kept, and the next pass gives the others
// theirs and makes the sidecar version 2.
func TestPassInBatches(t *testing.T) {
	a := newArchive(t)
	a.series(seriesA, true, filesA...)
	key, _ := layout.MetadataKey(seriesA)
	cfg := a.config()
	cfg.seams.batchInstances = 1
	puts := 0
	a.store.failPut = func(k string) bool {
		if k == key {
			puts++
		}
		return k == key && puts == 2
	}
	if _, err := Run(a.ctx, cfg); err == nil {
		t.Fatal("the pass whose second rewrite failed reported no failure")
	}
	_, version, lines := a.sidecarOf(seriesA)
	if version != 1 || lines[0].Frames == nil || lines[1].Frames != nil {
		t.Fatalf("after one batch: version %d, tables %v and %v", version, lines[0].Frames, lines[1].Frames)
	}
	a.store.failPut = nil
	a.store.puts = map[string]int{}
	rep, err := Run(a.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if rep.InstancesDone != 3 || a.store.puts[key] != 3 {
		t.Errorf("the resumed pass: %+v, %d rewrites, want 3 and 3", rep, a.store.puts[key])
	}
	a.wantTables(seriesA, filesA...)
}

// TestPassYieldsToReception guards the pace: while the pipeline is busy,
// the pass waits at least busyFloor after each instance and each series, so
// reception has the larger share; while it is idle and the work takes no
// time, it does not wait.
func TestPassYieldsToReception(t *testing.T) {
	a := newArchive(t)
	a.series(seriesA, true, filesA...)
	a.busy = true
	if _, err := Run(a.ctx, a.config()); err != nil {
		t.Fatal(err)
	}
	if len(a.clock.waits) != len(filesA)+1 {
		t.Fatalf("%d waits, want one after each of %d instances and one after the series", len(a.clock.waits), len(filesA))
	}
	for _, d := range a.clock.waits {
		if d < busyFloor {
			t.Errorf("a wait of %v while busy, want at least %v", d, busyFloor)
		}
	}
	b := newArchive(t)
	b.series(seriesA, true, filesA...)
	if _, err := Run(b.ctx, b.config()); err != nil {
		t.Fatal(err)
	}
	if len(b.clock.waits) != 0 {
		t.Errorf("an idle pass whose work took no time waited %v", b.clock.waits)
	}
}

// TestPassLeavesAScanItCannotRead guards that a sidecar not in its form is
// left as it is, for a person to look at, and the pass goes on to the next
// series; and that a storage failing on a sidecar stops the pass with that
// failure, to be run again.
func TestPassLeavesAScanItCannotRead(t *testing.T) {
	a := newArchive(t)
	a.series(seriesA, true, filesA...)
	a.series(seriesC, true, file{name: "MR_small_RLE.dcm", uid: "1.2.5.1"})
	keyA, _ := layout.MetadataKey(seriesA)
	broken := []byte(`{"version":1,"instances":[` + "\n" + `{"sop_instance_uid":"x"}` + "\n]}\n")
	if _, err := a.store.Store.Put(a.ctx, keyA, bytes.NewReader(broken)); err != nil {
		t.Fatal(err)
	}
	rep, err := Run(a.ctx, a.config())
	if err != nil || rep.SeriesDone != 1 || rep.SeriesLeft != 1 {
		t.Fatalf("%+v, %v; want one series done and the one not in its form left", rep, err)
	}
	rc, err := a.store.Store.Read(a.ctx, keyA, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	var kept bytes.Buffer
	_, _ = kept.ReadFrom(rc)
	_ = rc.Close()
	if !bytes.Equal(kept.Bytes(), broken) {
		t.Error("a sidecar not in its form was rewritten")
	}
	c := newArchive(t)
	c.series(seriesA, true, filesA...)
	failure := errors.New("the storage does not answer")
	c.store.failRead = func(string) error { return failure }
	if _, err := Run(c.ctx, c.config()); !errors.Is(err, failure) {
		t.Errorf("a failing storage gave %v", err)
	}
}

// TestPassChecksumsOnlyTheArchivedFile guards the frames' checksums the
// pass records: they are read from the file on the storage only when it is
// the file its line names, so a file changed there since it was archived
// (its size the same) gets an empty table, which a reader answers as
// frames it cannot read by range, never a checksum of the changed bytes
// that would let them pass as archived.
func TestPassChecksumsOnlyTheArchivedFile(t *testing.T) {
	a := newArchive(t)
	files := []file{{name: "MR_small_RLE.dcm", uid: "1.2.6.1", changed: true}, {name: "MR_small.dcm", uid: "1.2.6.2"}}
	a.series(seriesA, true, files...)
	if _, err := Run(a.ctx, a.config()); err != nil {
		t.Fatal(err)
	}
	a.wantTables(seriesA, files...)
}

// TestSettledPassReadsOnlyLostDigests guards the pass over a catalog an
// earlier pass left with every series done (Config.Settled): it reads no
// storage for a series whose metadata digest the catalog keeps, fills no
// header values (an earlier pass gave them), and reads only the metadata of
// the series whose digest was lost, recording it again.
func TestSettledPassReadsOnlyLostDigests(t *testing.T) {
	a := newArchive(t)
	a.series(seriesA, false, filesA...)
	a.series(seriesB, false, file{name: "MR_small.dcm", uid: "1.2.4.1"})
	a.series(seriesC, false, file{name: "MR_small_RLE.dcm", uid: "1.2.5.1"})
	if _, err := Run(a.ctx, a.config()); err != nil {
		t.Fatal(err)
	}
	b := a.cat.seriesList[1]
	recorded := a.cat.digests[b.SeriesUID]
	if recorded.IsZero() || len(a.cat.digests) != 3 {
		t.Fatalf("the first pass kept the digests %v, want all three", a.cat.digests)
	}
	if _, err := a.cat.ForgetSidecar(a.ctx, b.SeriesUID, "main"); err != nil {
		t.Fatal(err)
	}
	a.unvalued(seriesC)
	a.store.reads, a.store.puts = map[string][]int64{}, map[string]int{}
	cfg := a.config()
	cfg.Settled = a.cat
	rep, err := Run(a.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	keyB, _ := layout.MetadataKey(seriesB)
	for key := range a.store.reads {
		if key != keyB {
			t.Errorf("a settled pass read %s, want only the metadata of the series whose digest was lost", key)
		}
	}
	if len(a.store.reads[keyB]) == 0 || a.cat.digests[b.SeriesUID] != recorded {
		t.Errorf("the lost digest reads %v after the pass, want %v recorded again", a.cat.digests[b.SeriesUID], recorded)
	}
	if rep != (Report{SeriesChecked: 1}) || len(a.cat.fills) != 0 || len(a.store.puts) != 0 {
		t.Errorf("a settled pass: %+v, fills %v, puts %v; want one series checked and nothing written", rep, a.cat.fills, a.store.puts)
	}
}
