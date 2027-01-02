// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/commitment"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/version"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// The defaults of a Config.
const (
	// DefaultDrain is how long Stop lets the stores in flight run: long
	// enough for a large instance on a slow link to finish, short enough
	// that a stop or a restart after a change is not held for minutes.
	DefaultDrain = 30 * time.Second
	// DefaultMaxAssociations bounds the associations one receiver serves at
	// once; a caller past it is rejected as transient, local-limit-exceeded
	// (PS3.8 Table 9-21), and tries again.
	DefaultMaxAssociations = tenant.MaxReceiverAssociations
	// maxNonStoreDataSet bounds the data set of every request that is not a
	// C-STORE: a C-FIND, C-MOVE or C-GET identifier, an N-ACTION, N-CREATE
	// or N-SET attribute list. The library reads such a data set whole
	// into memory, and aborts the association once it passes the bound,
	// before more is read. A real one is kilobytes; the largest this
	// archive takes, a storage commitment request of its 20,000 references
	// (tenant.MaxCommitmentInstances), is under 3 MiB. Without it the store
	// bound applies, twice the receiver's largest file, gigabytes, and a
	// caller admitted only to ask could fill the server's memory with a
	// few large queries.
	maxNonStoreDataSet = 16 << 20
)

// Refusal says why the archive cannot take files now: a transient failure
// of the association vocabulary (tenant.FailureNearlyFull,
// tenant.FailureIncomingLimit, tenant.FailureTenantNotReady), or "" when it
// can. It is called for every association and every store, so it reads
// memory and never a disk or a network.
type Refusal func() tenant.AssociationFailure

// Report is told of each caller turned away, with why. It is called on the
// library's goroutine for the connection, so it must not block: the
// supervisor groups the failures and writes their events behind.
type Report func(failure tenant.AssociationFailure, caller tenant.GroupCaller)

// ReportPort is Report of a caller turned away at a port that several
// receivers share when it cannot be said which of them it wanted: it called
// a title none of them has, or its TLS handshake failed. It names the port.
type ReportPort func(port int, failure tenant.AssociationFailure, caller tenant.GroupCaller)

// NoContext is Report of a caller no presentation context of which was
// accepted (no_acceptable_context), with the SOP classes it proposed
// (proposedClasses), which say what it wanted. It must not block.
type NoContext func(caller tenant.GroupCaller, classes []string)

// Refused is told of each caller turned away because none of a service's
// rules lists it, with the service, so the receiver's record of refused
// callers says which list would admit it. It is called on the library's
// goroutine for the connection, so it must not block.
type Refused func(service tenant.RefusedService, caller tenant.GroupCaller)

// Config is what one listener is made from.
type Config struct {
	// Receiver is the receiver, a DIMSE receiver as stored.
	Receiver tenant.Receiver
	// BindAddress is the address to listen on: the receiver's own, or the
	// installation's default when it names none. Empty is every address of
	// both families: a socket on the IPv4 wildcard 0.0.0.0 and one on the
	// IPv6 wildcard [::], held together (listenEvery), so no other program
	// holds the port for either beside the receiver.
	BindAddress string
	// TLSDir is the tenant's TLS directory, where the receiver's TLS files
	// are named. Unused when the receiver has no TLS.
	TLSDir string
	// Sink takes each received file.
	Sink receive.Sink
	// Refusal says whether the archive can take files now; nil always can.
	Refusal Refusal
	// Report is told of each caller turned away; nil tells no one.
	Report Report
	// ReportPort is told of each caller turned away at a shared port and at no
	// receiver of it; nil tells no one.
	ReportPort ReportPort
	// Ports are the ports of the server's receivers, the same for all of
	// them, by which receivers of one tenant share a port; nil is a port of
	// the listener's own.
	Ports *Ports
	// NoContext is told of each caller with no acceptable presentation
	// context; nil tells Report.
	NoContext NoContext
	// Refused is told of each caller turned away because none of a
	// service's rules lists it, with that service (refusedService); nil
	// tells no one.
	Refused Refused
	// Audit records the audit entry of an association refused because no
	// rule of the receiver lists the caller, when neither its
	// Query/Retrieve nor its worklist service records it; it must not
	// block (the access audit writer takes entries in batches). Nil
	// records nothing.
	Audit func(e master.AuditEntry)
	// Drain bounds how long Stop waits for the stores in flight; 0 is
	// DefaultDrain.
	Drain time.Duration
	// MaxAssociations bounds the associations served at once; 0 is
	// DefaultMaxAssociations.
	MaxAssociations int
	// Logger receives the listener's lines: the receiver's name and fixed
	// phrases only. Nil discards them.
	Logger *slog.Logger
	// QR is what the receiver's Query/Retrieve service is made from (its
	// Stopping is the listener's own); nil answers no query or retrieve,
	// whatever the receiver's block says.
	QR *qr.Config
	// Tenant names the receiver's tenant, whose senders a C-MOVE sends to.
	Tenant string
	// Senders returns what makes a C-MOVE's association to one of the
	// tenant's DIMSE senders, as that sender connects; nil, or a nil
	// answer, refuses every move destination.
	Senders func() Outbounds
	// Commitment is what the receiver's storage commitment service is made
	// from (its Send is the listener's own, through Senders); nil answers
	// no commitment request, whatever the receiver's block says.
	Commitment *commitment.Config
	// Worklist is what the receiver's worklist and MPPS service is made
	// from; nil answers neither, whatever the receiver's block says.
	Worklist *worklist.Config
}

// Outbounds makes the association of a C-MOVE as one of a tenant's DIMSE
// senders connects (send.Supervisor is one): its AE titles, its TLS, its
// timeouts, its rate, and only to an address sender.destinations allows.
type Outbounds interface {
	// Outbound returns how an association to the peer of row, a sender of
	// the tenant named tenantName, is made.
	Outbound(tenantName string, row tenant.Sender) (*network.OutboundTarget, error)
}

// Listener is one receiver's DICOM listener. Make it with New, start it
// with Start, end it with Stop; it is not started again after a Stop.
type Listener struct {
	cfg Config
	log *slog.Logger
	// tag tells this listener's association ids from those of the listener
	// before it on the same receiver: the library numbers associations from
	// one in each process.
	tag string

	srv *network.Server
	// in is where its connections come from: its place on its port (port.go),
	// set once it listens.
	in *feed
	// portLog is the log of what is the port's and no receiver's.
	portLog *slog.Logger
	// leaf is the certificate the listener read when it started, nil without
	// TLS.
	leaf *x509.Certificate
	// caSum is the SHA-256 of the client CA file the listener verifies
	// callers against, as it read it at its start; empty for none. Check
	// compares the file with it.
	caSum string
	// mu guards stopping and stores, so Stop's wait cannot pass a store
	// that has just begun.
	mu       sync.Mutex
	stopping bool
	stores   sync.WaitGroup

	// qr answers the receiver's Query/Retrieve block, nil when the
	// listener is given none; plans holds its retrieves planned and not
	// yet sent.
	qr    *qr.Service
	plans plans
	// unknown are the SOP classes the standard does not hold that callers
	// have proposed, on a receiver that takes those (unknown.go).
	unknown seenClasses
	// conns are the open connections of Query/Retrieve callers (conns.go).
	conns conns
	// commit answers the receiver's storage commitment block, nil when the
	// listener is given none or the receiver has no block; passes is its
	// loop of decisions and reports (commitment.go).
	commit *commitment.Service
	passes passLoop
	// wl answers the receiver's worklist block, nil when the listener is
	// given none or the receiver has no block; wlPasses is its loop of
	// completion checks (worklist.go).
	wl       *worklist.Service
	wlPasses passLoop

	seams seams
}

// seams are the points a test changes (export_test.go).
type seams struct {
	// now is the clock a certificate's validity is read against.
	now func() time.Time
	// beforeAccept, when set, runs in a store after its file is handed to
	// the Sink's reader and before Accept, for a test that holds a store in
	// flight.
	beforeAccept func()
	// anyPort listens on a port the system picks instead of the
	// receiver's, so tests in parallel never contend for one.
	anyPort bool
	// stall, when not zero, is the stall bound in place of stallBound.
	stall time.Duration
	// betweenBinds, when set, runs in listenEvery after the IPv4 wildcard
	// is bound and before the IPv6 one, with the port, for a test of
	// another program that comes then.
	betweenBinds func(port int)
	// accessAlone leaves what a caller may negotiate to the access policy
	// (access.go), for a test that it closes what narrow would miss.
	accessAlone bool
	// asked, when set, runs after a shared port that this listener opens
	// has read a request and before it chooses the receiver.
	asked func()
}

// discard is the logger the library's server is given. What its network
// layer logs names AE titles, addresses and SOP Instance UIDs as received,
// which the server's log must not hold; the listener reports what it needs
// as events and in its own lines instead. Given to the server, it holds for
// everything that server does and touches nothing else in the process.
var discard = slog.New(slog.DiscardHandler)

// New checks cfg and returns a listener that is not yet listening.
func New(cfg Config) (*Listener, error) {
	r := cfg.Receiver
	switch {
	case cfg.Sink == nil:
		return nil, fault.New(fault.Internal, "a DICOM listener is given no sink")
	case r.Type != tenant.ReceiverDIMSE:
		return nil, fault.New(fault.Internal, "a DICOM listener is given a receiver of another type")
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	if cfg.Drain <= 0 {
		cfg.Drain = DefaultDrain
	}
	if cfg.MaxAssociations <= 0 {
		cfg.MaxAssociations = DefaultMaxAssociations
	}
	if cfg.Refusal == nil {
		cfg.Refusal = func() tenant.AssociationFailure { return "" }
	}
	if cfg.Report == nil {
		cfg.Report = func(tenant.AssociationFailure, tenant.GroupCaller) {}
	}
	if cfg.ReportPort == nil {
		cfg.ReportPort = func(int, tenant.AssociationFailure, tenant.GroupCaller) {}
	}
	if cfg.Ports == nil {
		cfg.Ports = NewPorts()
	}
	if cfg.NoContext == nil {
		cfg.NoContext = func(c tenant.GroupCaller, _ []string) { cfg.Report(tenant.FailureNoAcceptableContext, c) }
	}
	if cfg.Refused == nil {
		cfg.Refused = func(tenant.RefusedService, tenant.GroupCaller) {}
	}
	if cfg.Audit == nil {
		cfg.Audit = func(master.AuditEntry) {}
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	l := &Listener{
		cfg: cfg, log: log.With("receiver", r.Name), portLog: log, tag: randid.Hex(4),
		seams: seams{now: time.Now},
	}
	if cfg.QR != nil {
		qc := *cfg.QR
		qc.Stopping = l.isStopping
		if qc.Logger == nil {
			qc.Logger = l.log
		}
		svc, err := qr.New(qc)
		if err != nil {
			return nil, err
		}
		l.qr = svc
	}
	if err := l.newCommitment(); err != nil {
		return nil, err
	}
	if err := l.newWorklist(); err != nil {
		return nil, err
	}
	return l, nil
}

// Start listens on the receiver's port and serves associations until Stop.
// A port it cannot have, or TLS files it cannot use, is a *DownError saying
// why in the terms of the receiver's health; nothing is left listening then.
func (l *Listener) Start(ctx context.Context) error {
	l.Expect()
	r := l.cfg.Receiver
	var conf *tls.Config
	if r.DIMSE.TLS != nil {
		// Summed before it is read: a file replaced in between is then found
		// changed by Check, never taken for the one in use.
		var sumErr error
		if r.DIMSE.TLS.ClientCAFile != "" {
			l.caSum, sumErr = fileSum(l.cfg.TLSDir, r.DIMSE.TLS.ClientCAFile)
		}
		c, leaf, err := loadTLS(l.cfg.TLSDir, *r.DIMSE.TLS, l.seams.now())
		if err != nil {
			return err
		}
		conf, l.leaf = c, leaf
		if sumErr != nil {
			return &DownError{Reason: tenant.DownTLS, Detail: tenant.PhraseClientCAUnreadable, Err: sumErr}
		}
	}
	events := network.NewEventManager()
	l.observe(events)
	l.observeAccess(events)
	if l.qr != nil {
		// A retrieve still running in the database cannot be: this listener
		// runs none yet, so one a stop cut short is ended failed now.
		l.qr.FailStale(ctx, r.Name)
	}
	abstract, transfer := listenSyntaxes(r.DIMSE)
	abstract = commitmentSyntaxes(r.DIMSE, abstract)
	abstract = worklistSyntaxes(r.DIMSE, abstract)
	scfg := network.SCPConfig{
		AETitle: r.DIMSE.AETitle,
		Network: listenerNetwork(r.MaxFileBytes),
		// How long a commitment's association waits for its report after
		// the N-ACTION's answer (reportWait).
		StorageCommitmentReportWait: reportWait(r.DIMSE),
		// The bound of the receiver's associations at once.
		MaxAssociations: l.cfg.MaxAssociations,
		Admit:           l.admit,
		// The called title is decided in admit, after the caller, so a
		// stranger is told the same whatever title it called, and each
		// refusal is reported with its own reason.
		AcceptAnyCalledAE: true,
		Events:            events,
		// Set before the server listens, so no association is ever
		// negotiated with the library's defaults, which include query and
		// retrieve: those are the receiver's only when its block turns them
		// on, and only for the callers the block lists (narrow).
		AbstractSyntaxes:       abstract,
		TransferSyntaxes:       transfer,
		NarrowAbstractSyntaxes: l.narrow,
		ResolveOutbound:        l.resolveOutbound,
		Logger:                 discard,
	}
	l.acceptUnknown(&scfg)
	scfg.Access = accessPolicy(r.DIMSE)
	if l.seams.accessAlone {
		scfg.NarrowAbstractSyntaxes = nil
	}
	if q := r.DIMSE.QueryRetrieve; q != nil && q.Find {
		scfg.AnswerSOPClassExtended = network.AnswerQueryRetrieveNegotiation(findOptions, network.RetrieveExtendedNegotiation{})
	}
	in, err := l.cfg.Ports.join(l, conf, l.leaf)
	if err != nil {
		return err
	}
	srv, err := network.StartServerOn(context.WithoutCancel(ctx), scfg, &handler{l: l}, in)
	if err != nil {
		_ = in.Close()
		return listenError(err)
	}
	l.in = in
	l.srv = srv
	l.startPasses(ctx)
	l.startWorklistPasses(ctx)
	l.log.Info("receiver: listening", "port", r.DIMSE.Port, "tls", conf != nil)
	return nil
}

// Check says whether the listener may go on serving at now: a certificate
// that has expired since it started (or is not yet valid) is a *DownError
// with the health's phrase, so the supervisor, which calls it
// periodically, stops the listener and shows the receiver down. A caller
// would refuse that certificate anyway; showing it down says why. Nil
// without TLS.
//
// A client CA file changed since the start (a CA added, or one removed to
// revoke the callers it signed) is a restart, not a failure (restartError):
// the CAs a caller is verified against are read once, when the listener
// starts, and a removed CA must stop admitting its callers at once. On a
// shared port the certificate is the one the port serves now, which another
// receiver of it may have read again since, and each receiver starts again
// for a changed CA, so that none keeps a caller the old one admitted.
func (l *Listener) Check(now time.Time) error {
	if l.leaf == nil {
		return nil
	}
	if l.caSum != "" {
		sum, err := fileSum(l.cfg.TLSDir, l.cfg.Receiver.DIMSE.TLS.ClientCAFile)
		if err != nil || sum != l.caSum {
			return errRestart
		}
	}
	return validAt(l.in.port.certificate(), now)
}

// restartError is a listener that must start again to apply what changed
// under it; its Restart method says so to the supervisor.
type restartError struct{}

// Error says why.
func (restartError) Error() string { return "the receiver's client CA file changed" }

// Restart reports that the listener is to start again at once.
func (restartError) Restart() bool { return true }

// errRestart is the restartError Check returns.
var errRestart error = restartError{}

// Addr returns the address the listener listens on, "" before Start.
func (l *Listener) Addr() string {
	if l.srv == nil {
		return ""
	}
	return l.srv.Addr()
}

// Stop stops admitting callers and lets the stores in flight finish, within
// the drain bound or until ctx ends, whichever comes first, then closes the
// port. The library's Shutdown does the waiting: it closes the port to new
// connections, rejects as transient an association asked for on one
// already open, lets an operation in progress send its answer, and at the
// bound aborts what is left. A store still running then is cut short and
// not kept: its sender is told nothing and sends it again.
func (l *Listener) Stop(ctx context.Context) error {
	l.mu.Lock()
	already := l.stopping
	l.stopping = true
	l.mu.Unlock()
	if already || l.srv == nil {
		return nil
	}
	bounded, cancel := context.WithTimeout(ctx, l.cfg.Drain)
	defer cancel()
	err := l.srv.Shutdown(bounded)
	var cut *network.ShutdownError
	switch {
	case err == nil:
	case errors.As(err, &cut):
	default:
		return fmt.Errorf("receiver %s: stopping: %w", l.cfg.Receiver.Name, err)
	}
	// Stop waits for every association's goroutine, those cut short at the
	// bound included; the stores' own count then has nothing left to wait
	// for but a Sink that is still writing.
	l.srv.Stop()
	l.stopPasses()
	l.wlPasses.stop()
	l.stores.Wait()
	l.log.Info("receiver: stopped", "stores_cut_short", cut != nil)
	return nil
}

// enter counts a store in flight, or reports that the listener is stopping
// and the store is to be refused. Checked under mu, where Stop sets
// stopping, so no store is counted after Stop starts waiting.
func (l *Listener) enter() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopping {
		return false
	}
	l.stores.Add(1)
	return true
}

// isStopping reports whether Stop has begun.
func (l *Listener) isStopping() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stopping
}

// associationID returns the id a file records for the association with
// the library's number n: this listener's tag and n, unique while ids of a
// restart are told apart by the tag.
func (l *Listener) associationID(n uint64) string {
	return "a" + l.tag + "-" + strconv.FormatUint(n, 10)
}

// abstractSyntaxes returns the SOP classes a receiver negotiates: its own
// list, or the server's default set (every Storage SOP Class the library
// knows, PS3.4 Table B.5-1, but those notDefault names, and the retired ones
// of PS3.6 Annex A, which modalities in use still send and a retired class's
// files stay valid in), and Verification always (receiver.proto,
// sop_classes).
func abstractSyntaxes(list []string) []string {
	if len(list) == 0 {
		for _, c := range storageClasses() {
			if !notDefault[c] {
				list = append(list, c)
			}
		}
	}
	return withFirst(network.VerificationSOPClassUID, list)
}

// notDefault are the Storage SOP classes a receiver accepts only when its
// own list names them. Objects that belong to no patient (PS3.3 A.44
// Hanging Protocol, A.58 Color Palette, A.63 to A.65 Implant Templates,
// A.83 Defined Procedure Protocol, A.86 Protocol Approval, A.88 Inventory)
// hold no Study and Series Instance UID a file is placed by, so accepted
// they would only be held as bad_uid; the sender is told at negotiation
// instead. Security screening (DICOS) and nondestructive evaluation
// (DICONDE: eddy current, thermography) images are not medical imaging; an
// installation that archives them lists them on the receiver.
var notDefault = map[string]bool{
	"1.2.840.10008.5.1.4.38.1":        true, // Hanging Protocol Storage
	"1.2.840.10008.5.1.4.39.1":        true, // Color Palette Storage
	"1.2.840.10008.5.1.4.43.1":        true, // Generic Implant Template Storage
	"1.2.840.10008.5.1.4.44.1":        true, // Implant Assembly Template Storage
	"1.2.840.10008.5.1.4.45.1":        true, // Implant Template Group Storage
	"1.2.840.10008.5.1.4.1.1.200.1":   true, // CT Defined Procedure Protocol Storage
	"1.2.840.10008.5.1.4.1.1.200.3":   true, // Protocol Approval Storage
	"1.2.840.10008.5.1.4.1.1.200.7":   true, // XA Defined Procedure Protocol Storage
	"1.2.840.10008.5.1.4.1.1.201.1":   true, // Inventory Storage
	"1.2.840.10008.5.1.4.1.1.501.1":   true, // DICOS CT Image Storage
	"1.2.840.10008.5.1.4.1.1.501.2.1": true, // DICOS Digital X-Ray Image Storage - For Presentation
	"1.2.840.10008.5.1.4.1.1.501.2.2": true, // DICOS Digital X-Ray Image Storage - For Processing
	"1.2.840.10008.5.1.4.1.1.501.3":   true, // DICOS Threat Detection Report Storage
	"1.2.840.10008.5.1.4.1.1.501.4":   true, // DICOS 2D AIT Storage
	"1.2.840.10008.5.1.4.1.1.501.5":   true, // DICOS 3D AIT Storage
	"1.2.840.10008.5.1.4.1.1.501.6":   true, // DICOS Quadrupole Resonance (QR) Storage
	"1.2.840.10008.5.1.4.1.1.601.1":   true, // Eddy Current Image Storage
	"1.2.840.10008.5.1.4.1.1.601.2":   true, // Eddy Current Multi-frame Image Storage
	"1.2.840.10008.5.1.4.1.1.601.3":   true, // Thermography Image Storage
	"1.2.840.10008.5.1.4.1.1.601.4":   true, // Thermography Multi-frame Image Storage
}

// transferSyntaxes returns the transfer syntaxes a receiver negotiates: its
// own list, or every one the library knows, and Implicit VR Little Endian
// always, which every DICOM application accepts (PS3.5 10.1).
func transferSyntaxes(list []string) []string {
	if len(list) == 0 {
		list = network.AllTransferSyntaxUIDs()
	}
	return withFirst(network.ImplicitVRLittleEndianUID, list)
}

// withFirst returns list with first in it, once.
func withFirst(first string, list []string) []string {
	out := make([]string, 0, len(list)+1)
	out = append(out, first)
	for _, s := range list {
		if s != first {
			out = append(out, s)
		}
	}
	return out
}

// listenerNetwork is the network configuration of a receiver's listener,
// whose largest file is maxFileBytes.
func listenerNetwork(maxFileBytes int64) network.NetworkConfig {
	return network.NetworkConfig{
		MaxPDUSize: version.MaxPDULength,
		// The library aborts an association whose data set passes this,
		// counted as its bytes arrive. Twice the receiver's largest file,
		// so a file somewhat past the bound is answered out of resources,
		// which tells the sender to keep it (receiver.proto,
		// max_file_bytes), while the bytes the library reads and drops
		// for a refused store stay bounded.
		MaxDataSetSize: 2 * maxFileBytes,
		// Every request other than a store is read whole into memory
		// before its handler sees it, so the store bound above would
		// let one query of gigabytes take that much of the server's
		// memory (maxNonStoreDataSet).
		MaxNonStoreDataSetSize: maxNonStoreDataSet,
		// Each PDU written waits at most this for a peer that stops
		// reading: the longest a Query/Retrieve operation waits for its
		// peer by its own watch (stallBound, memoryStall times over for
		// an instance sent from memory), so the library never ends an
		// association before that watch would, and no write holds one
		// forever. The library's own default for a listener is 60 seconds.
		WriteTimeout: stallBound * memoryStall,
		// The archive's own identity (PS3.7 D.3.3.2) in every
		// A-ASSOCIATE-AC, and in the associations the library opens
		// for the listener (C-MOVE sub-operations, commitment
		// reports) whose sender names none.
		ImplementationClassUID:    version.ImplementationClassUID,
		ImplementationVersionName: version.ImplementationVersionName(),
	}
}
