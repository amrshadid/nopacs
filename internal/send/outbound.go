package send

import (
	"context"
	"crypto/tls"
	"errors"
	"net"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/version"
)

// maxPDUSize is the largest PDU the sender proposes on every association it
// opens, for a send job and for the associations Outbound describes. The
// library's default of 16 KiB cuts a data set into many small PDUs and slows
// a transfer over a link with latency (PS3.8 9.3.1 negotiates the limit
// down to what the peer accepts, so proposing more costs nothing).
const maxPDUSize = 128 << 10

// Outbound returns how an association to the peer of the tenant's DIMSE
// sender row is made when another service than a send job opens it, such
// as a C-MOVE a receiver answers by sending to that sender (PS3.4 C.4.2):
// as the sender sends, so nothing goes out as the receiver or to an address
// the caller named. The called and calling AE titles are the sender's
// (PS3.8 9.3.2); the connection is made by Dial, which resolves the host
// once and connects only to an address sender.destinations allows, makes
// the TLS handshake the sender's TLS files ask for, cuts a write that makes
// no progress within the response timeout, and paces what is written under
// the sender's rate, shared with its own jobs while the supervisor runs it;
// the timeouts are the sender's. A stow sender is refused: a C-MOVE goes to
// DIMSE peers only.
func (s *Supervisor) Outbound(tenantName string, row tenant.Sender) (*network.OutboundTarget, error) {
	if row.Type != tenant.SenderDIMSE {
		return nil, errors.New("send: a stow sender takes no association")
	}
	d := row.DIMSE
	rate := s.rateOf(tenantName, row)
	dial := func(ctx context.Context) (net.Conn, error) {
		nd := &net.Dialer{Timeout: row.ConnectTimeout}
		raw, err := s.dial(ctx, d.Host, d.Port, nd, nil)
		if err != nil {
			return nil, err
		}
		var conn net.Conn = &stallConn{Conn: raw, timeout: row.ResponseTimeout}
		if d.TLS != nil {
			cfg, err := tlsConfig(s.cfg.TLSDir(tenantName), d.TLS, d.Host)
			if err != nil {
				_ = raw.Close()
				return nil, err
			}
			tc := tls.Client(conn, cfg)
			hctx, cancel := context.WithTimeout(ctx, row.ConnectTimeout)
			defer cancel()
			if err := tc.HandshakeContext(hctx); err != nil {
				_ = raw.Close()
				return nil, err
			}
			conn = tc
		}
		return &pacedConn{Conn: conn, rate: rate}, nil
	}
	cfg := networkOf(row)
	return &network.OutboundTarget{CalledAE: d.CalledAETitle, CallingAE: d.CallingAETitle, Dial: dial, Network: &cfg}, nil
}

// maxAnswerDataSet bounds a data set the peer sends on an association made
// as a sender. The library holds such a data set whole in memory while it
// arrives, and to it no bound is no limit at all. What comes back on these
// associations (a C-STORE-RSP, a C-ECHO-RSP, an N-EVENT-REPORT-RSP) carries
// no data set in practice, so 16 MiB, the bound the receivers put on every
// request other than a store, is far past any real one, and a peer that
// sends more is aborted before it can fill the server's memory.
const maxAnswerDataSet = 16 << 20

// networkOf returns the network settings of every association made as the
// sender row: its timeouts, the PDU size the sender proposes, the bound on
// what the peer sends back (maxAnswerDataSet), and the archive's own
// implementation identity (PS3.7 D.3.3.2), so the peer is told which
// program is speaking rather than the DICOM library's name.
func networkOf(row tenant.Sender) network.NetworkConfig {
	return network.NetworkConfig{ARTIMTimeout: row.ConnectTimeout, DIMSETimeout: row.ResponseTimeout, NetworkTimeout: row.ConnectTimeout,
		MaxPDUSize: maxPDUSize, MaxDataSetSize: maxAnswerDataSet, ImplementationClassUID: version.ImplementationClassUID,
		ImplementationVersionName: version.ImplementationVersionName()}
}

// rateOf returns the rate bound of the tenant's sender: the one its own
// jobs share when the supervisor runs it, so the two together keep to it,
// or a bound of its own at the row's rate otherwise.
func (s *Supervisor) rateOf(tenantName string, row tenant.Sender) *rateLimit {
	s.mu.Lock()
	t := s.tenants[tenantName]
	s.mu.Unlock()
	if t != nil {
		t.mu.Lock()
		sr := t.senders[row.Name]
		t.mu.Unlock()
		if sr != nil {
			return &sr.rate
		}
	}
	r := &rateLimit{}
	r.setRate(row.MaxBytesPerSecond)
	return r
}

// pacedConn writes under a rate bound: each write waits until its bytes
// fit the budget, so an association's data sets go no faster than the
// sender's rate. Reads are not paced.
type pacedConn struct {
	net.Conn
	rate *rateLimit
}

// Write waits for the bytes to fit the rate, then writes them, a piece at a
// time so one large write does not take the whole budget at once.
func (c *pacedConn) Write(b []byte) (int, error) {
	written := 0
	for written < len(b) {
		end := min(len(b), written+stallChunk)
		if err := c.rate.wait(context.Background(), end-written); err != nil {
			return written, err
		}
		n, err := c.Conn.Write(b[written:end])
		written += n
		if err != nil {
			return written, err
		}
	}
	return written, nil
}
