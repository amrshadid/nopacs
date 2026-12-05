// SPDX-License-Identifier: Apache-2.0

package commitment

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// GiveUp is how long after its decision a report is tried before it is
// given up and its commitment ended undelivered: a requestor down for a
// day has long since asked again or kept its copies.
const GiveUp = 24 * time.Hour

// backoff is the delay after each failed attempt of a report, the last
// repeated: soon at first, for a requestor restarting, then hourly.
var backoff = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour}

// delayAfter returns the delay after the attempts failed so far.
func delayAfter(attempts int) time.Duration {
	if attempts < 1 {
		return backoff[0]
	}
	return backoff[min(attempts-1, len(backoff)-1)]
}

// reportsPerPass bounds the reports one pass sends, so one pass of a
// receiver with many owed stays short.
const reportsPerPass = 32

// Pass decides the receiver's requests that are due (every instance
// decided, or their time run out) and sends the reports owed, each on a
// new association to its sender. The receiver's listener calls it
// periodically while it runs; it never fails, a failure being recorded on
// its request and tried again.
func (s *Service) Pass(ctx context.Context, receiver string) {
	p, err := s.cfg.Store()
	if err != nil {
		return
	}
	// A full decision only when the catalog may have gained something since
	// the last one, or a request was taken; otherwise only what is due.
	mark, err := p.CommitmentMark(ctx)
	if err != nil {
		s.log.Warn("commitment: the catalog's mark could not be read", "kind", fault.KindOf(err).String())
		return
	}
	s.mu.Lock()
	onlyDue := mark == s.mark && !s.fresh
	s.fresh = false
	s.mu.Unlock()
	decided, err := p.DecideCommitments(ctx, receiver, "", false, onlyDue, s.now())
	if err == nil && !onlyDue {
		s.mu.Lock()
		s.mark = mark
		s.mu.Unlock()
	}
	if err != nil {
		s.mu.Lock()
		s.fresh = true
		s.mu.Unlock()
		s.log.Warn("commitment: requests could not be decided", "kind", fault.KindOf(err).String())
		return
	}
	for _, rec := range decided {
		// A request whose handler waits answers on its association: it is
		// handed there, and this pass sends nothing for it.
		s.mu.Lock()
		if ch, ok := s.held[rec.ID]; ok {
			select {
			case ch <- rec:
			default:
			}
		}
		s.mu.Unlock()
	}
	// The requests held before the read are skipped as well as those held
	// after it: one held while the read ran may have been answered on its
	// association and released in between, the read showing it still owed.
	// A request is held before it is kept, so one released before this
	// snapshot was ended first or handed back deferred, and the read below
	// sees which.
	s.mu.Lock()
	heldBefore := make(map[string]bool, len(s.held))
	for id := range s.held {
		heldBefore[id] = true
	}
	s.mu.Unlock()
	due, err := p.DueCommitmentReports(ctx, receiver, s.now(), reportsPerPass)
	if err != nil {
		s.log.Warn("commitment: the reports owed could not be read", "kind", fault.KindOf(err).String())
		return
	}
	for _, rec := range due {
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		_, held := s.held[rec.ID]
		s.mu.Unlock()
		if held || heldBefore[rec.ID] {
			continue
		}
		s.report(ctx, p, rec)
	}
}

// report sends one owed report and records how it went.
func (s *Service) report(ctx context.Context, p tenant.Pipeline, rec tenant.CommitmentRecord) {
	if s.endTaken(ctx, p, rec.ID) {
		return
	}
	if rec.Sender == "" {
		// Its request was to be answered on its association, which ended
		// before its report was sent there (a stop, the server's end, or the
		// requestor's release): there is no one to send it to.
		s.end(ctx, p, rec, tenant.CommitmentUndelivered, "the request's association ended before its report was sent, and no sender is listed for its requestor")
		return
	}
	if phrase := s.unlisted(ctx, p, rec); phrase != "" {
		s.end(ctx, p, rec, tenant.CommitmentUndelivered, phrase)
		return
	}
	result, err := s.resultOf(ctx, p, rec)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errNotNow) {
			// A class or a row that could not be read now: nothing is sent on a
			// guess. The attempt counts and the next is a growing delay away,
			// as a report the requestor did not take, so the row does not come
			// back at every pass, and a day past its decision it ends
			// undelivered.
			s.log.Warn("commitment: a report could not be built now", "kind", fault.KindOf(err).String())
			s.failAttempt(ctx, p, rec, "the stored classes could not be read")
			return
		}
		s.end(ctx, p, rec, tenant.CommitmentUndelivered, "the request's sealed copy could not be opened")
		return
	}
	err = s.cfg.Send(ctx, rec.Sender, result)
	if err == nil {
		s.end(ctx, p, rec, tenant.CommitmentReported, "")
		return
	}
	if ctx.Err() != nil {
		return
	}
	// The phrase of a network failure is the library's, which names the
	// association's peer and what failed, never a UID of the report.
	s.failAttempt(ctx, p, rec, err.Error())
}

// failAttempt records a failed attempt of rec's report with its phrase, the
// next a growing delay away, or ends the commitment undelivered once a day
// has passed since its decision.
func (s *Service) failAttempt(ctx context.Context, p tenant.Pipeline, rec tenant.CommitmentRecord, phrase string) {
	now := s.now()
	if now.Sub(rec.DecidedAt) >= GiveUp {
		s.end(ctx, p, rec, tenant.CommitmentUndelivered, "the report was not delivered within a day: "+phrase)
		return
	}
	if err := p.CommitmentReportFailed(ctx, rec.ID, now.Add(delayAfter(rec.Attempts+1)), phrase); err != nil {
		s.log.Warn("commitment: a failed report could not be recorded", "kind", fault.KindOf(err).String())
	}
}

// unlisted returns why a report may no longer go to the sender chosen when
// its request was taken, or "" when it may: the receiver's block must still
// list the sender, and the sender's called AE title must still be the
// requestor's Calling AE Title, so a change of either since sends no
// report where the block no longer says it goes.
func (s *Service) unlisted(ctx context.Context, p tenant.Pipeline, rec tenant.CommitmentRecord) string {
	if s.cfg.Receiver != nil {
		block := s.cfg.Receiver().DIMSE.Commitment
		if block == nil || !slices.Contains(block.Destinations, rec.Sender) {
			return "the receiver's commitment block no longer lists the sender " + rec.Sender
		}
	}
	snd, err := p.Sender(ctx, rec.Sender)
	switch {
	case fault.KindOf(err) == fault.NotFound:
		return "the sender " + rec.Sender + " no longer exists"
	case err != nil:
		// Not known now: the attempt fails, and is tried again.
		return ""
	case snd.Type != tenant.SenderDIMSE || snd.DIMSE.CalledAETitle != rec.CallingAE:
		return "the sender " + rec.Sender + "'s called AE title is no longer the requestor's"
	}
	return ""
}

// resultOf returns the report of a decided request from its sealed copy.
func (s *Service) resultOf(ctx context.Context, p tenant.Pipeline, rec tenant.CommitmentRecord) (*Result, error) {
	plain, err := s.cfg.Open(ctx, rec.Receiver, rec.ID, rec.Request)
	if err != nil {
		return nil, err
	}
	var req sealedRequest
	if err := json.Unmarshal(plain, &req); err != nil {
		return nil, fault.Wrap(fault.Internal, err, "the request's sealed copy could not be read")
	}
	refs := make([]Reference, len(req.References))
	for i, r := range req.References {
		refs[i] = Reference{SOPClassUID: r[0], SOPInstanceUID: r[1]}
	}
	decisions, err := s.verifyClasses(ctx, p, rec, refs)
	if err != nil {
		return nil, err
	}
	return buildResult(req.Transaction, refs, decisions)
}

// end ends a commitment with its event and audit entry.
func (s *Service) end(ctx context.Context, p tenant.Pipeline, rec tenant.CommitmentRecord, state tenant.CommitmentState, reason string) {
	if _, err := p.EndCommitment(ctx, tenant.CommitmentEnd{ID: rec.ID, State: state, Reason: reason, Now: s.now()},
		s.endEntry(rec, state, false, reason)); err != nil {
		s.log.Warn("commitment: a commitment could not be ended", "kind", fault.KindOf(err).String())
	}
}
