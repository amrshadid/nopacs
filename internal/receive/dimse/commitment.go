package dimse

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/commitment"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The Storage Commitment Push Model of a receiver (PS3.4 Annex J) on the
// listener: the SOP class negotiated only with the callers its block lists
// (narrow), each N-ACTION handed to package commitment, and the reports it
// defers sent by a loop of passes while the listener runs, each on a new
// association made as the tenant's sender of the requestor's AE title.

var _ network.StorageCommitmentProvider = (*handler)(nil)

// passEvery is how often the listener decides its commitments and sends
// the reports owed: an instance archived is reported within a few seconds,
// while a receiver with nothing owed reads two small indexes this often.
const passEvery = 2 * time.Second

// reportBound bounds one report's association: its connection, its
// negotiation and the requestor's answer, each also bounded by the
// sender's own timeouts.
const reportBound = 2 * time.Minute

// commitmentSyntaxes returns abstract with the Storage Commitment Push
// Model added for a receiver whose block answers it; which caller may
// negotiate it is narrowed per association (narrow).
func commitmentSyntaxes(d tenant.DIMSEReceiver, abstract []string) []string {
	if d.Commitment == nil {
		return abstract
	}
	return union(abstract, []string{network.StorageCommitmentPushModelUID})
}

// newCommitment makes the service of the receiver's commitment block, when
// the listener is given one and the receiver has a block.
func (l *Listener) newCommitment() error {
	if l.cfg.Commitment == nil || l.cfg.Receiver.DIMSE.Commitment == nil {
		return nil
	}
	cc := *l.cfg.Commitment
	cc.Send = l.sendReport
	cc.Receiver = func() tenant.Receiver { return l.cfg.Receiver }
	if cc.Logger == nil {
		cc.Logger = l.log
	}
	svc, err := commitment.New(cc)
	if err != nil {
		return err
	}
	l.commit = svc
	return nil
}

// HandleStorageCommitment answers an N-ACTION of the Storage Commitment
// Push Model (PS3.4 J.3.2): refused (the library answers a failure status)
// unless the receiver's block admits the caller; answered on the
// association when the block's wait decides it; otherwise acknowledged and
// reported later on a new association.
func (h *handler) HandleStorageCommitment(ctx context.Context, req *network.StorageCommitmentRequest) (*network.StorageCommitmentResult, error) {
	l := h.l
	if l.commit == nil {
		return nil, errNotServed
	}
	info := network.AssociationInfoFromContext(ctx)
	qc := l.callerOn(info)
	c := commitment.Caller{CallingAE: qc.CallingAE, Address: qc.Address, Port: qc.Port, TLS: qc.TLS, CertificateSHA256: qc.CertificateSHA256,
		Open: l.openFrom(qc.Address)}
	if info != nil {
		c.CalledAE = strings.TrimSpace(info.CalledAE)
	}
	refs := make([]commitment.Reference, len(req.Instances))
	for i, in := range req.Instances {
		refs[i] = commitment.Reference(in)
	}
	res, err := l.commit.Handle(ctx, commitment.Request{Receiver: l.cfg.Receiver, Caller: c, TransactionUID: req.TransactionUID,
		Instances: refs}, l.isStopping)
	if err != nil {
		return nil, err
	}
	return resultOf(res), nil
}

// openFrom counts the connections of callers a block admitted (conns.go)
// that come from addr: the associations one caller holds open now.
func (l *Listener) openFrom(addr netip.Addr) int {
	l.conns.mu.Lock()
	defer l.conns.mu.Unlock()
	n := 0
	for _, c := range l.conns.m {
		if c.addr == addr {
			n++
		}
	}
	return n
}

// resultOf returns a commitment's answer as the library sends it.
func resultOf(r *commitment.Result) *network.StorageCommitmentResult {
	out := &network.StorageCommitmentResult{Deferred: r.Deferred, TransactionUID: r.TransactionUID}
	for _, s := range r.Successful {
		out.Successful = append(out.Successful, network.SOPInstanceReference(s))
	}
	for _, f := range r.Failed {
		out.Failed = append(out.Failed, network.StorageCommitmentFailure{SOPInstanceReference: network.SOPInstanceReference(f.Reference), Reason: f.Reason})
	}
	return out
}

// sendReport delivers a report on a new association to the tenant's
// sender named, made as that sender connects (Senders): its AE titles, TLS,
// timeouts and rate, and only to an address sender.destinations allows. It
// fails unless the requestor answered the N-EVENT-REPORT success.
func (l *Listener) sendReport(ctx context.Context, sender string, report *commitment.Result) error {
	result := resultOf(report)
	if l.cfg.Senders == nil || l.cfg.Commitment == nil {
		return errors.New("the server's senders are not ready")
	}
	senders := l.cfg.Senders()
	if senders == nil {
		return errors.New("the server's senders are not ready")
	}
	p, err := l.cfg.Commitment.Store()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, reportBound)
	defer cancel()
	row, err := p.Sender(ctx, sender)
	if err != nil {
		return err
	}
	target, err := senders.Outbound(l.cfg.Tenant, row)
	if err != nil {
		return err
	}
	// The archive opens the association but keeps the SCP role of the
	// Storage Commitment SOP Class, which it proposes by SCP/SCU Role
	// Selection (PS3.4 J.3.3, PS3.7 D.3.3.4): a requestor that holds to the
	// roles otherwise takes the archive for an SCU and refuses the report.
	cfg := network.SCUConfig{CallingAE: target.CallingAE, CalledAE: target.CalledAE, Address: target.Address, DialFunc: target.Dial,
		TLS: target.TLS, Logger: discard, ExtendedNegotiation: &network.ExtendedNegotiation{RoleSelections: []network.SCPSCURoleSelection{
			{SOPClassUID: network.StorageCommitmentPushModelUID, SCURole: false, SCPRole: true}}}}
	if cfg.CallingAE == "" {
		cfg.CallingAE = l.cfg.Receiver.DIMSE.AETitle
	}
	if target.Network != nil {
		cfg.Network = *target.Network
	}
	scu := network.NewSCU(cfg)
	// The roles invert for the report: the archive opens the association,
	// as an SCU of the Storage Commitment SOP Class (PS3.4 J.3.3).
	if err := scu.Associate(ctx, network.StorageCommitmentPresentationContexts()); err != nil {
		return fmt.Errorf("the requestor could not be associated with: %w", err)
	}
	defer func() { _ = scu.Release(ctx) }()
	resp, err := scu.SendStorageCommitmentResult(ctx, result)
	if err != nil {
		return fmt.Errorf("the report could not be sent: %w", err)
	}
	if resp.Status != network.StatusSuccess {
		return fmt.Errorf("the requestor refused the report with status %04X", resp.Status)
	}
	return nil
}

// passLoop is the listener's loop of commitment passes.
type passLoop struct {
	cancel context.CancelFunc
	done   sync.WaitGroup
}

// startPasses starts the loop of passes when the listener answers
// commitment requests.
func (l *Listener) startPasses(ctx context.Context) {
	if l.commit == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	l.passes.cancel = cancel
	name := l.cfg.Receiver.Name
	l.passes.done.Add(1)
	go func() {
		defer l.passes.done.Done()
		tick := time.NewTicker(passEvery)
		defer tick.Stop()
		for {
			l.commit.Pass(ctx, name)
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}

// stopPasses ends the loop of passes and waits for it: a report in flight
// is cut short and tried again by the next listener.
func (l *Listener) stopPasses() {
	if l.passes.cancel == nil {
		return
	}
	l.passes.cancel()
	l.passes.done.Wait()
}
