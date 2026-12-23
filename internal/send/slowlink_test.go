// SPDX-License-Identifier: Apache-2.0

package send

import (
	"io"
	"net"
	"net/http/httptest"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// The slow link of these tests, and why it is not slower. The sender sees
// a peer's progress only as its own writes are taken by its kernel, so
// what the kernel holds when the last byte is written still has to cross
// the link before the peer can answer, and that time counts against the
// response timeout. On Linux the socket's send buffer grows on its own up
// to net.ipv4.tcp_wmem's largest value, 4 MiB by default, and over loopback
// (an MSS of 64 KiB) it starts near 2.6 MiB: at 512 KiB/s that is five
// seconds, the whole response timeout, and the C-STORE failed for want of
// an answer on every attempt, so the job never ended. At slowRate the most
// a Linux kernel holds, with what the proxy's own small read buffer holds,
// crosses in about two seconds, well inside the timeout, while the
// instance still takes twice the timeout to cross.
const (
	// slowRate is the link's rate in bytes a second.
	slowRate = 2 << 20
	// slowLinkBuffer is the proxy's receive buffer for the client: the
	// link holds little of its own, as a slow line does.
	slowLinkBuffer = 64 << 10
	// slowTimeout is the senders' response timeout, the least allowed.
	slowTimeout = tenant.MinResponseTimeout
	// slowInstance is the instance sent over the link: twice the response
	// timeout at slowRate.
	slowInstance = 2 * int64(slowTimeout/time.Second) * slowRate
	// deepRate is a link slow enough that a kernel's unbounded send buffer
	// (a few MiB) would take longer than slowTimeout to cross it, as on a
	// slow wide-area line; deepInstance takes twice the timeout to cross.
	deepRate     = 256 << 10
	deepInstance = 2 * int64(slowTimeout/time.Second) * deepRate
)

// startThrottle starts a TCP proxy to target on a loopback port that passes
// what the client sends at rate bytes a second, steadily, as a slow link
// does, and what the peer sends back at once.
func startThrottle(t *testing.T, target string, rate int) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			up, err := net.Dial("tcp", target)
			if err != nil {
				_ = c.Close()
				continue
			}
			// What the proxy's kernel takes from the client before the
			// proxy reads it is on the link but not yet across: kept small,
			// so the client's writes follow what crosses.
			_ = c.(*net.TCPConn).SetReadBuffer(slowLinkBuffer)
			mu.Lock()
			conns = append(conns, c, up)
			mu.Unlock()
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, _ = io.Copy(c, up)
			}()
			go func() {
				defer wg.Done()
				// Paced by the time passed, not by the ticks counted: a
				// ticker drops the ticks a busy machine misses, which made
				// the link several times slower than its rate on a shared
				// runner under the race detector.
				const ticks = 50
				buf := make([]byte, 4*rate/ticks)
				tick := time.NewTicker(time.Second / ticks)
				defer tick.Stop()
				start, passed := time.Now(), 0
				for range tick.C {
					allowed := min(int(time.Since(start).Seconds()*float64(rate))-passed, len(buf))
					if allowed <= 0 {
						continue
					}
					n, err := c.Read(buf[:allowed])
					passed += n
					if n > 0 {
						if _, werr := up.Write(buf[:n]); werr != nil {
							return
						}
					}
					if err != nil {
						_ = up.(*net.TCPConn).CloseWrite()
						return
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		mu.Lock()
		for _, c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	return l.Addr().String()
}

// waitSlow waits for the job to end, or for its first failed attempt, and
// fails the test unless it ended done with none: an attempt that fails on
// a slow link fails every time, so the test ends at the first rather than
// waiting out the bound on the retries, and names its reason.
func waitSlow(t *testing.T, f *fixture, s *Supervisor, rec *recording, id string) {
	t.Helper()
	j := f.waitJob(s, id, 3*time.Minute, func(j tenant.Job) bool {
		_, failed := rec.counts()
		return ended(j) || failed > 0
	})
	if why := rec.failedReasons(); j.State != tenant.JobDone || len(why) != 0 {
		t.Errorf("job %s %+v with failed attempts %q, want done with none", j.State, j.Counts, why)
	}
}

// TestSlowSteadyLinksComplete guards that a peer that is slow but keeps
// taking bytes is never cut, whatever an instance's size: a stall, not a
// total, ends a send. An instance that takes twice the response timeout
// to cross a slow link (slowInstance at slowRate) is sent by C-STORE and
// by STOW-RS, and two instances of 2 MiB on two associations sharing the
// sender's 256 KiB/s are both sent; no attempt fails.
func TestSlowSteadyLinksComplete(t *testing.T) {
	big := generated(t, 1, slowInstance)
	two := generated(t, 2, 2<<20)
	t.Run("dimse", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		peer := &dimsePeer{hash: true}
		f.archive("stu-1", seriesFiles{"mr", big})
		f.addDIMSE("peer", startThrottle(t, startPeer(t, peer), slowRate), func(s *tenant.Sender) { s.ResponseTimeout = slowTimeout })
		rec := f.record()
		job := f.createJob("peer", "stu-1")
		waitSlow(t, f, f.start(f.config()), rec, job.ID)
	})
	t.Run("stow", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.inst.plain = true
		peer := &webPeer{}
		peer.t, peer.parts, peer.count = t, map[string][]byte{}, map[string]int{}
		srv := httptest.NewServer(peer)
		t.Cleanup(srv.Close)
		f.archive("stu-1", seriesFiles{"mr", big})
		f.addStow("pacs", "http://"+startThrottle(t, srv.Listener.Addr().String(), slowRate)+"/dicom-web", func(s *tenant.Sender) {
			s.STOW.Authentication, s.STOW.SealedCredential = tenant.StowAuthNone, nil
			s.ResponseTimeout = slowTimeout
		})
		rec := f.record()
		job := f.createJob("pacs", "stu-1")
		waitSlow(t, f, f.start(f.config()), rec, job.ID)
	})
	// A link slower than the kernel's own send buffer crosses within the
	// response timeout: at deepRate the bytes a kernel would hold unsent at
	// the last write take longer than the timeout to cross, so the peer
	// could not answer in time unless the connection keeps that backlog
	// small (dialer.LowWater). Sent by C-STORE and by STOW-RS alike. Only
	// on Linux: its send buffer grows on its own to a few MiB, so without
	// the bound the backlog is deep, and the bound holds it; another system
	// is left its own buffer (lowwater_other.go), and a test there would
	// prove nothing of the bound.
	deepOnly := func(t *testing.T) {
		t.Helper()
		if runtime.GOOS != "linux" {
			t.Skip("the deep backlog and its bound are Linux's: another system keeps its own send buffer, which TCP_NOTSENT_LOWAT does not bound")
		}
	}
	deep := generated(t, 1, deepInstance)
	t.Run("dimse deep backlog", func(t *testing.T) {
		deepOnly(t)
		t.Parallel()
		f := newFixture(t)
		peer := &dimsePeer{hash: true}
		f.archive("stu-1", seriesFiles{"mr", deep})
		f.addDIMSE("peer", startThrottle(t, startPeer(t, peer), deepRate), func(s *tenant.Sender) { s.ResponseTimeout = slowTimeout })
		rec := f.record()
		job := f.createJob("peer", "stu-1")
		waitSlow(t, f, f.start(f.config()), rec, job.ID)
	})
	t.Run("stow deep backlog", func(t *testing.T) {
		deepOnly(t)
		t.Parallel()
		f := newFixture(t)
		f.inst.plain = true
		peer := &webPeer{}
		peer.t, peer.parts, peer.count = t, map[string][]byte{}, map[string]int{}
		srv := httptest.NewServer(peer)
		t.Cleanup(srv.Close)
		f.archive("stu-1", seriesFiles{"mr", deep})
		f.addStow("pacs", "http://"+startThrottle(t, srv.Listener.Addr().String(), deepRate)+"/dicom-web", func(s *tenant.Sender) {
			s.STOW.Authentication, s.STOW.SealedCredential = tenant.StowAuthNone, nil
			s.ResponseTimeout = slowTimeout
		})
		rec := f.record()
		job := f.createJob("pacs", "stu-1")
		waitSlow(t, f, f.start(f.config()), rec, job.ID)
	})
	t.Run("shared rate", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		peer := &dimsePeer{hash: true}
		f.archive("stu-1", seriesFiles{"a", two[:1]}, seriesFiles{"b", two[1:]})
		f.addDIMSE("peer", startPeer(t, peer), func(s *tenant.Sender) {
			s.ResponseTimeout = 5 * time.Second
			s.MaxAssociations = 2
			s.MaxBytesPerSecond = 256 << 10
		})
		rec := f.record()
		job := f.createJob("peer", "stu-1")
		waitSlow(t, f, f.start(f.config()), rec, job.ID)
	})
}
