// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// slackFileBytes is the pixel data of each file the slack tests send; the
// receiver's largest file is set to the size of the file it makes.
const slackFileBytes = 64 << 10

// gatedBody is a body that reads nothing until its gate is closed, so a
// file stays admitted (counted by the quota) and not yet landed: the state
// of a store in flight.
type gatedBody struct {
	gate <-chan struct{}
	r    io.Reader
}

// Read waits for the gate, then reads the file.
func (g *gatedBody) Read(p []byte) (int, error) {
	<-g.gate
	return g.r.Read(p)
}

// quotaOvershoot sends n files at once to a tenant that already holds
// two files and whose bytes bound is passed by the third, every file the
// size of the receiver's largest, all admitted before any has landed. It
// returns the bytes the tenant holds past its bound once everything has
// landed and been archived, the receiver's largest file, and how many of
// the n files were taken.
func quotaOvershoot(t testing.TB, n int) (over, largest int64, taken int) {
	t.Helper()
	g := newGenerator(t)
	_, largest = g.File(0, slackFileBytes)
	// Two files fit, the third passes the bound: the first admission that
	// sees the use below it lets every file in flight through.
	bound := 3*largest - 1
	r := newQuotaRigWith(t, tenant.QuotaBounds{Bytes: bound, WarnPercent: 90}, envOptions{maxFileBytes: largest})
	for i := range 2 {
		body, _ := g.File(i, slackFileBytes)
		r.sendReader(body)
	}
	r.settleFiles(2)
	// The use is read again by the next admission, counting the two.
	r.clock.Advance(HeaderLimitInterval + time.Millisecond)

	gate := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	for i := range n {
		body, _ := g.File(2+i, slackFileBytes)
		wg.Add(1)
		go func() {
			defer wg.Done()
			out := r.p.Accept(r.ctx, Arrival{Receiver: "dimse", Body: &gatedBody{gate: gate, r: body},
				Caller: tenant.Caller{CallingAETitle: "SCANNER", Address: "192.0.2.7:40000"}})
			if out.Status == Received {
				mu.Lock()
				taken++
				mu.Unlock()
			}
		}()
	}
	// Every file in flight is admitted before the first lands.
	deadline := time.Now().Add(time.Minute)
	for {
		if files, _ := r.p.admittedForQuota(); files >= int64(n) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d files were admitted", func() int64 { f, _ := r.p.admittedForQuota(); return f }(), n)
		}
		time.Sleep(time.Millisecond)
	}
	close(gate)
	wg.Wait()
	r.settleFiles(2 + taken)
	return r.use().Bytes() - bound, largest, taken
}

// TestQuotaBytesBoundSlack guards the stated slack of a bytes bound: with
// n stores in flight when the bound is reached, each file at most the
// receiver's largest, the tenant ends at most n files of that size past
// the bound, however many are sent. It runs at the default number of
// workers and at four times that, and the file that arrives afterwards is
// refused.
func TestQuotaBytesBoundSlack(t *testing.T) {
	for _, n := range []int{DefaultWorkers, 4 * DefaultWorkers} {
		over, largest, taken := quotaOvershoot(t, n)
		if over <= 0 {
			t.Errorf("%d in flight: the bound was not passed (over %d), the test does not reach the slack", n, over)
		}
		if limit := int64(n) * largest; over > limit {
			t.Errorf("%d in flight: the tenant ended %d bytes past its bound, more than %d files of %d bytes", n, over, n, largest)
		}
		if taken != n {
			t.Errorf("%d in flight: %d files taken, want all admitted before the bound was seen", n, taken)
		}
		t.Logf("%d in flight, files of %d bytes: %d bytes past the bound (%.2f files)", n, largest, over, float64(over)/float64(largest))
	}
}

// useStore is a store whose use is a count of rows, to drive the gate
// without a database: a read can run a function before taking the count,
// the moment a row is written while a read is in flight.
type useStore struct {
	tenant.Pipeline
	mu     sync.Mutex
	rows   int64
	during func()
}

// QuotaUse returns the rows written so far, running the hook first.
func (s *useStore) QuotaUse(context.Context) (tenant.QuotaUse, error) {
	s.mu.Lock()
	hook := s.during
	s.during = nil
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return tenant.QuotaUse{HeldInstances: s.rows}, nil
}

// TestQuotaDoubleCountClears guards how long a file counts twice: its row
// is written while a read of the use is in flight, so that read counts the
// row and the gate still holds the file, and the admission is refused early. The refusal lasts until the next read of the use, at most
// HeaderLimitInterval later, and then the file counts once.
func TestQuotaDoubleCountClears(t *testing.T) {
	clock := &fakeClock{now: t0}
	store := &useStore{}
	bounds := tenant.QuotaBounds{Instances: 2, WarnPercent: 90}
	p := &Pipeline{store: store, cfg: Config{Clock: clock,
		Quota: func(context.Context) (tenant.QuotaBounds, error) { return bounds, nil }}}
	ctx := context.Background()

	a, why := p.admitQuota(ctx)
	if why != "" {
		t.Fatalf("the first file was refused for %q", why)
	}
	// The second admission reads the use. While it reads, the first file's
	// row is written: the read counts it, and the stamp is after the read's
	// clock, so the gate keeps holding it.
	clock.Advance(HeaderLimitInterval + time.Millisecond)
	store.mu.Lock()
	store.during = func() {
		store.mu.Lock()
		store.rows++
		store.mu.Unlock()
		a.written()
	}
	store.mu.Unlock()
	// One row, and the file held for it: counted twice, so a bound of two
	// is reached with one file stored.
	if _, why := p.admitQuota(ctx); why != ReasonOverQuota {
		t.Fatalf("the file after a double count answered %q, want %q (an early refusal)", why, ReasonOverQuota)
	}
	// Still inside the interval: the cached use is kept, so it stays refused.
	clock.Advance(HeaderLimitInterval / 2)
	if _, why := p.admitQuota(ctx); why != ReasonOverQuota {
		t.Fatalf("inside the interval the file answered %q, want %q", why, ReasonOverQuota)
	}
	// Past it, the next read counts the row and the gate lets the file go.
	clock.Advance(HeaderLimitInterval/2 + time.Millisecond)
	c, why := p.admitQuota(ctx)
	if why != "" {
		t.Fatalf("a read after the interval still refuses (%q): the double count never clears", why)
	}
	c.release()
	if files, _ := p.admittedForQuota(); files != 0 {
		t.Errorf("after the clear the gate holds %d files, want none", files)
	}
}
