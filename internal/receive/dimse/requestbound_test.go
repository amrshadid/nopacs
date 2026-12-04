// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/network"
)

// TestALargeQueryIsAbortedNotRead guards the bound on a request that is
// not a store (a C-FIND identifier, PS3.4 C.4.1): a caller admitted only to query
// sends a C-FIND whose identifier is 256 MiB. The DICOM library reads such
// a data set whole into memory before the query sees it, and the store
// bound, twice the receiver's largest file, is gigabytes; the listener's
// own bound for other requests makes the library abort the association
// once 16 MiB have arrived, so the server's heap stays near where it began
// instead of growing by the identifier's size, and no answer comes.
func TestALargeQueryIsAbortedNotRead(t *testing.T) {
	if testing.Short() {
		t.Skip("opens a port; left out under -short")
	}
	l, _ := endlessListener(t, time.Minute)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	var conn net.Conn
	scu := network.NewSCU(network.SCUConfig{CallingAE: "VIEWER", CalledAE: "ARCHIVE", Logger: slog.New(slog.DiscardHandler),
		DialFunc: func(ctx context.Context) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, "tcp", l.Addr())
			conn = c
			return c, err
		}})
	if err := scu.Associate(ctx, []network.PresentationContextItem{{ID: 1, AbstractSyntax: network.StudyRootQueryRetrieveFind,
		TransferSyntaxes: []string{network.ImplicitVRLittleEndianUID}}}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	cmd, err := network.EncodeCommandDataset(network.BuildCFindRQ(1, network.StudyRootQueryRetrieveFind, 0))
	if err != nil {
		t.Fatal(err)
	}
	pdu, err := (&network.PDataTF{PDVItems: []network.PDVItem{{PresentationContextID: 1, IsCommand: true, IsLast: true, Data: cmd}}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	stop := heapPeak()
	if _, err := conn.Write(pdu); err != nil {
		t.Fatal(err)
	}
	var sending sync.WaitGroup
	sending.Add(1)
	go func() {
		defer sending.Done()
		sendRawDataSet(conn, 1, 256<<20)
	}()
	first, err := firstPDU(conn, 30*time.Second)
	peak := stop()
	_ = conn.Close()
	sending.Wait()
	if peak > 64<<20 {
		t.Errorf("the server's heap grew by %d MiB for a 256 MiB identifier, want it held near the 16 MiB bound", peak>>20)
	}
	switch {
	case err != nil && !errors.Is(err, io.EOF) && !isReset(err):
		t.Fatalf("no A-ABORT and no close within 30 s: %v", err)
	case err == nil && first != 0x07:
		t.Fatalf("the listener answered with a PDU of type %02X, want an A-ABORT (07)", first)
	}
	t.Logf("the association ended (first PDU %02X, %v); the heap grew by at most %d MiB", first, err, peak>>20)
}

// sendRawDataSet writes size bytes of data set on contextID to conn, as
// P-DATA-TF PDUs built once, so that the sender's own allocations do not
// count against the server's heap. A failed write ends it.
func sendRawDataSet(conn net.Conn, contextID byte, size int) {
	const chunk = 16000
	pdu := func(last bool) []byte {
		b, _ := (&network.PDataTF{PDVItems: []network.PDVItem{{PresentationContextID: contextID, IsLast: last, Data: make([]byte, chunk)}}}).Encode()
		return b
	}
	middle, end := pdu(false), pdu(true)
	for sent := chunk; sent < size; sent += chunk {
		if _, err := conn.Write(middle); err != nil {
			return
		}
	}
	_, _ = conn.Write(end)
}

// firstPDU returns the type of the first PDU the peer sends on conn, or
// the error that ended the wait for it.
func firstPDU(conn net.Conn, wait time.Duration) (byte, error) {
	if err := conn.SetReadDeadline(time.Now().Add(wait)); err != nil {
		return 0, err
	}
	var head [1]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return 0, err
	}
	return head[0], nil
}

// isReset reports whether err is a connection the peer reset or closed
// while this side was reading, which an abort can be seen as.
func isReset(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && !op.Timeout()
}

// heapPeak samples the heap in use while it runs, until the returned stop
// is called, and stop returns the highest it saw above where it began.
// While it samples, the collector runs once the heap has grown by 5% (not
// the default 100%), so what it sees is the memory held rather than garbage
// not yet collected: the bytes a growing buffer leaves behind each time it
// is copied, which a collector slowed by other work on the machine let
// pile up to four times the bound in one run. A request read whole is held,
// not garbage, and is seen in full either way.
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
