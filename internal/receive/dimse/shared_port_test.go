// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestReceiversOfOnePortAreToldApartByTheTitleCalled guards that each file
// reaches the receiver its association called (PS3.8 9.3.2) and no other:
// many callers of two receivers on one port at once, each file handed to the
// Sink of the receiver called, under its name, with the title called; spaces
// around a title are not part of it (PS3.5 6.2); and what one receiver takes,
// its SOP classes and its largest file, holds for its own callers alone.
func TestReceiversOfOnePortAreToldApartByTheTitleCalled(t *testing.T) {
	p := newSharedPort(t)
	one := p.add("one", "ONE", "CT", func(r *tenant.Receiver) { r.MaxFileBytes = 6000 },
		func(c *dimse.Config) { c.Sink.(*fakeSink).limit = 6000 })
	two := p.add("two", "TWO", "MR", func(r *tenant.Receiver) { r.DIMSE.SOPClasses = []string{network.MRImageStorageUID} })

	const each = 12
	var calls sync.WaitGroup
	failed := make(chan error, 2*each)
	for i := range 2 * each {
		calling, called := "CT", "ONE"
		if i%2 == 1 {
			calling, called = "MR", " TWO "
		}
		calls.Add(1)
		go func() {
			defer calls.Done()
			scu, err := call(p.addr, calling, called, network.MRImageStorageUID)
			if err != nil {
				failed <- err
				return
			}
			defer func() { _ = scu.Release(context.Background()) }()
			if err := echo(scu); err != nil {
				failed <- err
			}
			status, err := send(t, scu, "MR_small.dcm")
			if (called == "ONE") != (status == statusOutOfResources) || (called != "ONE") != (err == nil) {
				failed <- errors.New(called + " answered " + strconv.Itoa(int(status)))
			}
		}()
	}
	calls.Wait()
	close(failed)
	for err := range failed {
		t.Error(err)
	}
	for _, c := range []struct {
		b                    *behind
		name, title, calling string
	}{{one, "one", "ONE", "CT"}, {two, "two", "TWO", "MR"}} {
		files := c.b.sink.all()
		if c.b == two && len(files) != each {
			t.Errorf("%s was handed %d files, want %d", c.name, len(files), each)
		}
		for _, f := range files {
			if a := f.arrival; a.Receiver != c.name || a.Caller.CalledAETitle != c.title || a.Caller.CallingAETitle != c.calling {
				t.Errorf("%s was handed a file of %s, called %s by %s", c.name, a.Receiver, a.Caller.CalledAETitle, a.Caller.CallingAETitle)
			}
		}
	}
	ct := p.open("CT", "ONE", network.CTImageStorageUID)
	if _, err := send(t, ct, "CT_small.dcm"); err == nil {
		t.Error("a file past the largest of ONE was taken")
	}
	mr := p.open("MR", "TWO", network.CTImageStorageUID)
	if _, err := send(t, mr, "CT_small.dcm"); err == nil {
		t.Error("TWO took a file of a class it does not list, which ONE takes")
	}
	if n := len(p.atPort.get()); n != 0 {
		t.Errorf("%d callers were reported at the port, want none", n)
	}
}

// TestAPortDoesNotSayWhichTitlesItHas guards what a caller learns by trying
// titles (PS3.8 9.3.4): a caller one receiver admits is told the same of a
// title nobody has and of another receiver's, and a caller no receiver admits
// is told the same of every title, those that exist included. The refusal is
// told at the receiver whose title was called, and at the port, with its
// number and no receiver, when the title is nobody's; a caller no receiver
// admits is audited the same way.
func TestAPortDoesNotSayWhichTitlesItHas(t *testing.T) {
	p := newSharedPort(t)
	one := p.add("one", "ONE", "CT")
	two := p.add("two", "TWO", "MR")
	calledUnknown := [3]int{rjPermanent, rjSourceUser, rjCalledNotKnown}
	callingUnknown := [3]int{rjPermanent, rjSourceUser, rjCallingNotKnown}
	for _, c := range []struct {
		calling, called string
		want            [3]int
	}{
		{"CT", "TWO", calledUnknown}, {"CT", "NOBODY", calledUnknown}, {"CT", "one", calledUnknown},
		{"STRANGER", "ONE", callingUnknown}, {"STRANGER", "TWO", callingUnknown}, {"STRANGER", "NOBODY", callingUnknown},
	} {
		if got := p.rejection(c.calling, c.called); got != c.want {
			t.Errorf("%s calling %s is answered %v, want %v", c.calling, c.called, got, c.want)
		}
	}
	summary := func(r *reports) []string {
		var out []string
		for _, f := range r.get() {
			out = append(out, string(f.failure)+" "+f.caller.CallingAETitle+">"+f.caller.CalledAETitle+" "+f.caller.Address)
		}
		return out
	}
	for _, c := range []struct {
		where string
		r     *reports
		want  []string
	}{
		{"one", one.reports, []string{"caller_not_allowed STRANGER>ONE 127.0.0.1"}},
		{"two", two.reports, []string{"caller_not_allowed CT>TWO 127.0.0.1", "caller_not_allowed STRANGER>TWO 127.0.0.1"}},
		{"the port", &p.atPort, []string{"called_ae_title_not_recognized CT>NOBODY 127.0.0.1", "called_ae_title_not_recognized CT>one 127.0.0.1",
			"caller_not_allowed STRANGER>NOBODY 127.0.0.1"}},
	} {
		if got := summary(c.r); !slices.Equal(got, c.want) {
			t.Errorf("told at %s: %q, want %q", c.where, got, c.want)
		}
	}
	for _, n := range p.told {
		if n != p.number {
			t.Errorf("a refusal at the port names the port %d, want %d", n, p.number)
		}
	}
	var audited []string
	for _, e := range p.audited() {
		if err := e.Validate(); err != nil {
			t.Errorf("the entry of %+v is refused: %v", e.Details, err)
		}
		audited = append(audited, e.Object+" "+e.Details["calling_ae"]+">"+e.Details["called_ae"]+" "+e.Details["port"])
	}
	if want := []string{"two CT>TWO ", "one STRANGER>ONE ", "two STRANGER>TWO ", " STRANGER>NOBODY 11112"}; !slices.Equal(audited, want) {
		t.Errorf("audited %q, want %q", audited, want)
	}
	if len(one.sink.all())+len(two.sink.all()) != 0 {
		t.Error("a file was taken")
	}
}

// TestChangingOneReceiverLeavesTheOthersAlone guards the receivers of a port
// apart in time: while one stops, with a store of its own still being
// written, the port stays open and an association of the other goes on; the
// store in flight is finished and answered success before Stop returns; the
// receiver started in its place, under another title, is found on the port;
// the other's association, open all along, still stores; and the port closes
// only behind the last of them, and can be opened again.
func TestChangingOneReceiverLeavesTheOthersAlone(t *testing.T) {
	p := newSharedPort(t)
	one := p.add("one", "ONE", "CT")
	inFlight, release := make(chan struct{}), make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(free)
	two := p.start(p.make("two", "TWO", "MR", func(l *dimse.Listener) {
		dimse.SetBeforeAccept(l, func() { close(inFlight); <-release })
	}))
	stays := p.open("CT", "ONE", network.CTImageStorageUID)
	leaves := p.open("MR", "TWO", network.MRImageStorageUID)
	stored := make(chan error, 1)
	go func() {
		_, err := send(t, leaves, "MR_small.dcm")
		// A stop lets a caller whose operation it finished release.
		_ = leaves.Release(context.Background())
		stored <- err
	}()
	within(t, "the store to reach the receiver", inFlight)
	stopped := make(chan error, 1)
	go func() { stopped <- two.l.Stop(context.Background()) }()
	waitFor(t, "the receiver that stops to turn callers away for now", func() bool {
		_, err := call(p.addr, "MR", "TWO")
		var rj *network.AssociationError
		return errors.As(err, &rj) && rj.Result == rjTransient
	})
	if err := echo(stays); err != nil {
		t.Errorf("the other receiver's association while one stops: %v", err)
	}
	if err := echo(p.open("CT", "ONE")); err != nil {
		t.Errorf("a new association of the other receiver while one stops: %v", err)
	}
	select {
	case err := <-stopped:
		t.Fatalf("Stop returned (%v) with a store in flight", err)
	default:
	}
	free()
	if err := within(t, "the store in flight to be answered", stored); err != nil {
		t.Errorf("the store in flight: %v", err)
	}
	if err := within(t, "Stop to return", stopped); err != nil {
		t.Error(err)
	}
	if n := len(two.sink.whole()); n != 1 {
		t.Errorf("the receiver that stopped kept %d files, want the one in flight", n)
	}

	again := p.add("two", "THREE", "MR")
	if _, err := send(t, p.open("MR", "THREE", network.MRImageStorageUID), "MR_small.dcm"); err != nil {
		t.Errorf("the receiver started in its place: %v", err)
	}
	if got := p.rejection("MR", "TWO"); got[2] != rjCalledNotKnown {
		t.Errorf("the title that left the port is answered %v", got)
	}
	if _, err := send(t, stays, "CT_small.dcm"); err != nil {
		t.Errorf("the association open all along: %v", err)
	}
	if len(one.sink.whole()) != 1 || len(again.sink.whole()) != 1 || len(two.sink.all()) != 1 {
		t.Errorf("kept %d, %d and %d files, want one each", len(one.sink.whole()), len(again.sink.whole()), len(two.sink.all()))
	}

	if err := again.l.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if refusesConnections(p.addr) {
		t.Fatal("the port closed while a receiver uses it")
	}
	if err := echo(stays); err != nil {
		t.Errorf("the association open all along, alone on the port: %v", err)
	}
	_ = stays.Release(context.Background())
	if err := one.l.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !refusesConnections(p.addr) {
		t.Fatal("the port is open after its last receiver stopped")
	}
	ln, err := net.Listen("tcp", p.addr)
	if err != nil {
		t.Fatalf("the port is still held after its last receiver stopped: %v", err)
	}
	_ = ln.Close()
}

// TestAReceiverLeftAloneAnswersAsOneAlone guards a receiver whose port no
// longer has another, disabled or removed: a stranger is refused by its calling title and a caller
// of another title by the called one, both told at the receiver, as for a
// receiver that never shared its port.
func TestAReceiverLeftAloneAnswersAsOneAlone(t *testing.T) {
	p := newSharedPort(t)
	one := p.add("one", "ONE", "CT")
	two := p.add("two", "TWO", "MR")
	if err := two.l.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	two.l.Forget()
	if got := p.rejection("CT", "TWO"); got[2] != rjCalledNotKnown {
		t.Errorf("a title that is not the receiver's is answered %v", got)
	}
	if got := p.rejection("MR", "TWO"); got[2] != rjCallingNotKnown {
		t.Errorf("a stranger is answered %v", got)
	}
	reps := one.reports.get()
	if len(reps) != 2 || reps[0].failure != tenant.FailureCalledAETitleNotRecognized || reps[1].failure != tenant.FailureCallerNotAllowed ||
		len(p.atPort.get()) != 0 {
		t.Errorf("told at the receiver: %+v; at the port: %+v", reps, p.atPort.get())
	}
}

// TestEachReceiverOfAPortSaysItCannotStart guards a port another program
// holds: every receiver of it is down with the address in use, not the first
// alone; and a receiver that asks for the title of one that listens is not
// started, which the configuration refuses before.
func TestEachReceiverOfAPortSaysItCannotStart(t *testing.T) {
	p := newSharedPort(t)
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	taken := held.Addr().(*net.TCPAddr).Port
	var down *dimse.DownError
	for _, name := range []string{"one", "two"} {
		r := row(func(r *tenant.Receiver) { r.Name, r.DIMSE.AETitle, r.DIMSE.Port = name, "T"+name, taken })
		l, err := dimse.New(dimse.Config{Receiver: r, BindAddress: "127.0.0.1", Sink: &fakeSink{}, Ports: p.ports})
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Start(context.Background()); !errors.As(err, &down) || down.Reason != tenant.DownAddressInUse {
			t.Errorf("%s: %v, want address in use", name, err)
		}
	}
	p.add("first", "ONE", "CT")
	for what, mod := range map[string]func(*tenant.Receiver){
		"the title of another": func(*tenant.Receiver) {},
		"TLS where the other has none": func(r *tenant.Receiver) {
			r.DIMSE.AETitle, r.DIMSE.TLS = "TWO", &tenant.ReceiverTLS{CertificateFile: "cert.pem", PrivateKeyFile: "key.pem"}
		},
	} {
		dir := t.TempDir()
		writePair(t, dir, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), false)
		b := p.make("second", "ONE", "CT", nil, mod, func(c *dimse.Config) { c.TLSDir = dir })
		if err := b.l.Start(context.Background()); !errors.As(err, &down) || down.Reason != tenant.DownOther {
			_ = b.l.Stop(context.Background())
			t.Errorf("a receiver with %s started beside it: %v", what, err)
		}
	}
	if err := echo(p.open("CT", "ONE")); err != nil {
		t.Errorf("the receiver that listens: %v", err)
	}
}

// TestASharedPortOutlastsCallersThatSayNothing guards the reading of a
// request before its receiver is known (PS3.8 9.2): connections that send
// nothing hold no other caller up and are bounded for one address, a first
// PDU that is no A-ASSOCIATE-RQ is answered with an A-ABORT, and neither it
// nor a connection closed at once, as a health check's, is told as a caller
// turned away, as at a receiver alone. The port still closes with silent
// connections open.
func TestASharedPortOutlastsCallersThatSayNothing(t *testing.T) {
	p := newSharedPort(t)
	one := p.add("one", "ONE", "CT")
	two := p.add("two", "TWO", "MR")
	dial := func() net.Conn {
		t.Helper()
		c, err := net.DialTimeout("tcp", p.addr, callFor)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	silent := make([]net.Conn, 40)
	for i := range silent {
		silent[i] = dial()
	}
	_ = dial().Close()
	if err := echo(p.open("CT", "ONE")); err != nil {
		t.Errorf("a caller beside 40 silent connections: %v", err)
	}
	wrong := dial()
	pdu, err := (&network.PDataTF{PDVItems: []network.PDVItem{{PresentationContextID: 1, IsCommand: true, IsLast: true, Data: []byte{0, 0}}}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wrong.Write(pdu); err != nil {
		t.Fatal(err)
	}
	if first, err := firstPDU(wrong, callFor); err != nil || first != network.PDUTypeAbort {
		t.Errorf("a P-DATA-TF in place of the request is answered %02X, %v, want an A-ABORT", first, err)
	}
	closed := 0
	for range 60 {
		c := dial()
		if _, err := firstPDU(c, 50*time.Millisecond); errors.Is(err, io.EOF) || isReset(err) {
			closed++
		}
	}
	if closed < 30 {
		t.Errorf("%d of 60 more silent connections of one address were closed, want those past 64", closed)
	}
	if n := len(one.reports.get()) + len(two.reports.get()) + len(p.atPort.get()); n != 0 {
		t.Errorf("%d failures were told, want none", n)
	}
	for _, b := range []*behind{two, one} {
		start := time.Now()
		if err := b.l.Stop(context.Background()); err != nil {
			t.Error(err)
		}
		if d := time.Since(start); d > 15*time.Second {
			t.Errorf("a stop with silent connections open took %v", d)
		}
	}
}

// TestAReceiverAwayTellsItsCallersToTryAgain guards the callers of a receiver
// that is enabled and does not listen now on a port another has open, because
// it cannot start or starts again: the caller it admits is refused as
// transient (PS3.8 9.3.4), told as the receiver unavailable and audited as
// nothing, while every other caller is answered as for a title nobody has, so
// the title is told to none of them. Once it listens it takes its callers, and
// once it is disabled its title is unknown to them too.
func TestAReceiverAwayTellsItsCallersToTryAgain(t *testing.T) {
	p := newSharedPort(t)
	busy := [3]int{rjTransient, rjSourcePresentation, rjCongestion}
	calledUnknown := [3]int{rjPermanent, rjSourceUser, rjCalledNotKnown}
	callingUnknown := [3]int{rjPermanent, rjSourceUser, rjCallingNotKnown}
	answers := func(when string, own [3]int) {
		t.Helper()
		for _, c := range []struct {
			calling, called string
			want            [3]int
		}{{"MR", "TWO", own}, {"CT", "TWO", calledUnknown}, {"CT", "NOBODY", calledUnknown}, {"STRANGER", "TWO", callingUnknown}, {"STRANGER", "NOBODY", callingUnknown}} {
			if got := p.rejection(c.calling, c.called); got != c.want {
				t.Errorf("%s: %s calling %s is answered %v, want %v", when, c.calling, c.called, got, c.want)
			}
		}
	}
	// It fails before the port is open, which is then opened by the other.
	broken := p.make("two", "TWO", "MR", nil, func(r *tenant.Receiver) {
		r.DIMSE.TLS = &tenant.ReceiverTLS{CertificateFile: "none.pem", PrivateKeyFile: "none.key"}
	}, func(c *dimse.Config) { c.TLSDir = t.TempDir() })
	if err := broken.l.Start(context.Background()); err == nil {
		t.Fatal("a receiver with no certificate file started")
	}
	p.add("one", "ONE", "CT")
	answers("while it cannot start", busy)
	if reps := broken.reports.get(); len(reps) != 1 || reps[0].failure != tenant.FailureReceiverUnavailable || reps[0].caller.CallingAETitle != "MR" {
		t.Errorf("told at the receiver: %+v, want its own caller as unavailable", reps)
	}
	for _, e := range p.audited() {
		if e.Details["calling_ae"] == "MR" {
			t.Errorf("its caller is audited as refused: %+v", e)
		}
	}
	two := p.add("two", "TWO", "MR")
	if err := echo(p.open("MR", "TWO")); err != nil {
		t.Errorf("its caller once it listens: %v", err)
	}
	if err := two.l.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	answers("while it starts again", busy)
	two.l.Forget()
	answers("after it is disabled", callingUnknown)
}

// TestAFaultWhileARequestIsReadEndsItsConnectionAlone guards the server
// against a panic met in the reading of a shared port's request: the
// connection is closed, it is logged, and the port serves the next caller.
func TestAFaultWhileARequestIsReadEndsItsConnectionAlone(t *testing.T) {
	p := newSharedPort(t)
	var log syncBuffer
	var once sync.Once
	p.start(p.make("one", "ONE", "CT", func(l *dimse.Listener) {
		dimse.SetAsked(l, func() { once.Do(func() { panic("a fault") }) })
	}, func(c *dimse.Config) { c.Logger = slog.New(slog.NewTextHandler(&log, nil)) }))
	p.add("two", "TWO", "MR", func(c *dimse.Config) { c.Logger = slog.New(slog.NewTextHandler(&log, nil)) })
	if _, err := call(p.addr, "CT", "ONE"); err == nil {
		t.Error("the caller of the fault was accepted")
	}
	if err := echo(p.open("CT", "ONE")); err != nil {
		t.Errorf("the next caller: %v", err)
	}
	if got := log.String(); !strings.Contains(got, "failed while reading its request") || strings.Contains(got, "a fault") {
		t.Errorf("logged %q, want the phrase and not the fault's value", got)
	}
}

// syncBuffer is a buffer several goroutines write.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}
