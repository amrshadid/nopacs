// SPDX-License-Identifier: Apache-2.0

package dimse

import (
	"context"
	"strings"
	"time"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/network"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// The Modality Worklist (PS3.4 Annex K) and Modality Performed Procedure
// Step (PS3.4 Annex F) services of a receiver on the listener: the SOP
// classes its worklist block turns on, negotiated only with the callers
// the block lists (narrow), each C-FIND, N-CREATE and N-SET handed to
// package worklist, and a loop that checks the completion of the
// receiver's completed MPPS while the listener runs.

// worklistClasses returns the SOP classes a worklist block turns on.
func worklistClasses(w *tenant.Worklist) []string {
	var out []string
	if w == nil {
		return out
	}
	if w.Find {
		out = append(out, network.ModalityWorklistInformationModelFindUID)
	}
	if w.MPPS {
		out = append(out, network.ModalityPerformedProcedureStepUID)
	}
	return out
}

// worklistSyntaxes returns abstract with the classes of the receiver's
// worklist block added; which caller may negotiate them is narrowed per
// association (narrow).
func worklistSyntaxes(d tenant.DIMSEReceiver, abstract []string) []string {
	return union(abstract, worklistClasses(d.Worklist))
}

// newWorklist makes the service of the receiver's worklist block, when the
// listener is given one and the receiver has a block.
func (l *Listener) newWorklist() error {
	if l.cfg.Worklist == nil || l.cfg.Receiver.DIMSE.Worklist == nil {
		return nil
	}
	wc := *l.cfg.Worklist
	if wc.Logger == nil {
		wc.Logger = l.log
	}
	svc, err := worklist.New(wc)
	if err != nil {
		return err
	}
	l.wl = svc
	return nil
}

// worklistCaller returns the worklist caller of an association.
func (l *Listener) worklistCaller(ctx context.Context) worklist.Caller {
	info := network.AssociationInfoFromContext(ctx)
	qc := l.callerOn(info)
	c := worklist.Caller{CallingAE: qc.CallingAE, Address: qc.Address, Port: qc.Port, TLS: qc.TLS, CertificateSHA256: qc.CertificateSHA256}
	if info != nil {
		c.CalledAE = strings.TrimSpace(info.CalledAE)
	}
	return c
}

// worklistStreamer answers a worklist C-FIND through package worklist, the
// streamer the library's WorklistStreamHandler sends matches of.
type worklistStreamer struct {
	l *Listener
}

// StreamWorklist sends each step that matches as it is found; the library
// ends ctx on a C-CANCEL or when the caller is gone.
func (w worklistStreamer) StreamWorklist(ctx context.Context, query *dataset.Dataset, out chan<- network.WorklistMatch) error {
	l := w.l
	if l.wl == nil {
		return network.NewStatusError(0xC000, "not permitted")
	}
	timer := time.NewTimer(l.stall())
	defer timer.Stop()
	return l.wl.Find(ctx, worklist.FindRequest{Receiver: l.cfg.Receiver, Caller: l.worklistCaller(ctx), Query: query},
		func(answer *dataset.Dataset) error {
			timer.Reset(l.stall())
			select {
			case out <- network.WorklistMatch{DataSet: answer, Status: network.StatusPending}:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return errStalled
			}
		})
}

// streamWorklist answers a C-FIND of the Modality Worklist SOP Class.
func (h *handler) streamWorklist(ctx context.Context, req *network.CFindRequest, out chan<- *network.CFindResponse) error {
	wh := &network.WorklistStreamHandler{Streamer: worklistStreamer{l: h.l}}
	return wh.StreamCFind(ctx, req, out)
}

// answerDetail returns a worklist answer's detail as the library sends it.
func answerDetail(a worklist.Answer) network.StatusDetail {
	if a.Status == 0 {
		return network.StatusDetail{}
	}
	return network.StatusDetail{ErrorComment: a.Comment, ErrorID: a.ErrorID, OffendingElements: a.Offending, AttributeIdentifiers: a.Missing}
}

// HandleNCreate answers an N-CREATE of the Modality Performed Procedure
// Step SOP Class (PS3.4 F.7.2.1); any other is refused.
func (h *handler) HandleNCreate(ctx context.Context, req *network.NCreateRequest) (*network.NCreateResponse, error) {
	l := h.l
	if l.wl == nil || req.AffectedSOPClass != network.ModalityPerformedProcedureStepUID {
		return nil, errNotServed
	}
	a := l.wl.Create(ctx, worklist.MPPSRequest{Receiver: l.cfg.Receiver, Caller: l.worklistCaller(ctx), Instance: req.AffectedSOPInstance,
		DataSet: req.DataSet})
	return &network.NCreateResponse{MessageIDRespondedTo: req.MessageID, AffectedSOPClass: req.AffectedSOPClass,
		AffectedSOPInstance: a.Instance, Status: a.Status, Detail: answerDetail(a)}, nil
}

// HandleNSet answers an N-SET of the Modality Performed Procedure Step SOP
// Class (PS3.4 F.7.2.2); any other is refused.
func (h *handler) HandleNSet(ctx context.Context, req *network.NSetRequest) (*network.NSetResponse, error) {
	l := h.l
	if l.wl == nil || req.RequestedSOPClass != network.ModalityPerformedProcedureStepUID {
		return nil, errNotServed
	}
	a := l.wl.Set(ctx, worklist.MPPSRequest{Receiver: l.cfg.Receiver, Caller: l.worklistCaller(ctx), Instance: req.RequestedSOPInstance,
		DataSet: req.DataSet})
	return &network.NSetResponse{MessageIDRespondedTo: req.MessageID, AffectedSOPClass: req.RequestedSOPClass,
		AffectedSOPInstance: req.RequestedSOPInstance, Status: a.Status, Detail: answerDetail(a)}, nil
}

// completeEvery is how often the listener checks its completed MPPS whose
// study is not yet whole: a study is told complete within seconds of its
// last image, while a receiver with none owed reads one small index.
const completeEvery = 5 * time.Second

// startWorklistPasses starts the loop of completion checks when the
// listener answers MPPS.
func (l *Listener) startWorklistPasses(ctx context.Context) {
	if l.wl == nil || !l.cfg.Receiver.DIMSE.Worklist.MPPS {
		return
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	l.wlPasses.cancel = cancel
	name := l.cfg.Receiver.Name
	l.wlPasses.done.Add(1)
	go func() {
		defer l.wlPasses.done.Done()
		tick := time.NewTicker(completeEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				l.wl.Complete(ctx, name)
			}
		}
	}()
}

// stop ends a loop and waits for it.
func (p *passLoop) stop() {
	if p.cancel == nil {
		return
	}
	p.cancel()
	p.done.Wait()
}
