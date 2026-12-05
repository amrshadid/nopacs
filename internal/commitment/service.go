// SPDX-License-Identifier: Apache-2.0

package commitment

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// DefaultTimeout is commitment.timeout's built-in value, used when no
// reader of the setting is given.
const DefaultTimeout = time.Hour

// Reference names one instance by its SOP Class and SOP Instance UIDs, as
// a request's Referenced SOP Sequence and a report's sequences do (PS3.4
// J.3.2, J.3.3). The listener turns the library's references into these and
// back, so only it speaks DICOM on the network.
type Reference struct {
	SOPClassUID    string
	SOPInstanceUID string
}

// Failure is an instance reported not committed, with its Failure Reason
// (0008,1197).
type Failure struct {
	Reference
	Reason uint16
}

// Result is the answer to a request: deferred, its report sent later on a
// new association, or the report itself, under the request's Transaction
// UID.
type Result struct {
	// Deferred says the report is not sent on the request's association.
	Deferred bool
	// TransactionUID is the request's.
	TransactionUID string
	// Successful are the instances committed; Failed those not, each with
	// its reason.
	Successful []Reference
	Failed     []Failure
}

// EventTypeID is the N-EVENT-REPORT's event type: 1 when every instance
// was committed, 2 when any failed (PS3.4 J.3.3).
func (r *Result) EventTypeID() uint16 {
	if len(r.Failed) > 0 {
		return 2
	}
	return 1
}

// Config is what a Service is made from.
type Config struct {
	// Tenant names the tenant.
	Tenant string
	// Store returns the tenant's database now; one not ready refuses the
	// request, which its requestor asks again.
	Store func() (tenant.Pipeline, error)
	// ArchivedUID returns the SOP Instance UID the receiver named archives
	// a UID as received under: the keyed remapping at a receiver that
	// de-identifies, the UID itself otherwise.
	ArchivedUID func(ctx context.Context, receiver, uid string) (string, error)
	// Seal seals a request's own values for its row under a context that
	// names the tenant, the receiver and the commitment; Open opens them.
	Seal func(ctx context.Context, receiver, id string, plain []byte) ([]byte, error)
	Open func(ctx context.Context, receiver, id string, sealed []byte) ([]byte, error)
	// StoredClasses reads the SOP Class UID each instance of the series with
	// these labels is stored under, by the SOP Instance UID the receiver
	// archives it under, from the series' metadata file; found is false for
	// a series whose file is missing or not in its form. An instance whose
	// line records no class has the empty class. Nil checks no class: a
	// reference is then committed by its SOP Instance UID alone.
	StoredClasses func(ctx context.Context, series label.Path) (classes map[string]string, found bool, err error)
	// Send delivers a report on a new association to the tenant's sender
	// named, connected as that sender connects, and fails unless the
	// requestor answered it success.
	Send func(ctx context.Context, sender string, result *Result) error
	// Timeout reads commitment.timeout on the tenant; nil is
	// DefaultTimeout.
	Timeout func(ctx context.Context) (time.Duration, error)
	// TransactionKey returns the keyed digest of a request's Transaction
	// UID that the row keeps in its place (tenant.CommitmentStart): an HMAC
	// under a key the installation derives for the purpose, so the UID is
	// neither kept nor found again by hashing guesses.
	TransactionKey func(ctx context.Context, receiver, transaction string) (string, error)
	// CallerAssociations reads the most associations one caller, by its
	// address, may hold open while a request of it is taken
	// (qr.caller-associations on the tenant, the bound of every caller a
	// block of the receiver admits); nil is no bound.
	CallerAssociations func(ctx context.Context) (int, error)
	// Receiver returns the receiver as its listener runs it now; a report
	// is sent only while its block still lists the request's sender. Nil
	// sends without that check.
	Receiver func() tenant.Receiver
	// Audit hands a refusal's audit entry to the server's writer of
	// entries in batches, which never blocks and may drop it under load.
	// The entries of a request taken and of its end are written with them.
	Audit func(p tenant.Pipeline, e master.AuditEntry)
	// ProcessStart is when the server process started. A request kept before
	// it was kept by an earlier process, whose N-ACTION response this one
	// cannot have sent, and its requestor's retry replaces it. It is the
	// process's, not the service's: a service is made again whenever its
	// receiver is edited, and the requests this process has already
	// acknowledged must stay taken. Zero uses the time the service is made.
	ProcessStart time.Time
	// NewID makes ids for commitments, audit entries and events.
	NewID func() string
	// Now is the clock.
	Now func() time.Time
	// Logger receives fixed phrases only; nil discards.
	Logger *slog.Logger
}

// Service answers the storage commitment requests of one receiver and
// sends their reports. It is safe for concurrent use.
type Service struct {
	cfg Config
	log *slog.Logger

	// started is when the server process started (Config.ProcessStart). A
	// request kept before it was kept by an earlier process, whose N-ACTION
	// response this one cannot have sent: the requestor's retry of its
	// Transaction UID replaces it (tenant.CommitmentStart.SupersedeBefore)
	// instead of being refused as a duplicate until the row times out. A
	// request kept since is live in this process, answered or being answered,
	// and its Transaction UID stays taken (PS3.4 J.3.2: a Transaction UID
	// names one request).
	started time.Time

	mu sync.Mutex
	// held are the commitments a request's handler waits on to answer on
	// its association, each with where a decision reached elsewhere is
	// handed to it: a pass sends no report of one held.
	held map[string]chan tenant.CommitmentRecord
	// mark is the catalog's mark the last full decision saw, and fresh
	// says a request was taken since: with neither changed a pass decides
	// only what is due.
	mark  string
	fresh bool

	// following counts the requests decided after their N-ACTION's answer,
	// to be reported on their associations (follow).
	following sync.WaitGroup
	// stop ends the follows when the service stops (Stop).
	stop struct {
		ctx    context.Context
		cancel context.CancelFunc
	}
	// taken are the commitments whose report the requestor took on its
	// association and whose end is not yet written, by id: a pass writes
	// the end and never reports them again (endTaken).
	taken map[string]tenant.CommitmentRecord

	seams seams
}

// seams are what a test changes (export_test.go).
type seams struct {
	// poll, when not zero, is how often a held request is decided again.
	poll time.Duration
}

// New checks cfg and returns a service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.ArchivedUID == nil || cfg.Seal == nil || cfg.Open == nil || cfg.Send == nil || cfg.NewID == nil ||
		cfg.TransactionKey == nil {
		return nil, fault.New(fault.Internal, "a storage commitment service is given no store, remapping, seal, sending, transaction key or ids")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Audit == nil {
		cfg.Audit = func(tenant.Pipeline, master.AuditEntry) {}
	}
	if cfg.Timeout == nil {
		cfg.Timeout = func(context.Context) (time.Duration, error) { return DefaultTimeout, nil }
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Service{cfg: cfg, log: log, held: map[string]chan tenant.CommitmentRecord{}, taken: map[string]tenant.CommitmentRecord{}}
	s.started = s.now()
	if !cfg.ProcessStart.IsZero() {
		s.started = cfg.ProcessStart.UTC().Truncate(time.Microsecond)
	}
	s.stop.ctx, s.stop.cancel = context.WithCancel(context.Background())
	return s, nil
}

// Caller is who asked: the Calling AE Title, the address and port the
// association came from, whether it runs over TLS and the certificate the
// caller proved itself with.
type Caller struct {
	// CallingAE is the Calling AE Title, without padding.
	CallingAE string
	// CalledAE is the AE title it called.
	CalledAE string
	// Address is the caller's IP address; Port its port.
	Address netip.Addr
	Port    uint16
	// TLS says the association runs over TLS.
	TLS bool
	// CertificateSHA256 is the SHA-256 of the leaf of the chain the
	// receiver verified, in lowercase hexadecimal; empty for none.
	CertificateSHA256 string
	// Open counts the associations the caller's address holds open on the
	// receiver now, this one included.
	Open int
}

// addrPort returns the caller's address and port as a row records it.
func (c Caller) addrPort() string {
	if !c.Address.IsValid() {
		return ""
	}
	return netip.AddrPortFrom(c.Address, c.Port).String()
}

// group returns the caller as an event names one.
func (c Caller) group() tenant.GroupCaller {
	g := tenant.GroupCaller{}
	if tenant.ValidateAETitle(c.CallingAE) == nil {
		g.CallingAETitle = c.CallingAE
	}
	if tenant.ValidateAETitle(c.CalledAE) == nil {
		g.CalledAETitle = c.CalledAE
	}
	if c.Address.IsValid() {
		g.Address = c.Address.String()
	}
	return g
}

// Request is one N-ACTION of the Storage Commitment Push Model.
type Request struct {
	// Receiver is the receiver as its listener runs it.
	Receiver tenant.Receiver
	// Caller is who asked.
	Caller Caller
	// TransactionUID and Instances are the request's (PS3.4 J.3.2).
	TransactionUID string
	Instances      []Reference
	// OnAssociation, when set, claims the means to send the report on the
	// request's own association after its N-ACTION is answered (PS3.4
	// J.3.3), and is called only for a request a block's wait may answer
	// there: the N-ACTION is then acknowledged at once, deferred, and the
	// report follows on the association once the request is decided, so a
	// requestor whose DIMSE timeout is shorter than the wait is not left
	// waiting for its response. Nil answers such a request in Handle's own
	// result, the N-ACTION's response waiting for the decision.
	OnAssociation func() ReportFunc
	// ReleaseAssociation, when set, gives the request's association back
	// once the request is no longer to be reported on it: it is called when
	// the follow of a request ends, whether the report went on the
	// association or not (a request left to its sender, decided elsewhere,
	// the service stopping). Without it the association is held, and the
	// requestor's next requests wait, until the library's own wait for the
	// report has passed. It does nothing when the report was sent.
	ReleaseAssociation func()
}

// Refusal is a request refused before it was kept: the library answers the
// N-ACTION with a failure status, and nothing is reported after.
type Refusal struct {
	// Reason is why, from the contract's list.
	Reason tenant.CommitmentRefusal
	// Comment says why in fixed words.
	Comment string
}

// Error returns the comment.
func (r *Refusal) Error() string { return r.Comment }

// The N-ACTION statuses a refusal is answered with (PS3.7 10.1.4.1.10, the
// statuses of PS3.4 J.3.2.1.2).
const (
	statusNotAuthorized      uint16 = 0x0124
	statusInvalidArgument    uint16 = 0x0115
	statusResourceLimitation uint16 = 0x0213
	statusProcessingFailure  uint16 = 0x0110
)

// DIMSEStatus returns the N-ACTION status the library answers the refusal
// with: Refused, not authorized (0124H) for a caller the block does not let
// ask; invalid argument value (0115H) for a request that cannot be read as
// one; resource limitation (0213H) for a tenant that cannot keep it now,
// which the requestor asks again; processing failure (0110H) otherwise.
func (r *Refusal) DIMSEStatus() uint16 {
	switch r.Reason {
	case tenant.CommitmentRefusedNotListed, tenant.CommitmentRefusedTLSRequired:
		return statusNotAuthorized
	case tenant.CommitmentRefusedMalformed:
		return statusInvalidArgument
	case tenant.CommitmentRefusedNotReady, tenant.CommitmentRefusedLimit:
		return statusResourceLimitation
	}
	return statusProcessingFailure
}

// The operations, as an audit entry's method names them.
const (
	opRequest = "dimse.NAction"
	opReport  = "dimse.NEventReport"
)

// The details of an audit entry of a commitment.
const (
	detailCallingAE     = "calling_ae"
	detailCommitment    = "commitment"
	detailInstances     = "instances"
	detailSender        = "sender"
	detailRefusal       = "refusal"
	detailCommitted     = "committed"
	detailFailed        = "failed"
	detailOutcome       = "outcome"
	detailOnAssociation = "on_association"
	detailAttempts      = "attempts"
)

// pollEvery is how often a request held on its association is decided
// again: often enough that an answer on the association follows its last
// instance's archiving closely, while a wait of a minute costs at most a
// hundred and twenty small transactions.
const pollEvery = 500 * time.Millisecond

// Handle answers one request. The result is the report to send on the
// association, or a result marked Deferred whose report a pass sends
// later; an error, a *Refusal for a request refused, is answered by the
// library as a failed N-ACTION. stopping says the listener is stopping, so
// a request held on its association is let go at once.
func (s *Service) Handle(ctx context.Context, r Request, stopping func() bool) (*Result, error) {
	block := r.Receiver.DIMSE.Commitment
	switch {
	case block == nil || !block.Admits(r.Caller.CallingAE, r.Caller.Address, r.Caller.CertificateSHA256):
		return nil, s.refuse(r, tenant.CommitmentRefusedNotListed, "not permitted")
	case block.RequireTLS && !r.Caller.TLS:
		return nil, s.refuse(r, tenant.CommitmentRefusedTLSRequired, "TLS is required")
	case len(r.Instances) == 0 || len(r.Instances) > tenant.MaxCommitmentInstances:
		return nil, s.refuse(r, tenant.CommitmentRefusedMalformed, "a request names 1 to "+strconv.Itoa(tenant.MaxCommitmentInstances)+" instances")
	}
	for _, in := range r.Instances {
		if tenant.ValidateInstanceUID(in.SOPInstanceUID) != nil || tenant.ValidateInstanceUID(in.SOPClassUID) != nil {
			return nil, s.refuse(r, tenant.CommitmentRefusedMalformed, "a reference is not a SOP Class UID and a SOP Instance UID")
		}
	}
	if tenant.ValidateInstanceUID(r.TransactionUID) != nil {
		return nil, s.refuse(r, tenant.CommitmentRefusedMalformed, "the Transaction UID is not a UID")
	}
	p, err := s.cfg.Store()
	if err != nil {
		return nil, s.refuse(r, tenant.CommitmentRefusedNotReady, "the archive is not ready; try again later")
	}
	sender, err := s.route(ctx, p, block, r.Caller.CallingAE)
	if err != nil {
		return nil, s.refuseIn(p, r, tenant.CommitmentRefusedNotReady, "the archive is not ready; try again later")
	}
	if sender == "" && block.Wait == 0 {
		return nil, s.refuseIn(p, r, tenant.CommitmentRefusedNoDestination, "no destination is listed for the requestor's AE title")
	}
	if s.cfg.CallerAssociations != nil {
		// A caller that asks only for commitment is held to the bound of
		// the other services' callers, so one host cannot fill the
		// receiver's associations with requests.
		if most, err := s.cfg.CallerAssociations(ctx); err == nil && r.Caller.Open > most {
			return nil, s.refuseIn(p, r, tenant.CommitmentRefusedLimit, "too many associations open from this caller")
		}
	}
	// The request is held before it is kept, when it may be answered on its
	// association, so a pass that decides it at once hands it here rather
	// than reports it as one whose association ended.
	id := s.cfg.NewID()
	var handed chan tenant.CommitmentRecord
	if block.Wait > 0 {
		handed = make(chan tenant.CommitmentRecord, 1)
		s.mu.Lock()
		s.held[id] = handed
		s.mu.Unlock()
	}
	release := func() {
		s.mu.Lock()
		delete(s.held, id)
		s.mu.Unlock()
	}
	rec, err := s.start(ctx, p, r, id, sender)
	switch {
	case fault.KindOf(err) == fault.Conflict:
		release()
		return nil, s.refuseIn(p, r, tenant.CommitmentRefusedDuplicate, "a request of this Transaction UID has not ended")
	case fault.KindOf(err) == fault.Exhausted:
		release()
		return nil, s.refuseIn(p, r, tenant.CommitmentRefusedLimit, "the receiver holds as many requests open as it may; ask again later")
	case err != nil:
		release()
		s.log.Warn("commitment: a request could not be kept", "kind", fault.KindOf(err).String())
		return nil, s.refuseIn(p, r, tenant.CommitmentRefusedNotReady, "the archive is not ready; try again later")
	}
	s.mu.Lock()
	s.fresh = true
	s.mu.Unlock()
	if block.Wait == 0 {
		return &Result{Deferred: true, TransactionUID: r.TransactionUID}, nil
	}
	if r.OnAssociation != nil {
		if report := r.OnAssociation(); report != nil {
			s.follow(ctx, p, r, rec, block.Wait, handed, stopping, report, func() {
				if r.ReleaseAssociation != nil {
					r.ReleaseAssociation()
				}
				release()
			})
			return &Result{Deferred: true, TransactionUID: r.TransactionUID}, nil
		}
	}
	defer release()
	return s.hold(ctx, p, r, rec, block.Wait, handed, stopping, nil)
}

// route returns the name of the sender of the block whose called AE title
// is the requestor's, or "" for none.
func (s *Service) route(ctx context.Context, p tenant.Pipeline, block *tenant.Commitment, callingAE string) (string, error) {
	for _, name := range block.Destinations {
		snd, err := p.Sender(ctx, name)
		switch {
		case fault.KindOf(err) == fault.NotFound:
			continue
		case err != nil:
			return "", err
		}
		if snd.Type == tenant.SenderDIMSE && snd.DIMSE.CalledAETitle == callingAE {
			return name, nil
		}
	}
	return "", nil
}

// sealedRequest is a request's own values as its sealed copy holds them:
// the Transaction UID and each reference as received, in order.
type sealedRequest struct {
	Transaction string      `json:"t"`
	References  [][2]string `json:"r"`
}

// start keeps the request: its instances by their archived UIDs, its own
// values sealed, its deadline commitment.timeout away.
func (s *Service) start(ctx context.Context, p tenant.Pipeline, r Request, id, sender string) (tenant.CommitmentRecord, error) {
	timeout, err := s.cfg.Timeout(ctx)
	if err != nil {
		return tenant.CommitmentRecord{}, err
	}
	key, err := s.cfg.TransactionKey(ctx, r.Receiver.Name, r.TransactionUID)
	if err != nil {
		return tenant.CommitmentRecord{}, err
	}
	plain := sealedRequest{Transaction: r.TransactionUID, References: make([][2]string, len(r.Instances))}
	archived := make([]string, len(r.Instances))
	for i, in := range r.Instances {
		plain.References[i] = [2]string{in.SOPClassUID, in.SOPInstanceUID}
		if archived[i], err = s.cfg.ArchivedUID(ctx, r.Receiver.Name, in.SOPInstanceUID); err != nil {
			return tenant.CommitmentRecord{}, err
		}
	}
	body, err := json.Marshal(plain)
	if err != nil {
		return tenant.CommitmentRecord{}, fault.Wrap(fault.Internal, err, "the request could not be written")
	}
	sealed, err := s.cfg.Seal(ctx, r.Receiver.Name, id, body)
	if err != nil {
		return tenant.CommitmentRecord{}, err
	}
	now := s.now()
	start := tenant.CommitmentStart{ID: id, Receiver: r.Receiver.Name, TransactionKey: key, CallingAE: r.Caller.CallingAE,
		Address: r.Caller.addrPort(), Sender: sender, Protected: r.Receiver.DIMSE.Commitment.Protected, Instances: archived, Request: sealed,
		Now: now, Deadline: now.Add(timeout), SupersedeBefore: s.started}
	if tenant.ValidateAETitle(start.CallingAE) != nil {
		start.CallingAE = ""
	}
	entry := s.entry(r.Receiver.Name, start.Address, opRequest, master.OutcomeDone, "", map[string]string{
		detailCallingAE: start.CallingAE, detailCommitment: id, detailInstances: strconv.Itoa(len(archived)), detailSender: sender})
	return p.StartCommitment(ctx, start, entry)
}

// hold waits up to wait for the request to be decided and answers it on its
// association; past the wait it is deferred to its sender, or, with none,
// decided now, what is undecided failed. With report the answer is sent
// through it (reportOnAssociation); without, it is the result returned.
//
// The request stays held, so no pass reports it, until it is ended here or
// handed back deferred: the caller releases it after this returns. Each
// poll only reads (CommitmentReady); a decision, a write, follows only once
// it would end the wait.
func (s *Service) hold(ctx context.Context, p tenant.Pipeline, r Request, rec tenant.CommitmentRecord, wait time.Duration,
	handed chan tenant.CommitmentRecord, stopping func() bool, report ReportFunc) (*Result, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	tick := time.NewTicker(s.poll())
	defer tick.Stop()
	protected := r.Receiver.DIMSE.Commitment.Protected
	for {
		var decided *tenant.CommitmentRecord
		select {
		case d := <-handed:
			decided = &d
		case <-tick.C:
			if stopping != nil && stopping() {
				return s.letGo(ctx, p, r, rec, handed, report)
			}
			if ready, err := p.CommitmentReady(ctx, rec.ID, protected, s.now()); err != nil || !ready {
				continue
			}
			list, err := p.DecideCommitments(ctx, r.Receiver.Name, rec.ID, false, false, s.now())
			if err != nil {
				continue
			}
			if len(list) == 1 {
				decided = &list[0]
			}
		case <-timer.C:
			return s.letGo(ctx, p, r, rec, handed, report)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if decided != nil {
			return s.answerOnAssociation(ctx, p, r, *decided, report)
		}
	}
}

// letGo ends a request's wait on its association: deferred to its sender
// when it has one, otherwise decided now and answered.
func (s *Service) letGo(ctx context.Context, p tenant.Pipeline, r Request, rec tenant.CommitmentRecord, handed chan tenant.CommitmentRecord,
	report ReportFunc) (*Result, error) {
	if rec.Sender != "" {
		return &Result{Deferred: true, TransactionUID: r.TransactionUID}, nil
	}
	list, err := p.DecideCommitments(ctx, r.Receiver.Name, rec.ID, true, false, s.now())
	if err != nil {
		return nil, err
	}
	if len(list) == 1 {
		return s.answerOnAssociation(ctx, p, r, list[0], report)
	}
	select {
	case d := <-handed:
		return s.answerOnAssociation(ctx, p, r, d, report)
	default:
	}
	if report != nil {
		// The N-ACTION was answered already: a later pass takes it, as one
		// whose association has ended.
		return &Result{Deferred: true, TransactionUID: r.TransactionUID}, nil
	}
	// Decided by a pass between the wait's end and here, and not handed:
	// the pass reports it, as one whose association has ended. The N-ACTION
	// is answered as a processing failure with a comment (PS3.4 J.3.2.1.2);
	// a plain error would be given whatever status the library chooses. The
	// refusal has no reason of the contract's list: nothing was refused, and
	// the request is kept and reported by the pass.
	return nil, &Refusal{Comment: "the request was decided elsewhere"}
}

// answerOnAssociation ends a decided request as reported on its
// association and returns its report, built from the request as it came.
// When its end cannot be written the report is not given on the
// association, so what is recorded and what the requestor is told agree:
// a request with a sender is handed back deferred, the pass delivering it
// there; one without is answered as a failed N-ACTION, and the pass ends
// it undelivered. With report, the report is sent through it instead
// (reportOnAssociation).
func (s *Service) answerOnAssociation(ctx context.Context, p tenant.Pipeline, r Request, rec tenant.CommitmentRecord,
	report ReportFunc) (*Result, error) {
	decisions, err := s.verifyClasses(ctx, p, rec, r.Instances)
	if err != nil {
		return nil, err
	}
	result, err := buildResult(r.TransactionUID, r.Instances, decisions)
	if err != nil {
		return nil, err
	}
	if report != nil {
		s.reportOnAssociation(ctx, p, rec, result, report)
		return &Result{Deferred: true, TransactionUID: r.TransactionUID}, nil
	}
	if _, err := p.EndCommitment(ctx, tenant.CommitmentEnd{ID: rec.ID, State: tenant.CommitmentReported, OnAssociation: true, Now: s.now()},
		s.endEntry(rec, tenant.CommitmentReported, true, "")); err != nil {
		s.log.Warn("commitment: a request answered on its association could not be ended", "kind", fault.KindOf(err).String())
		if rec.Sender != "" {
			return &Result{Deferred: true, TransactionUID: r.TransactionUID}, nil
		}
		return nil, err
	}
	return result, nil
}

// buildResult returns the report of a decided request: each reference as
// the requestor named it, committed or failed with its reason.
func buildResult(transaction string, refs []Reference, decisions []tenant.CommitmentDecision) (*Result, error) {
	if len(refs) != len(decisions) {
		return nil, fault.New(fault.Internal, "a commitment's decisions do not match its request")
	}
	out := &Result{TransactionUID: transaction}
	for i, ref := range refs {
		if decisions[i].Committed {
			out.Successful = append(out.Successful, ref)
			continue
		}
		out.Failed = append(out.Failed, Failure{Reference: ref, Reason: decisions[i].Reason})
	}
	return out, nil
}

// poll returns how often a held request is decided again.
func (s *Service) poll() time.Duration {
	if s.seams.poll > 0 {
		return s.seams.poll
	}
	return pollEvery
}

// now returns the time as rows keep it.
func (s *Service) now() time.Time { return s.cfg.Now().UTC().Truncate(time.Microsecond) }

// entry returns an audit entry of the receiver's commitment service: the
// receiver as its object, no key (a DIMSE caller holds none).
func (s *Service) entry(receiver, address, op string, outcome master.Outcome, reason string, details map[string]string) master.AuditEntry {
	if len(reason) > master.MaxAuditFieldLength {
		reason = reason[:master.MaxAuditFieldLength]
	}
	return master.AuditEntry{ID: s.cfg.NewID(), Time: s.now(), RemoteAddress: address, Method: op, TenantName: s.cfg.Tenant,
		Object: receiver, Outcome: outcome, Reason: reason, Details: details}
}

// endEntry returns the audit entry of a commitment's end.
func (s *Service) endEntry(rec tenant.CommitmentRecord, state tenant.CommitmentState, onAssociation bool, reason string) master.AuditEntry {
	outcome := master.OutcomeDone
	if state == tenant.CommitmentUndelivered {
		outcome = master.OutcomeFailed
	}
	sender := rec.Sender
	if onAssociation {
		sender = ""
	}
	return s.entry(rec.Receiver, rec.Address, opReport, outcome, reason, map[string]string{
		detailCallingAE: rec.CallingAE, detailCommitment: rec.ID, detailCommitted: strconv.FormatInt(rec.Committed, 10),
		detailFailed: strconv.FormatInt(rec.Failed, 10), detailOutcome: string(state), detailOnAssociation: strconv.FormatBool(onAssociation),
		detailSender: sender, detailAttempts: strconv.Itoa(rec.Attempts)})
}

// refuse records a refusal of a request when the tenant's database can be
// reached, and returns it.
func (s *Service) refuse(r Request, reason tenant.CommitmentRefusal, comment string) error {
	p, err := s.cfg.Store()
	if err != nil {
		return &Refusal{Reason: reason, Comment: comment}
	}
	return s.refuseIn(p, r, reason, comment)
}

// eventWrite bounds the write of a refusal's event.
const eventWrite = 5 * time.Second

// refuseIn records a refusal in p: its audit entry, in batches, and its
// event commitment_refused. It returns the refusal.
func (s *Service) refuseIn(p tenant.Pipeline, r Request, reason tenant.CommitmentRefusal, comment string) error {
	ae := r.Caller.CallingAE
	if tenant.ValidateAETitle(ae) != nil {
		ae = ""
	}
	s.cfg.Audit(p, s.entry(r.Receiver.Name, r.Caller.addrPort(), opRequest, master.OutcomeRefused, comment, map[string]string{
		detailCallingAE: ae, detailRefusal: string(reason), detailInstances: strconv.Itoa(len(r.Instances))}))
	ev, err := tenant.NewEvent(&tenant.CommitmentRefused{Receiver: r.Receiver.Name, Caller: r.Caller.group(), Refusal: reason}, s.now())
	if events, ok := p.(tenant.Events); ok && err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), eventWrite)
		_, err = events.AppendEvents(ctx, []tenant.EventAppend{{Key: s.cfg.NewID(), Event: ev}})
		cancel()
	}
	if err != nil {
		s.log.Warn("commitment: a refusal's event could not be written", "kind", fault.KindOf(err).String())
	}
	return &Refusal{Reason: reason, Comment: comment}
}
