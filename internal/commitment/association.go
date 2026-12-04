// SPDX-License-Identifier: Apache-2.0

package commitment

import (
	"context"
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ReportFunc sends a report on the request's association and returns once
// the requestor has answered it. It returns nil when the requestor took
// it; an error matching ErrNotReported when it could not be sent there (the
// association ended, its wait passed, the listener is stopping), which
// leaves the report to a new association; and any other error when the
// requestor answered it with a failure status, refusing it. The phrase of
// that error is recorded on the commitment: it names the status, never
// the requestor's own words or a UID of the report.
type ReportFunc func(ctx context.Context, result *Result) error

// ErrNotReported is matched by a ReportFunc's error for a report that never
// reached the requestor on its association.
var ErrNotReported = errors.New("the report was not sent on the request's association")

// followBound bounds a request followed after its N-ACTION's answer beyond
// its block's wait: the decision at the wait's end, the requestor's answer
// to the report and the write of its end.
const followBound = 2 * time.Minute

// endRetry is how often the end of a report the requestor took on its
// association is written again when the write fails.
const endRetry = time.Second

// follow decides a request in the background after its N-ACTION was
// acknowledged, and reports it on its association through report. The
// request stays held, so no pass reports it, until it is ended or left to
// a pass; release lets it go once follow is done.
func (s *Service) follow(ctx context.Context, p tenant.Pipeline, r Request, rec tenant.CommitmentRecord, wait time.Duration,
	handed chan tenant.CommitmentRecord, stopping func() bool, report ReportFunc, release func()) {
	// The handler's context ends with the N-ACTION's answer; the follow
	// keeps its values, is bounded on its own, and ends when the service
	// stops, so a listener's stop is never held by it.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wait+followBound)
	unhook := context.AfterFunc(s.stop.ctx, cancel)
	s.following.Add(1)
	go func() {
		defer s.following.Done()
		defer cancel()
		defer unhook()
		defer release()
		if _, err := s.hold(fctx, p, r, rec, wait, handed, stopping, report); err != nil {
			// Not decided and not answered: what was kept stays owed, and
			// a pass decides and reports it.
			s.log.Warn("commitment: a request answered later could not be decided", "kind", fault.KindOf(err).String())
		}
	}()
}

// Stop ends every request followed after its N-ACTION's answer and returns
// once each has been reported or left to a pass. A listener calls it as it
// stops, after its associations have ended, so no report outlives it and
// the stop is not held by an end that cannot be written: a report taken
// whose end is not yet written is remembered (taken), and a pass of this
// service writes the end rather than report it again.
func (s *Service) Stop() {
	s.stop.cancel()
	s.following.Wait()
}

// reportOnAssociation sends a decided request's report on its association
// and records how it went. The report goes before its end is written, so a
// report the association could not carry is never recorded as delivered:
//
//   - taken: the commitment is ended reported on its association
//     (endOnAssociation), since a pass that found it still owed would
//     report it a second time;
//   - not sent there: nothing is written, and once the request is released
//     a pass reports it on a new association to its sender, or, with none,
//     ends it undelivered;
//   - refused by the requestor: recorded as a failed attempt, retried on a
//     new association after the first delay, or, with no sender, ended
//     undelivered.
func (s *Service) reportOnAssociation(ctx context.Context, p tenant.Pipeline, rec tenant.CommitmentRecord, result *Result, report ReportFunc) {
	err := report(ctx, result)
	switch {
	case err == nil:
		s.endOnAssociation(ctx, p, rec)
	case errors.Is(err, ErrNotReported) || ctx.Err() != nil:
	case rec.Sender == "":
		s.end(ctx, p, rec, tenant.CommitmentUndelivered, err.Error())
	default:
		if err := p.CommitmentReportFailed(ctx, rec.ID, s.now().Add(delayAfter(rec.Attempts+1)), err.Error()); err != nil {
			s.log.Warn("commitment: a failed report could not be recorded", "kind", fault.KindOf(err).String())
		}
	}
}

// endOnAssociation ends a commitment whose report the requestor took on its
// association, writing it again each endRetry while the database is
// unavailable and ctx lasts. An end not written then (another error, the
// follow's bound, the service stopping) is remembered as taken, and the
// passes write it in place of a second report (endTaken).
func (s *Service) endOnAssociation(ctx context.Context, p tenant.Pipeline, rec tenant.CommitmentRecord) {
	for {
		err := s.writeTakenEnd(ctx, p, rec)
		if err == nil {
			return
		}
		retry := fault.KindOf(err) == fault.Unavailable
		if retry {
			select {
			case <-ctx.Done():
				retry = false
			case <-time.After(endRetry):
			}
		}
		if !retry {
			s.log.Warn("commitment: a report taken on its association could not be recorded; a pass records it", "kind", fault.KindOf(err).String())
			s.mu.Lock()
			s.taken[rec.ID] = rec
			s.mu.Unlock()
			return
		}
	}
}

// writeTakenEnd writes the end of a commitment reported on its association.
func (s *Service) writeTakenEnd(ctx context.Context, p tenant.Pipeline, rec tenant.CommitmentRecord) error {
	_, err := p.EndCommitment(ctx, tenant.CommitmentEnd{ID: rec.ID, State: tenant.CommitmentReported, OnAssociation: true, Now: s.now()},
		s.endEntry(rec, tenant.CommitmentReported, true, ""))
	return err
}

// endTaken writes, in a pass, the end of a commitment whose report its
// requestor took on its association before its end could be written, and
// says whether rec was one: such a commitment is never reported again by
// this service, its end tried at each pass until written. A service made
// later (the listener restarted) does not know it, and may report it once
// more on a new association.
func (s *Service) endTaken(ctx context.Context, p tenant.Pipeline, id string) bool {
	s.mu.Lock()
	rec, ok := s.taken[id]
	s.mu.Unlock()
	if !ok {
		return false
	}
	if err := s.writeTakenEnd(ctx, p, rec); err != nil {
		s.log.Warn("commitment: a report taken on its association could not be recorded", "kind", fault.KindOf(err).String())
		return true
	}
	s.mu.Lock()
	delete(s.taken, id)
	s.mu.Unlock()
	return true
}
