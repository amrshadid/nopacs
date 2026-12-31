// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// sharedPort is a port of 127.0.0.1 that a test's receivers listen on
// together, with what was told of callers at no receiver of it.
type sharedPort struct {
	t     *testing.T
	ports *dimse.Ports
	// number is the port of the receivers' rows; addr is the address the
	// first of them was given by the system.
	number int
	addr   string
	atPort reports

	mu      sync.Mutex
	told    []int
	entries []master.AuditEntry
}

// behind is one receiver of a sharedPort.
type behind struct {
	l       *dimse.Listener
	sink    *fakeSink
	reports *reports
}

// newSharedPort returns a port with no receiver yet, skipping the test under
// -short, since it opens one.
func newSharedPort(t *testing.T) *sharedPort {
	t.Helper()
	if testing.Short() {
		t.Skip("opens a port; left out under -short")
	}
	return &sharedPort{t: t, ports: dimse.NewPorts(), number: 11112}
}

// make returns a listener of a receiver of the port named name, whose title
// is title and which admits caller to store, not started.
func (p *sharedPort) make(name, title, caller string, seams func(*dimse.Listener), mods ...any) *behind {
	p.t.Helper()
	b := &behind{sink: &fakeSink{}, reports: &reports{}}
	r := row(func(r *tenant.Receiver) {
		r.Name, r.DIMSE.Port, r.DIMSE.AETitle = name, p.number, title
		r.DIMSE.Callers = []tenant.CallerRule{{CallingAETitle: caller}}
	})
	cfg := dimse.Config{BindAddress: "127.0.0.1", Sink: b.sink, Report: b.reports.report, Drain: 20 * time.Second, Tenant: "lab", Ports: p.ports,
		ReportPort: func(port int, f tenant.AssociationFailure, c tenant.GroupCaller) {
			p.mu.Lock()
			p.told = append(p.told, port)
			p.mu.Unlock()
			p.atPort.report(f, c)
		},
		Audit: func(e master.AuditEntry) {
			p.mu.Lock()
			p.entries = append(p.entries, e)
			p.mu.Unlock()
		}}
	for _, m := range mods {
		switch m := m.(type) {
		case func(*tenant.Receiver):
			m(&r)
		case func(*dimse.Config):
			m(&cfg)
		default:
			p.t.Fatalf("a change of type %T", m)
		}
	}
	cfg.Receiver = r
	l, err := dimse.New(cfg)
	if err != nil {
		p.t.Fatal(err)
	}
	dimse.SetAnyPort(l)
	if seams != nil {
		seams(l)
	}
	b.l = l
	return b
}

// add is make, started, and stopped at the test's end.
func (p *sharedPort) add(name, title, caller string, mods ...any) *behind {
	p.t.Helper()
	return p.start(p.make(name, title, caller, nil, mods...))
}

// start starts b, which must have the port of the receivers before it.
func (p *sharedPort) start(b *behind) *behind {
	p.t.Helper()
	if err := b.l.Start(context.Background()); err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { _ = b.l.Stop(context.Background()) })
	if p.addr == "" {
		p.addr = b.l.Addr()
	}
	if b.l.Addr() != p.addr {
		p.t.Fatalf("a receiver of the port listens on %s, want %s", b.l.Addr(), p.addr)
	}
	return b
}

// audited returns the audit entries of the port's refusals so far.
func (p *sharedPort) audited() []master.AuditEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]master.AuditEntry(nil), p.entries...)
}

// callFor is how long one call of a test's own SCU may take.
const callFor = 30 * time.Second

// call asks for an association at addr with the library's own SCU, proposing
// Verification and classes, each in Implicit and Explicit VR Little Endian.
func call(addr, calling, called string, classes ...string) (*network.SCU, error) {
	scu := network.NewSCU(network.SCUConfig{CallingAE: calling, CalledAE: called, Address: addr, Logger: slog.New(slog.DiscardHandler)})
	var contexts []network.PresentationContextItem
	id := byte(1)
	for _, class := range append([]string{network.VerificationSOPClassUID}, classes...) {
		for _, syntax := range []string{network.ImplicitVRLittleEndianUID, network.ExplicitVRLittleEndianUID} {
			contexts = append(contexts, network.PresentationContextItem{ID: id, AbstractSyntax: class, TransferSyntaxes: []string{syntax}})
			id += 2
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), callFor)
	defer cancel()
	err := scu.Associate(ctx, contexts)
	if err != nil {
		// The connection is the caller's to close after a refusal (PS3.8 9.2).
		_ = scu.Abort(ctx)
	}
	return scu, err
}

// open is call, failing the test unless the association is accepted, and
// ended with the test.
func (p *sharedPort) open(calling, called string, classes ...string) *network.SCU {
	p.t.Helper()
	scu, err := call(p.addr, calling, called, classes...)
	if err != nil {
		p.t.Fatalf("%s calling %s: %v", calling, called, err)
	}
	p.t.Cleanup(func() { _ = scu.Abort(context.Background()) })
	return scu
}

// rejection returns the three fields of the A-ASSOCIATE-RJ that a call was
// answered with (PS3.8 Table 9-21), failing the test for any other answer.
func (p *sharedPort) rejection(calling, called string) [3]int {
	p.t.Helper()
	_, err := call(p.addr, calling, called)
	var rj *network.AssociationError
	if !errors.As(err, &rj) || rj.Code != "ASSOCIATION_REJECTED" {
		p.t.Fatalf("%s calling %q: %v, want a rejection", calling, called, err)
	}
	return [3]int{int(rj.Result), int(rj.Source), int(rj.Reason)}
}

// echo sends a C-ECHO on scu's association.
func echo(scu *network.SCU) error {
	ctx, cancel := context.WithTimeout(context.Background(), callFor)
	defer cancel()
	return scu.Echo(ctx)
}

// send stores a file of the corpus on scu's association, as it is held.
func send(t testing.TB, scu *network.SCU, name string) (uint16, error) {
	t.Helper()
	b := corpusBytes(t, name)
	h, err := header.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	class, _ := h.UID(header.SOPClassUID)
	uid, _ := h.UID(header.SOPInstanceUID)
	ctx, cancel := context.WithTimeout(context.Background(), callFor)
	defer cancel()
	return scu.StoreStream(ctx, network.StoreStreamRequest{SOPClassUID: class, SOPInstanceUID: uid,
		TransferSyntaxUID: network.ExplicitVRLittleEndianUID, DataSet: bytes.NewReader(dataSet(t, b))})
}

// refusesConnections reports whether nothing listens at addr.
func refusesConnections(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err == nil {
		_ = c.Close()
	}
	return err != nil
}

var _ receive.Sink = (*fakeSink)(nil)
