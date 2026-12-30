// SPDX-License-Identifier: Apache-2.0

package send

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/network"
)

// oversizedAnswerer stands in front of a DICOM peer at addr and passes the
// association through, but answers the first message the peer sends after
// it (the C-ECHO-RSP) with a response that announces a data set and then
// sends size bytes of one, as a broken or hostile peer could. It returns
// the address to call it at.
func oversizedAnswerer(t *testing.T, addr string, size int) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() { _ = ln.Close(); wg.Wait() })
	cmd, err := network.EncodeCommandDataset(network.BuildCFindRSP(1, network.VerificationSOPClassUID, network.StatusPending, true))
	if err != nil {
		t.Fatal(err)
	}
	head, err := (&network.PDataTF{PDVItems: []network.PDVItem{{PresentationContextID: 1, IsCommand: true, IsLast: true, Data: cmd}}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	const chunk = 16000
	body, err := (&network.PDataTF{PDVItems: []network.PDVItem{{PresentationContextID: 1, Data: make([]byte, chunk)}}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			peer, err := net.Dial("tcp", addr)
			if err != nil {
				_ = client.Close()
				continue
			}
			wg.Add(2)
			go func() { defer wg.Done(); _, _ = io.Copy(peer, client); _ = peer.Close() }()
			go func() {
				defer wg.Done()
				defer func() { _ = client.Close() }()
				var h [6]byte
				for {
					if _, err := io.ReadFull(peer, h[:]); err != nil {
						return
					}
					pdu := make([]byte, binary.BigEndian.Uint32(h[2:]))
					if _, err := io.ReadFull(peer, pdu); err != nil {
						return
					}
					if h[0] != 0x04 {
						if _, err := client.Write(append(h[:], pdu...)); err != nil {
							return
						}
						continue
					}
					if _, err := client.Write(head); err != nil {
						return
					}
					for sent := 0; sent < size; sent += chunk {
						if _, err := client.Write(body); err != nil {
							return
						}
					}
					return
				}
			}()
		}
	}()
	return ln.Addr().String()
}

// TestAnOversizedAnswerIsAborted guards the bound on what a peer sends back
// on an association made as a sender (maxAnswerDataSet): a peer that
// answers a C-ECHO with a response announcing a data set and sends 128 MiB
// of it fails the test of the sender once 16 MiB have arrived, and the
// server's heap stays well under what the peer sent (66 MiB measured with
// the race detector off; 392 MiB with no bound).
func TestAnOversizedAnswerIsAborted(t *testing.T) {
	f := newFixture(t)
	f.inst.plain = true
	row := f.addDIMSE("liar", oversizedAnswerer(t, startPeer(t, &dimsePeer{}), 128<<20))
	s := f.start(f.config())
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	stop := heapPeak()
	steps, err := s.TestSender(ctx, "lab", row)
	peak := stop()
	if err != nil {
		t.Fatal(err)
	}
	got := stepsOf(steps)
	if !strings.Contains(got, "associate=passed") || !strings.Contains(got, "request=failed") {
		t.Errorf("steps %s, want the association made and the request failed", got)
	}
	if peak > 100<<20 {
		t.Errorf("the heap grew by %d MiB for a peer's 128 MiB answer, want it well under what the peer sent", peak>>20)
	}
	t.Logf("steps %s; the heap grew by at most %d MiB", got, peak>>20)
}

// heapPeak samples the heap in use while it runs, until the returned stop
// is called, and stop returns the highest it saw above where it began.
// While it samples, the collector runs once the heap has grown by 5% (not
// the default 100%), so what it sees is the memory held, not garbage a
// loaded machine has not collected yet.
func heapPeak() (stop func() uint64) {
	gcPercent := debug.SetGCPercent(5)
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	base := m.HeapAlloc
	var peak atomic.Uint64
	done, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > base && m.HeapAlloc-base > peak.Load() {
				peak.Store(m.HeapAlloc - base)
			}
			select {
			case <-done:
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()
	return func() uint64 {
		close(done)
		<-finished
		debug.SetGCPercent(gcPercent)
		return peak.Load()
	}
}
