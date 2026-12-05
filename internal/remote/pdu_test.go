// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/version"
)

// TestRetrieveProposesTheArchivesPDULength guards the maximum PDU length
// the client of a remote node proposes (PS3.8 D.1): the archive's one value,
// version.MaxPDULength, which a sender and a listener offer too, not a
// figure of its own. A bare listener reads the A-ASSOCIATE-RQ.
func TestRetrieveProposesTheArchivesPDULength(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	proposed := make(chan uint32, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		if pdu, err := network.DecodePDU(c); err == nil {
			if rq, ok := pdu.(*network.AssociateRQ); ok {
				proposed <- rq.UserInformation.MaxPDULength
			}
		}
	}()
	n := tenant.Node{Name: "peer", Type: tenant.NodeDIMSE, Receiver: "scanner",
		DIMSE: tenant.DIMSENode{Host: "127.0.0.1", Port: 104, CalledAETitle: "PEER", CallingAETitle: "NOPACS"}}.Normalize()
	n.ConnectTimeout, n.ResponseTimeout = 2*time.Second, 2*time.Second
	c, err := New(Config{Node: n, Dial: func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = c.Echo(ctx) // the listener closes without answering; only the request matters
	select {
	case got := <-proposed:
		if got != version.MaxPDULength {
			t.Errorf("proposed a maximum PDU length of %d, want %d", got, version.MaxPDULength)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no association request reached the listener")
	}
}
