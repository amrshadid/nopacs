// SPDX-License-Identifier: Apache-2.0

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
// (narrow), each N-ACTION handed to package commitment and acknowledged at
// once. A report the block's wait decides goes on the request's own
// association through the library's reporter; the others, and one that
// association could not carry, are sent by a loop of passes while the
// listener runs, each on a new association the library opens as the
// tenant's sender of the requestor's AE title.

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
// unless the receiver's block admits the caller; otherwise acknowledged at
// once, and reported on the association when the block's wait decides it,
// or later on a new association.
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
	var rep *network.StorageCommitmentReporter
	res, err := l.commit.Handle(ctx, commitment.Request{Receiver: l.cfg.Receiver, Caller: c, TransactionUID: req.TransactionUID,
		Instances: refs,
		OnAssociation: func() commitment.ReportFunc {
			rep = network.StorageCommitmentReporterFromContext(ctx)
			return reporterOf(rep)
		},
		// Release does nothing on a reporter never claimed, and after the
		// report was sent: the association is given back at once when the
		// request is left to its sender, rather than held for the library's
		// wait of up to reportWait.
		ReleaseAssociation: func() { rep.Release() }}, l.isStopping)
	if err != nil {
		return nil, err
	}
	return resultOf(res), nil
}

// reporterOf wraps the library's reporter of a request, claimed by the
// caller (nil outside a request). A claimed reporter holds the association
// open after the N-ACTION's answer for a report sent on it later (PS3.4
// J.3.3).
// It is claimed only for a request the block's wait may answer there: a
// claimed reporter keeps the association, and the requestor's next
// requests, waiting up to the library's report wait (reportWait).
func reporterOf(rep *network.StorageCommitmentReporter) commitment.ReportFunc {
	if rep == nil {
		return nil
	}
	return func(ctx context.Context, r *commitment.Result) error {
		err := rep.Report(ctx, resultOf(r))
		if err == nil {
			return nil
		}
		if phrase, refused := refusalPhrase(err); refused {
			return errors.New(phrase)
		}
		return fmt.Errorf("%w: %w", commitment.ErrNotReported, err)
	}
}

// refusalPhrase returns the phrase a report the requestor refused is
// recorded with: its status alone, since the Error Comment is the
// requestor's own text, which is not kept.
func refusalPhrase(err error) (string, bool) {
	var se *network.StatusError
	if !errors.As(err, &se) {
		return "", false
	}
	return fmt.Sprintf("the requestor refused the report with status %04X", se.Status), true
}

// reportWait is how long the library holds a request's association open
// after its N-ACTION's answer for the report: the block's wait, within
// which the request is decided, and a margin for the decision forced at
// its end, after which the report is handed over.
func reportWait(d tenant.DIMSEReceiver) time.Duration {
	if d.Commitment == nil || d.Commitment.Wait == 0 {
		return 0
	}
	return d.Commitment.Wait + reportMargin
}

// reportMargin is what reportWait adds to a block's wait.
const reportMargin = 10 * time.Second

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
	srv := l.srv
	if srv == nil {
		return errors.New("the receiver is not listening")
	}
	// The library opens the association as the sender connects
	// (resolveOutbound reads the target from the context), proposes the SCP
	// role of the Storage Commitment SOP Class by SCP/SCU Role Selection
	// (PS3.4 J.3.3, PS3.7 D.3.3.4), which a requestor that holds to the
	// roles needs, and fails on a report the requestor answers with a
	// failure status.
	err = srv.ReportStorageCommitment(context.WithValue(ctx, reportTargetKey{}, target), target.CalledAE, result)
	if err == nil {
		return nil
	}
	return reportFailure(err)
}

// reportFailure returns the error a report that could not be sent on a new
// association is recorded with. A refusal is recorded by its status alone.
// Any other failure is recorded by the fixed phrase of the stage it failed
// at: the library's own text names the requestor's AE title and the report's
// Transaction UID, which at a receiver that de-identifies is an original
// identifier, so it is never kept.
func reportFailure(err error) error {
	if phrase, refused := refusalPhrase(err); refused {
		return errors.New(phrase)
	}
	var re *network.StorageCommitmentReportError
	if errors.As(err, &re) {
		return errors.New("the report could not be sent: " + re.Stage.String())
	}
	return errors.New("the report could not be sent")
}

// reportTargetKey carries the association a report is sent on from
// sendReport to resolveOutbound.
type reportTargetKey struct{}

// reportTarget returns the association sendReport resolved for a report,
// or nil when ctx is not a report's: the library opens one for a report
// only when sendReport asks it to.
func reportTarget(ctx context.Context) *network.OutboundTarget {
	t, _ := ctx.Value(reportTargetKey{}).(*network.OutboundTarget)
	return t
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
// is cut short and tried again by the next listener. It also waits for the
// reports owed on associations, which end with them.
func (l *Listener) stopPasses() {
	if l.commit != nil {
		l.commit.Stop()
	}
	if l.passes.cancel == nil {
		return
	}
	l.passes.cancel()
	l.passes.done.Wait()
}
