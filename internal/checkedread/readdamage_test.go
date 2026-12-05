// SPDX-License-Identifier: Apache-2.0

package checkedread_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// scripted is a storage whose n-th read (from 1) answers what script makes of
// the object's bytes: other bytes, or some bytes and then an error as a
// connection that dropped does.
type scripted struct {
	blob.Store
	*script
}

// script is what every opening of a scripted storage shares: its answers
// and the count of reads across them, a request's and a confirm's alike.
type script struct {
	mu     sync.Mutex
	reads  int
	answer func(n int, b []byte) ([]byte, error)
}

// Read answers the script's n-th answer.
func (s *scripted) Read(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	s.mu.Lock()
	s.reads++
	n := s.reads
	s.mu.Unlock()
	rc, err := s.Store.Read(ctx, key, offset, length)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		return nil, err
	}
	out, serr := s.answer(n, b)
	if serr != nil {
		return io.NopCloser(io.MultiReader(bytes.NewReader(out), errReader{serr})), nil
	}
	return io.NopCloser(bytes.NewReader(out)), nil
}

// asked returns how many reads the storage served.
func (s *script) asked() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

// errReader fails every read with its error.
type errReader struct{ err error }

// Read fails.
func (r errReader) Read([]byte) (int, error) { return 0, r.err }

// flipped returns b with its first byte changed, as damage on a disk does.
func flipped(b []byte) []byte {
	out := bytes.Clone(b)
	out[0] ^= 0x01
	return out
}

// primaryScript makes the fixture's "main" storage answer by answer, each
// time it is opened, and returns what the openings share.
func primaryScript(s *checkedread.Stores, answer func(n int, b []byte) ([]byte, error)) *script {
	sc := &script{answer: answer}
	checkedread.WrapStores(s, func(name string, st blob.Store) blob.Store {
		if name != "main" {
			return st
		}
		return &scripted{Store: st, script: sc}
	})
	return sc
}

// readChecked reads the instance as a reader does, checked against the
// catalog, and hands a mismatch to Stores.Mismatch as every reader does; it
// returns the read's error and the error of the record.
func readChecked(f *fixture, s *checkedread.Stores, in tenant.SeriesInstance) (error, error) {
	_, o, err := readAll(f.ctx, s, checkedread.InstanceObject(in, f.seriesUID, f.path), in)
	if !checkedread.Mismatched(err) {
		return err, nil
	}
	merr := s.Mismatch(f.ctx, o, err)
	checkedread.SettleConfirms(f.counts)
	return err, merr
}

// findings returns the scrub findings that hold in the fixture's tenant.
func findings(t *testing.T, f *fixture) []tenant.ScrubFinding {
	t.Helper()
	got, _, err := f.p.ListScrubFindings(f.ctx, tenant.ScrubFindingFilter{}, master.Page{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestReadOfDamagedPrimaryRecordsDamage guards the record of a primary's
// object that a read found changed (same length, other bytes): once a second
// read of the whole object finds the same, the instance is marked with a
// damaged finding that names the size and checksum archived and found, and a
// reader that then holds the catalog's row is answered by a replica in step,
// with no scrub run between.
func TestReadOfDamagedPrimaryRecordsDamage(t *testing.T) {
	f := newFixture(t, 1, 5000)
	f.attach("copy1")
	f.inStep("copy1")
	in := f.held(uid(1))
	s, _ := f.stores()
	sc := primaryScript(s, func(_ int, b []byte) ([]byte, error) { return flipped(b), nil })
	rerr, merr := readChecked(f, s, in)
	if !errors.Is(rerr, checkedread.ErrChecksum) || merr != nil {
		t.Fatalf("the read: %v, its record: %v; want a checksum mismatch recorded", rerr, merr)
	}
	if n := sc.asked(); n != 2 {
		t.Errorf("the primary was read %d times, want the read and one confirming read", n)
	}
	got := findings(t, f)
	if len(got) != 1 {
		t.Fatalf("%d findings hold, want one: %+v", len(got), got)
	}
	g := got[0]
	if g.Kind != tenant.FindingDamaged || g.Storage != "main" || g.Key != in.Key || g.SOPInstanceUID != in.SOPInstanceUID ||
		g.Job != tenant.ReadFindingJob || g.ReplicaOf != "" || g.ExpectedSize == nil || *g.ExpectedSize != 5000 ||
		g.FoundSize == nil || *g.FoundSize != 5000 || g.ExpectedSHA256 != in.ArchivedSHA256 || g.FoundSHA256.IsZero() ||
		g.FoundSHA256 == in.ArchivedSHA256 || g.Path != f.path {
		t.Errorf("the finding reads %+v, want a damaged finding of the instance with the sums archived and found", g)
	}
	marked := f.held(uid(1))
	if !marked.Damaged {
		t.Fatal("the catalog does not answer the instance marked after the read")
	}
	s2, all := f.stores()
	data, o, err := readAll(f.ctx, s2, checkedread.InstanceObject(marked, f.seriesUID, f.path), marked)
	if err != nil || o.Storage != "copy1" || !o.Replica || !bytes.Equal(data, f.files[uid(1)]) {
		t.Errorf("a read after the record: from %q, %v; want the replica's good bytes", o.Storage, err)
	}
	if r, _ := all["main"].asked(); r != 0 {
		t.Errorf("the marked primary was read %d times, want none", r)
	}
}

// TestShortReadOfWholePrimaryRecordsNothing guards the reads that end early
// without the object being damaged: a connection that dropped partway, and
// a body cut short once, are found whole by the confirming read, so the
// instance is not marked; a client that stops reading ends the read with its
// own error, which is no mismatch and costs no second read.
func TestShortReadOfWholePrimaryRecordsNothing(t *testing.T) {
	cases := []struct {
		name   string
		script func(n int, b []byte) ([]byte, error)
		want   error
	}{
		{"dropped connection", func(n int, b []byte) ([]byte, error) {
			if n == 1 {
				return b[:len(b)/2], io.ErrUnexpectedEOF
			}
			return b, nil
		}, checkedread.ErrShort},
		{"body cut short once", func(n int, b []byte) ([]byte, error) {
			if n == 1 {
				return b[:len(b)/2], nil
			}
			return b, nil
		}, checkedread.ErrShort},
		{"one bad read", func(n int, b []byte) ([]byte, error) {
			if n == 1 {
				return flipped(b), nil
			}
			return b, nil
		}, checkedread.ErrChecksum},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, 1, 5000)
			in := f.held(uid(1))
			s, _ := f.stores()
			sc := primaryScript(s, c.script)
			rerr, merr := readChecked(f, s, in)
			if !errors.Is(rerr, c.want) || merr != nil {
				t.Fatalf("the read: %v, its record: %v; want %v and no record error", rerr, merr, c.want)
			}
			if n := sc.asked(); n != 2 {
				t.Errorf("the primary was read %d times, want the read and one confirming read", n)
			}
			if got := findings(t, f); len(got) != 0 {
				t.Errorf("findings hold after a read that was not damage: %+v", got)
			}
			if f.held(uid(1)).Damaged {
				t.Error("the instance is marked after a read of an object that is whole")
			}
		})
	}
	t.Run("client stops reading", func(t *testing.T) {
		f := newFixture(t, 1, 5000)
		in := f.held(uid(1))
		s, _ := f.stores()
		sc := primaryScript(s, func(_ int, b []byte) ([]byte, error) { return b, nil })
		o, err := s.Open(f.ctx, checkedread.InstanceObject(in, f.seriesUID, f.path), in.Offset, in.Length)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = o.Body.Close() }()
		sum := in.ArchivedSHA256
		gone := errors.New("the client went away")
		_, err = checkedread.CopyChecked(o.Body, in.Length, &sum, [2][]byte{make([]byte, 1024), make([]byte, 1024)},
			func([]byte) error { return gone })
		if !errors.Is(err, gone) || checkedread.Mismatched(err) {
			t.Fatalf("the read of a client that left: %v, want its own error and no mismatch", err)
		}
		if merr := s.Mismatch(f.ctx, o, err); merr != nil || sc.asked() != 1 {
			t.Errorf("Mismatch of it: %v after %d reads, want nil and the one read", merr, sc.asked())
		}
		if got := findings(t, f); len(got) != 0 {
			t.Errorf("findings hold after a client left: %+v", got)
		}
	})
}

// TestRepeatedReadsOfDamagedPrimaryRecordOnce guards a hot damaged object:
// readers that all hold the catalog's row from before the first record each
// find the difference, and still leave one finding, one mark, and no
// confirming read after the first.
func TestRepeatedReadsOfDamagedPrimaryRecordOnce(t *testing.T) {
	f := newFixture(t, 1, 5000)
	stale := f.held(uid(1))
	s, _ := f.stores()
	sc := primaryScript(s, func(_ int, b []byte) ([]byte, error) { return flipped(b), nil })
	const reads = 4
	for i := range reads {
		if rerr, merr := readChecked(f, s, stale); !errors.Is(rerr, checkedread.ErrChecksum) || merr != nil {
			t.Fatalf("read %d: %v, record: %v", i, rerr, merr)
		}
	}
	if n := sc.asked(); n != reads+1 {
		t.Errorf("the primary was read %d times for %d reads, want %d: one confirming read in all", n, reads, reads+1)
	}
	if got := findings(t, f); len(got) != 1 {
		t.Errorf("%d findings hold after %d reads, want one", len(got), reads)
	}
	marks, err := f.p.DamagedInstances(f.ctx, []string{stale.SOPInstanceUID})
	if err != nil || len(marks) != 1 {
		t.Errorf("the marks are %v, %v; want one", marks, err)
	}
}

// TestReadOfReplacedKeyRecordsNothing guards a read of an object whose key
// the catalog no longer holds for the instance (a correction published a new
// revision after the reader read the row): its difference says nothing of
// the instance now, and nothing is recorded or read again.
func TestReadOfReplacedKeyRecordsNothing(t *testing.T) {
	f := newFixture(t, 1, 5000)
	in := f.held(uid(1))
	s, _ := f.stores()
	sc := primaryScript(s, func(_ int, b []byte) ([]byte, error) { return flipped(b), nil })
	checkedread.UseReplicas(s, staleCatalog{f.p})
	rerr, merr := readChecked(f, s, in)
	if !errors.Is(rerr, checkedread.ErrChecksum) || merr != nil {
		t.Fatalf("the read: %v, record: %v", rerr, merr)
	}
	if got := findings(t, f); len(got) != 0 || sc.asked() != 1 {
		t.Errorf("a replaced key: %d findings, %d reads; want none and the one read", len(got), sc.asked())
	}
}

// stalling is a storage whose reads answer the object's bytes changed, and
// whose second read (the first read's confirm) waits, after saying so on
// entered, until release is closed, or until its context ends.
type stalling struct {
	blob.Store
	*stall
}

// stall is what every opening of a stalling storage shares.
type stall struct {
	mu      sync.Mutex
	reads   int
	entered chan struct{}
	release chan struct{}
}

// Read answers as stalling says.
func (s *stalling) Read(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	s.mu.Lock()
	s.reads++
	n := s.reads
	s.mu.Unlock()
	rc, err := s.Store.Read(ctx, key, offset, length)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		return nil, err
	}
	if n == 2 {
		s.entered <- struct{}{}
		select {
		case <-s.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return io.NopCloser(bytes.NewReader(flipped(b))), nil
}

// asked returns how many reads the storage served.
func (s *stall) asked() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

// primaryStall makes the fixture's "main" storage stall as stalling says.
func primaryStall(s *checkedread.Stores) *stall {
	st := &stall{entered: make(chan struct{}, 4), release: make(chan struct{})}
	checkedread.WrapStores(s, func(name string, b blob.Store) blob.Store {
		if name != "main" {
			return b
		}
		return &stalling{Store: b, stall: st}
	})
	return st
}

// mismatchAtOnce reads the instance, hands its mismatch to Mismatch, and
// fails the test unless Mismatch returns within a few seconds, whatever the
// confirming read does meanwhile.
func mismatchAtOnce(t *testing.T, f *fixture, s *checkedread.Stores, in tenant.SeriesInstance) {
	t.Helper()
	_, o, err := readAll(f.ctx, s, checkedread.InstanceObject(in, f.seriesUID, f.path), in)
	if !errors.Is(err, checkedread.ErrChecksum) {
		t.Fatalf("the read: %v, want a checksum mismatch", err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Mismatch(f.ctx, o, err) }()
	select {
	case merr := <-done:
		if merr != nil {
			t.Fatalf("Mismatch: %v", merr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Mismatch waited for the confirming read; the reader that found the damage is held while a whole object is read again")
	}
}

// TestMismatchDoesNotWaitForTheConfirm guards the reader that found a
// primary's object wrong: Mismatch returns at once while the confirming read
// is still reading, so a download is cut, a read's slot is given back and a
// sender's peer is answered without waiting; the confirm then records the
// damage on its own.
func TestMismatchDoesNotWaitForTheConfirm(t *testing.T) {
	f := newFixture(t, 1, 5000)
	in := f.held(uid(1))
	s, _ := f.stores()
	st := primaryStall(s)
	mismatchAtOnce(t, f, s, in)
	select {
	case <-st.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("no confirming read began")
	}
	if got := findings(t, f); len(got) != 0 {
		t.Fatalf("findings hold before the confirming read ended: %+v", got)
	}
	close(st.release)
	checkedread.SettleConfirms(f.counts)
	if got := findings(t, f); len(got) != 1 || !f.held(uid(1)).Damaged {
		t.Errorf("after the confirming read: %d findings, marked %v; want the one finding and the mark", len(got), f.held(uid(1)).Damaged)
	}
}

// TestConfirmsAreBounded guards the bound on confirming reads at once: with
// MaxConfirms of other objects under way, a read found wrong is not read
// again and records nothing, and once they end the next read's is.
func TestConfirmsAreBounded(t *testing.T) {
	f := newFixture(t, 1, 5000)
	in := f.held(uid(1))
	s, _ := f.stores()
	sc := primaryScript(s, func(_ int, b []byte) ([]byte, error) { return flipped(b), nil })
	release := checkedread.HoldConfirms(f.counts)
	mismatchAtOnce(t, f, s, in)
	release()
	checkedread.SettleConfirms(f.counts)
	if n, got := sc.asked(), findings(t, f); n != 1 || len(got) != 0 {
		t.Fatalf("with every confirm taken: %d reads, %d findings; want the one read and none", n, len(got))
	}
	if rerr, merr := readChecked(f, s, in); !errors.Is(rerr, checkedread.ErrChecksum) || merr != nil {
		t.Fatalf("the read: %v, record: %v", rerr, merr)
	}
	if n, got := sc.asked(), findings(t, f); n != 3 || len(got) != 1 {
		t.Errorf("once the confirms ended: %d reads, %d findings; want 3 and one", n, len(got))
	}
}

// TestStopEndsAConfirm guards the server's stop: Stop ends a confirming read
// under way, which records nothing, and returns once it has; a read found
// wrong after Stop is not read again, whether a confirm ran before it or
// none had.
func TestStopEndsAConfirm(t *testing.T) {
	f := newFixture(t, 1, 5000)
	in := f.held(uid(1))
	s, _ := f.stores()
	st := primaryStall(s)
	mismatchAtOnce(t, f, s, in)
	select {
	case <-st.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("no confirming read began")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := f.counts.Stop(ctx); err != nil {
		t.Fatalf("Stop with a confirm under way: %v", err)
	}
	if got := findings(t, f); len(got) != 0 {
		t.Errorf("a confirm Stop ended recorded %+v", got)
	}
	mismatchAtOnce(t, f, s, in)
	checkedread.SettleConfirms(f.counts)
	if n := st.asked(); n != 3 {
		t.Errorf("the primary was read %d times, want the two reads and the one confirm Stop ended", n)
	}
	t.Run("before any confirm", func(t *testing.T) {
		f := newFixture(t, 1, 5000)
		in := f.held(uid(1))
		s, _ := f.stores()
		sc := primaryScript(s, func(_ int, b []byte) ([]byte, error) { return flipped(b), nil })
		if err := f.counts.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		mismatchAtOnce(t, f, s, in)
		checkedread.SettleConfirms(f.counts)
		if n, got := sc.asked(), findings(t, f); n != 1 || len(got) != 0 {
			t.Errorf("a read found wrong after Stop: %d reads, %d findings; want the one read and none", n, len(got))
		}
	})
}
