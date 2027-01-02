// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The Query/Retrieve service of a receiver (PS3.4 Annex C) on the
// listener: the SOP classes its block turns on, negotiated only with the
// callers the block lists (NarrowAbstractSyntaxes), each request handed to
// package qr, and the associations of a C-MOVE made as the tenant's sender
// the request names (ResolveOutbound).

var (
	_ network.CFindStreamer     = (*handler)(nil)
	_ network.CMoveStoredSender = (*handler)(nil)
	_ network.CGetStoredSender  = (*handler)(nil)
)

// qrModels maps each Query/Retrieve SOP class the service answers to its
// information model and operation; Patient/Study Only is retired and never
// negotiated (PS3.4 C.6).
var qrModels = map[string]struct {
	model matching.Model
	op    string
}{
	network.PatientRootQueryRetrieveFind: {matching.PatientRoot, "find"},
	network.PatientRootQueryRetrieveMove: {matching.PatientRoot, "move"},
	network.PatientRootQueryRetrieveGet:  {matching.PatientRoot, "get"},
	network.StudyRootQueryRetrieveFind:   {matching.StudyRoot, "find"},
	network.StudyRootQueryRetrieveMove:   {matching.StudyRoot, "move"},
	network.StudyRootQueryRetrieveGet:    {matching.StudyRoot, "get"},
}

// qrClasses returns the Query/Retrieve SOP classes a block turns on, in a
// fixed order.
func qrClasses(q *tenant.QueryRetrieve) []string {
	var out []string
	for _, c := range []string{network.PatientRootQueryRetrieveFind, network.PatientRootQueryRetrieveMove, network.PatientRootQueryRetrieveGet,
		network.StudyRootQueryRetrieveFind, network.StudyRootQueryRetrieveMove, network.StudyRootQueryRetrieveGet} {
		m := qrModels[c]
		on := (m.op == "find" && q.Find) || (m.op == "move" && q.Move) || (m.op == "get" && q.Get)
		root := (m.model == matching.PatientRoot && q.PatientRoot) || (m.model == matching.StudyRoot && q.StudyRoot)
		if on && root {
			out = append(out, c)
		}
	}
	return out
}

// findOptions are the behaviors of a C-FIND the listener agrees to when its
// requestor proposes them (PS3.4 C.5.1.1): queries by keys of any level, a
// date and a time range as one period, names matched fuzzily, and a key of
// two quotation marks for an empty value, which is read so for every caller.
// It agrees to no adjustment of time zones, no enhanced view, and no match
// of every one of a key's values; a retrieve agrees to nothing.
var findOptions = network.QueryExtendedNegotiation{
	RelationalQueries: true, CombinedDateTime: true, FuzzyNames: true, EmptyValueMatching: true,
}

// listenSyntaxes returns the abstract and transfer syntaxes the listener
// supports: the receiver's storage classes and syntaxes as before; with a
// Query/Retrieve block, its classes, and for C-GET every storage class and
// transfer syntax, since a C-GET sends what the archive holds back on the
// requestor's association, on contexts the requestor proposes for them
// (PS3.4 C.4.3.1). Which caller may negotiate which is narrowed per
// association (narrow).
func listenSyntaxes(d tenant.DIMSEReceiver) (abstract, transfer []string) {
	abstract, transfer = abstractSyntaxes(d.SOPClasses), transferSyntaxes(d.TransferSyntaxes)
	q := d.QueryRetrieve
	if q == nil {
		return abstract, transfer
	}
	abstract = union(abstract, qrClasses(q))
	if q.Get {
		abstract = union(abstract, storageClasses())
		transfer = union(transfer, network.AllTransferSyntaxUIDs())
	}
	return abstract, transfer
}

// storageClasses returns every Storage SOP class of the standard, the
// retired ones included (PS3.6 Annex A): what the archive may hold and so
// send back by C-GET.
func storageClasses() []string {
	return union(network.AllStorageSOPClassUIDs(), network.RetiredStorageSOPClassUIDs())
}

// union returns a with each of b it lacks appended.
func union(a, b []string) []string {
	have := make(map[string]bool, len(a))
	for _, s := range a {
		have[s] = true
	}
	out := append([]string(nil), a...)
	for _, s := range b {
		if !have[s] {
			have[s] = true
			out = append(out, s)
		}
	}
	return out
}

// narrow chooses the SOP classes a caller may negotiate (PS3.8 9.3.3.2):
// Verification always; the receiver's storage classes when its callers
// admit it; the block's Query/Retrieve classes, and for C-GET every storage
// class, when the block's callers admit it. A caller allowed to store is
// thereby not allowed to query, nor the other way round. Without a block
// nothing is narrowed: the listener's own set is every caller's, as
// before.
func (l *Listener) narrow(_ context.Context, req *network.AssociationRequest) []string {
	d := l.cfg.Receiver.DIMSE
	q := d.QueryRetrieve
	if q == nil && d.Commitment == nil && d.Worklist == nil {
		return nil
	}
	addr, _ := hostOf(req.RemoteAddr)
	cert := certOf(req.VerifiedChains, req.RemoteAddr)
	out := []string{network.VerificationSOPClassUID}
	if d.Admits(req.CallingAE, addr) {
		out = union(out, abstractSyntaxes(d.SOPClasses))
		// Those of the classes it takes unknown, empty when it takes none.
		out = union(out, l.unknown.list())
	}
	// A caller admitted for another service whose title a rule of a block
	// names, from where that rule does not admit it, is a viewer or a
	// modality whose Query/Retrieve or worklist rule does not reach it: the
	// block's classes are left out, so it would see only "no presentation
	// context", and the receiver's record of refused callers names it.
	refused := func(service tenant.RefusedService) {
		c := tenant.GroupCaller{CallingAETitle: req.CallingAE, CalledAETitle: req.CalledAE}
		if addr.IsValid() {
			c.Address = addr.String()
		}
		l.cfg.Refused(service, c)
	}
	if q != nil && q.Admits(req.CallingAE, addr, cert) {
		out = union(out, qrClasses(q))
		if q.Get {
			out = union(out, storageClasses())
			out = union(out, l.unknown.list())
		}
	} else if q != nil && namesTitle(q.Rules(), req.CallingAE) {
		refused(tenant.RefusedQueryRetrieve)
	}
	// The Storage Commitment Push Model only to the callers its block lists
	// (commitment.go).
	if d.Commitment.Admits(req.CallingAE, addr, cert) {
		out = union(out, []string{network.StorageCommitmentPushModelUID})
	}
	// The worklist and MPPS classes only to the callers its block lists
	// (worklist.go).
	if _, ok := d.Worklist.Admits(req.CallingAE, addr, cert); ok {
		out = union(out, worklistClasses(d.Worklist))
	} else if refusedService(tenant.DIMSEReceiver{Worklist: d.Worklist}, req.CallingAE) == tenant.RefusedWorklist {
		refused(tenant.RefusedWorklist)
	}
	return out
}

// storeAllowed reports whether a C-STORE on an association may be kept: its
// caller is one the receiver's callers admit, and its class and syntax are
// ones the receiver takes. Without a Query/Retrieve block the negotiation
// already holds every store to that; with one, a caller admitted only to
// query, or a class or syntax the listener supports only for C-GET, reaches
// the handler and is refused here.
func (l *Listener) storeAllowed(info *network.AssociationInfo, req *network.CStoreRequest, syntax string) (uint16, bool) {
	d := l.cfg.Receiver.DIMSE
	if d.QueryRetrieve == nil && d.Commitment == nil && d.Worklist == nil {
		return 0, true
	}
	if info == nil {
		return network.StatusRefusedNotAuthorized, false
	}
	addr, _ := hostOf(info.RemoteAddr)
	switch {
	case !d.Admits(strings.TrimSpace(info.CallingAE), addr):
		return network.StatusRefusedNotAuthorized, false
	case !takesClass(d, req.AffectedSOPClass):
		return network.StatusRefusedSOPClassNotSupported, false
	case !takesSyntax(d, syntax):
		return network.StatusUnableToProcess, false
	}
	return 0, true
}

// contains reports whether list holds s.
func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// request returns the qr request of an operation on the association ctx
// carries.
func (l *Listener) request(ctx context.Context, sopClass string, identifier *dataset.Dataset) (qr.Request, error) {
	m, ok := qrModels[sopClass]
	if !ok || l.qr == nil {
		return qr.Request{}, &qr.Refusal{Status: qr.StatusUnableToProcess, Comment: "not permitted"}
	}
	r := qr.Request{Receiver: l.cfg.Receiver, Model: m.model, Identifier: identifier,
		Caller: l.callerOn(network.AssociationInfoFromContext(ctx))}
	if r.Identifier == nil {
		r.Identifier = dataset.NewDataset()
	}
	return r, nil
}

// StreamCFind answers a C-FIND as its matches are found (PS3.4 C.4.1):
// each sent pending, FF01 when an optional key was not matched; a C-CANCEL,
// or the caller gone (an A-ABORT, its connection reset or closed), ends ctx
// and so the search.
func (h *handler) StreamCFind(ctx context.Context, req *network.CFindRequest, out chan<- *network.CFindResponse) error {
	if req.AffectedSOPClass == network.ModalityWorklistInformationModelFindUID {
		// A worklist query (worklist.go).
		return h.streamWorklist(ctx, req, out)
	}
	r, err := h.l.request(ctx, req.AffectedSOPClass, req.DataSet)
	if err != nil {
		return err
	}
	// What the association agreed to for this class, empty when its
	// requestor proposed nothing (PS3.7 D.3.3.5).
	n := network.DecodeQueryExtendedNegotiation(req.ExtendedNegotiation)
	r.Agreed = qr.Agreed{Relational: n.RelationalQueries, CombinedDateTime: n.CombinedDateTime, FuzzyNames: n.FuzzyNames}
	timer := time.NewTimer(h.l.stall())
	defer timer.Stop()
	return h.l.qr.Find(ctx, r, func(answer *dataset.Dataset, unserved bool) error {
		status := network.StatusPending
		if unserved {
			status = network.StatusPendingWarning
		}
		timer.Reset(h.l.stall())
		select {
		case out <- &network.CFindResponse{MessageIDRespondedTo: req.MessageID, AffectedSOPClass: req.AffectedSOPClass, Status: status, DataSet: answer}:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			// The library took no answer for stallBound: its peer is gone.
			return errStalled
		}
	})
}

// plans holds the retrieves planned and not yet sent, by their request:
// the library asks for a plan, then for the instances, of the same request.
type plans struct {
	mu sync.Mutex
	m  map[any]plannedRetrieval
}

// plannedRetrieval is a plan, when it was made, and, for a C-MOVE, the
// association it came on and the destination it names, by which a
// destination refused when it is connected finds its plan (dropMove).
type plannedRetrieval struct {
	rv    *qr.Retrieval
	at    time.Time
	assoc *network.AssociationInfo
	dest  string
}

// planTTL is how long a plan the library never asked the instances of is
// kept: it does not ask when it answers the move otherwise (a destination
// its resolver refused), and the plan is then dropped.
const planTTL = 10 * time.Minute

// put keeps rv for req, dropping plans past planTTL.
func (p *plans) put(req any, rv *qr.Retrieval, now time.Time) { p.putMove(req, rv, now, nil, "") }

// putMove keeps a C-MOVE's plan with the association it came on and its
// destination's AE title.
func (p *plans) putMove(req any, rv *qr.Retrieval, now time.Time, assoc *network.AssociationInfo, dest string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = map[any]plannedRetrieval{}
	}
	for k, v := range p.m {
		if now.Sub(v.at) > planTTL {
			delete(p.m, k)
		}
	}
	p.m[req] = plannedRetrieval{rv: rv, at: now, assoc: assoc, dest: dest}
}

// dropMove returns and forgets the C-MOVE plans of the association that
// name the destination dest: the library asks for no instance of a move
// whose destination it could not resolve, so the plan would otherwise be
// kept until planTTL. No association known drops nothing.
func (p *plans) dropMove(assoc *network.AssociationInfo, dest string) []*qr.Retrieval {
	if assoc == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []*qr.Retrieval
	for k, v := range p.m {
		if v.assoc == assoc && v.dest == dest {
			out = append(out, v.rv)
			delete(p.m, k)
		}
	}
	return out
}

// take returns and forgets req's plan.
func (p *plans) take(req any) (*qr.Retrieval, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.m[req]
	delete(p.m, req)
	return v.rv, ok
}

// errNoPlan is a retrieve whose instances are asked for without its plan.
var errNoPlan = errors.New("the retrieve was not planned")

// retrievePlan returns the library's plan of a retrieval, with transcoding
// as the plan allows it.
func retrievePlan(rv *qr.Retrieval) *network.RetrievePlan {
	p := &network.RetrievePlan{Count: rv.Count(), Transcode: rv.Transcode}
	for _, c := range rv.Contexts {
		p.Contexts = append(p.Contexts, network.RetrieveContext{SOPClassUID: c.SOPClassUID, TransferSyntaxUID: c.TransferSyntaxUID})
	}
	return p
}

// sendItems runs a planned retrieve, handing each instance to out as the
// library's item.
func (l *Listener) sendItems(ctx context.Context, rv *qr.Retrieval, out chan<- network.RetrieveItem) error {
	// The peer's progress is the bytes of the instances the library reads
	// to send it, and each instance's outcome: the wait for the library to
	// take the next one is bounded by the time since the last of them
	// (stallBound), not by the size of one instance. An instance the
	// library decodes or re-encodes is read whole first and then sent from
	// memory, its reader closed before its outcome, which no read shows:
	// while one is, the bound is memoryStall times longer.
	var last atomic.Int64
	var fromMemory atomic.Bool
	touch := func() { last.Store(time.Now().UnixNano()) }
	touch()
	return l.qr.Run(ctx, rv, func(it qr.Item) error {
		item := retrieveItem(it, touch, &fromMemory)
		tick := time.NewTicker(max(l.stall()/4, time.Millisecond))
		defer tick.Stop()
		for {
			select {
			case out <- item:
				touch()
				return nil
			case <-ctx.Done():
				return ctx.Err()
			case <-tick.C:
				bound := l.stall()
				if fromMemory.Load() {
					bound *= memoryStall
				}
				if time.Since(time.Unix(0, last.Load())) > bound {
					return errStalled
				}
			}
		}
	})
}

// retrieveItem is the library's item for one instance of a retrieve: its
// identity and the bound the library holds its re-encoding to (PS3.4
// C.4.2.1.5: an instance past it fails alone, and the move or get goes on),
// its bytes opened as stored with each read counted as progress by touch,
// and its outcome read as package qr counts it. fromMemory is set while the
// library sends the instance from memory, its reader closed.
func retrieveItem(it qr.Item, touch func(), fromMemory *atomic.Bool) network.RetrieveItem {
	open, done := it.Open, it.Done
	return network.RetrieveItem{
		Request: network.StoreStreamRequest{SOPClassUID: it.SOPClassUID, SOPInstanceUID: it.SOPInstanceUID,
			TransferSyntaxUID: it.TransferSyntaxUID, MaxBytes: it.MaxBytes},
		Open: func(ctx context.Context) (io.ReadCloser, error) {
			rc, err := open(ctx, acceptedAsStored(ctx, it.SOPClassUID, it.TransferSyntaxUID))
			if err != nil {
				return nil, err
			}
			touch()
			return progressReader{ReadCloser: rc, touch: touch, closed: func() { fromMemory.Store(true) }}, nil
		},
		Done: func(o network.RetrieveOutcome) {
			fromMemory.Store(false)
			touch()
			if done != nil {
				done(outcomeOf(o))
			}
		},
	}
}

// acceptedAsStored reports whether the association ctx carries accepted a
// presentation context of exactly the class and syntax, the one the
// library sends an instance stored so on, as stored, streaming it
// (RetrieveItem, RetrievePlan.Transcode). Without the association's
// details it cannot be told, and the instance is taken as sent as stored.
func acceptedAsStored(ctx context.Context, class, syntax string) bool {
	info := network.AssociationInfoFromContext(ctx)
	if info == nil {
		return true
	}
	for _, pc := range info.AcceptedContexts {
		if pc != nil && pc.AbstractSyntax == class && pc.TransferSyntax == syntax {
			return true
		}
	}
	return false
}

// outcomeOf reads the library's report of a sub-operation as the outcome
// package qr counts: the peer's status, or the reason there is none, told
// apart by the library's errors and never by their text.
func outcomeOf(o network.RetrieveOutcome) qr.Outcome {
	out := qr.Outcome{Status: o.Status, TransferSyntaxUID: o.TransferSyntaxUID}
	switch {
	case o.Err == nil:
		out.NotSent = qr.Answered
	case errors.Is(o.Err, network.ErrRetrieveNoContext):
		out.NotSent = qr.NoContext
	case errors.Is(o.Err, dataset.ErrUndecodedSyntax):
		out.NotSent = qr.Undecodable
	case errors.Is(o.Err, network.ErrStoreStreamTooLarge):
		out.NotSent = qr.TooLarge
	case errors.Is(o.Err, network.ErrRetrieveDestinationUnavailable):
		out.NotSent = qr.DestinationUnreachable
	case errors.Is(o.Err, network.ErrRetrieveCanceled):
		out.NotSent = qr.Canceled
	case errors.Is(o.Err, network.ErrRetrieveAssociationEnded):
		out.NotSent = qr.RequestorGone
	default:
		out.NotSent = qr.SendFailed
	}
	return out
}

// memoryStall multiplies the stall bound while the library sends an
// instance from memory, its reader closed: ten minutes, by default, for an
// instance of transcode.max-bytes' default on a link of 2 MB/s.
const memoryStall = 10

// stallBound is how long a Query/Retrieve operation waits for the DICOM
// library to take its next answer or instance while its peer takes
// nothing. A peer gone (an A-ABORT, a reset, a FIN) ends the operation's
// context in the library; a peer still connected that stops reading does
// not: the library's write to it waits while the peer's buffers are full,
// up to NetworkConfig.WriteTimeout, which a listener sets to this bound's
// longest wait (stallBound times memoryStall), holding the association,
// the caller's count and its connection meanwhile. Sixty seconds is far past a live viewer's pause between
// reads of answers, and a retrieve counts each byte its peer takes as
// progress.
const stallBound = 60 * time.Second

// errStalled ends an operation whose peer took nothing for stallBound.
var errStalled = &qr.Refusal{Status: qr.StatusUnableToProcess, Comment: "the caller stopped taking what was sent"}

// stall returns the stall bound.
func (l *Listener) stall() time.Duration {
	if l.seams.stall > 0 {
		return l.seams.stall
	}
	return stallBound
}

// progressReader is an instance's reader that counts each read as its
// peer's progress, and says when it is closed.
type progressReader struct {
	io.ReadCloser
	touch  func()
	closed func()
}

// Close closes the reader and says so.
func (p progressReader) Close() error {
	err := p.ReadCloser.Close()
	p.closed()
	return err
}

// Read reads and counts the read.
func (p progressReader) Read(b []byte) (int, error) {
	n, err := p.ReadCloser.Read(b)
	if n > 0 {
		p.touch()
	}
	return n, err
}

// PlanCMove plans a C-MOVE (PS3.4 C.4.2): its destination one of the
// tenant's senders the block lists by called AE title, A801 otherwise; the
// instances and every (SOP class, transfer syntax) pair they are stored
// in, which the library proposes to the destination.
func (h *handler) PlanCMove(ctx context.Context, req *network.CMoveRequest) (*network.RetrievePlan, error) {
	r, err := h.l.request(ctx, req.AffectedSOPClass, req.DataSet)
	if err != nil {
		return nil, err
	}
	rv, err := h.l.qr.Plan(ctx, qr.RetrieveRequest{Request: r, Destination: req.MoveDestination})
	if err != nil {
		return nil, err
	}
	if rv.Count() > 0 {
		h.l.plans.putMove(req, rv, time.Now(), network.AssociationInfoFromContext(ctx), req.MoveDestination)
	}
	return retrievePlan(rv), nil
}

// SendCMove sends a planned C-MOVE's instances; the library ends ctx on a
// C-CANCEL or when the requestor is gone.
func (h *handler) SendCMove(ctx context.Context, req *network.CMoveRequest, out chan<- network.RetrieveItem) error {
	rv, ok := h.l.plans.take(req)
	if !ok {
		return errNoPlan
	}
	return h.l.sendItems(ctx, rv, out)
}

// PlanCGet plans a C-GET (PS3.4 C.4.3): sent back on the requestor's own
// association, each instance on the context it proposed for exactly its
// stored class and syntax.
func (h *handler) PlanCGet(ctx context.Context, req *network.CGetRequest) (*network.RetrievePlan, error) {
	r, err := h.l.request(ctx, req.AffectedSOPClass, req.DataSet)
	if err != nil {
		return nil, err
	}
	rv, err := h.l.qr.Plan(ctx, qr.RetrieveRequest{Request: r, Get: true})
	if err != nil {
		return nil, err
	}
	if rv.Count() > 0 {
		h.l.plans.put(req, rv, time.Now())
	}
	return retrievePlan(rv), nil
}

// SendCGet sends a planned C-GET's instances.
func (h *handler) SendCGet(ctx context.Context, req *network.CGetRequest, out chan<- network.RetrieveItem) error {
	rv, ok := h.l.plans.take(req)
	if !ok {
		return errNoPlan
	}
	return h.l.sendItems(ctx, rv, out)
}

// resolveOutbound makes a C-MOVE's association as the tenant's sender whose
// called AE title the move names, among those the block lists (PS3.4
// C.4.2.1.3), through the sender's own way of connecting (its calling AE, or
// the title called when the block says so, TLS, timeouts, rate, and
// sender.destinations). Anything else is refused, which the library answers
// A801. A storage commitment report goes only where sendReport resolved it, to
// the requestor's sender.
func (l *Listener) resolveOutbound(ctx context.Context, req network.OutboundRequest) (*network.OutboundTarget, error) {
	if req.Purpose == network.OutboundCommitment {
		if t := reportTarget(ctx); t != nil {
			return t, nil
		}
		return nil, errors.New("a storage commitment report is sent only to the requestor's sender")
	}
	if req.Purpose != network.OutboundMove || l.qr == nil || l.cfg.Senders == nil {
		return nil, errors.New("no outbound association is made for this purpose")
	}
	target, err := l.outbound(ctx, req)
	if err != nil {
		// The move was planned, and is now answered A801 without being
		// run: its plan is dropped and the refusal recorded, as a plan's
		// own refusal is.
		for _, rv := range l.plans.dropMove(req.Association, req.PeerAE) {
			l.qr.Unreached(rv, err)
		}
	}
	return target, err
}

// outbound resolves a C-MOVE's destination to the sender's association.
func (l *Listener) outbound(ctx context.Context, req network.OutboundRequest) (*network.OutboundTarget, error) {
	senders := l.cfg.Senders()
	if senders == nil {
		return nil, errors.New("the server's senders are not ready")
	}
	caller := l.callerOn(req.Association)
	row, err := l.qr.Destination(ctx, l.cfg.Receiver, caller, req.PeerAE)
	if err != nil {
		return nil, err
	}
	target, err := senders.Outbound(l.cfg.Tenant, row)
	if err != nil || !l.cfg.Receiver.DIMSE.QueryRetrieve.MoveAsCalled {
		return target, err
	}
	// The title the requestor called is the receiver's own, whichever of the
	// receivers of a shared port it is: admission takes no other.
	named := *target
	named.CallingAE = l.cfg.Receiver.DIMSE.AETitle
	return &named, nil
}
