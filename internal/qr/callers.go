// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"errors"
	"net/netip"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A caller is bounded by the certificate it proved itself with, or, without
// one, by where it calls from: an AE title is a label any program may send,
// and a program that opens associations under many titles is one caller
// still. An IPv6 address is taken by its /64, the network one host is given,
// so a host cannot pass its bounds by choosing another address of it. The
// counts live in memory, per receiver: they bound load, and a restart that
// forgets them forgets associations that are gone too.

// callers holds the per-caller counts of a Service, under its mu.
type callers struct {
	// open counts the Query/Retrieve associations open, by caller.
	open map[string]int
	// finds is each caller's C-FINDs of the minute that began at its start.
	finds map[string]*minute
	// refused is, by caller and refusal, the attempts refused since the
	// event that last reported them, and when that event was.
	refused map[refusedKey]*refused
	// events counts the events of refusals written in the minute that began
	// at its start, against maxEventsPerMinute.
	events minute
	// sweeping says a sweep of refused is scheduled; swept is when a
	// refusal last swept, at most once a sweepGap.
	sweeping bool
	swept    time.Time
	// p is the tenant's database the last refusal was reported to, which a
	// scheduled sweep reports to.
	p tenant.Pipeline
}

// minute is a count since start.
type minute struct {
	start time.Time
	n     int64
}

// refused is the refusals of one caller of one kind not yet reported, and
// the last of them.
type refused struct {
	minute
	op     string
	caller tenant.GroupCaller
}

// refusedKey is a caller's refusals of one kind; the zero caller is
// "others", where the refusals of callers past maxRefusedKeys are counted.
type refusedKey struct {
	caller  string
	refusal tenant.QRRefusal
}

// reportEvery is how often a caller's refusals of one kind are reported
// at most: one event stands for those since the last.
const reportEvery = time.Minute

// maxRefusedKeys bounds the callers whose refusals are kept apart; those of
// any caller past it are counted under "others", one entry a refusal.
const maxRefusedKeys = 4096

// maxEventsPerMinute bounds the events of refusals one receiver writes a
// minute, whatever the number of callers: one past it is left to the next
// sweep, which reports it with those after it.
const maxEventsPerMinute = 60

// sweepGap is the least time between two sweeps a refusal makes.
const sweepGap = time.Second

// eventQueue bounds the events of refusals waiting to be written; one
// past it is dropped and counted, as an audit entry of a read is.
const eventQueue = 256

// callerKey returns the key a caller is bounded by: its certificate's
// digest, or its address, an IPv6 one by its /64.
func callerKey(addr netip.Addr, cert string) string {
	if cert != "" {
		return "sha256:" + cert
	}
	addr = addr.Unmap().WithZone("")
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			return p.String()
		}
	}
	return addr.String()
}

// Opened counts a Query/Retrieve association of a caller from addr, with
// the certificate cert (empty for none), as open, against
// qr.caller-associations; the listener calls Closed when it ends.
func (s *Service) Opened(addr netip.Addr, cert string) {
	k := callerKey(addr, cert)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.callers.open == nil {
		s.callers.open = map[string]int{}
	}
	s.callers.open[k]++
}

// Closed counts one association of a caller as ended.
func (s *Service) Closed(addr netip.Addr, cert string) {
	k := callerKey(addr, cert)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.callers.open[k] <= 1 {
		delete(s.callers.open, k)
		return
	}
	s.callers.open[k]--
}

// checkCaller refuses an operation of the caller past its bounds: more
// Query/Retrieve associations open than qr.caller-associations, or, for a
// C-FIND, more C-FINDs in the minute than qr.caller-finds-per-minute. A
// C-FIND is refused Out of resources (A700, PS3.4 C.4.1.1.4), a retrieve
// A702 (C.4.2.1.5, C.4.3.1.4). A C-FIND that passes is counted.
func (s *Service) checkCaller(ctx context.Context, p tenant.Pipeline, c Caller, op string) error {
	st := s.cfg.Settings(p)
	maxOpen, err := st.QRCallerAssociations(ctx)
	if err != nil {
		return err
	}
	perMinute := 0
	if op == opFind {
		if perMinute, err = st.QRCallerFindsPerMinute(ctx); err != nil {
			return err
		}
	}
	k := callerKey(c.Address, c.CertificateSHA256)
	now := s.cfg.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.callers.open[k] > maxOpen {
		status := StatusOutOfResourcesSubOperations
		if op == opFind {
			status = StatusOutOfResources
		}
		return &Refusal{Status: status, Comment: "too many associations from this caller", refusal: tenant.QRRefusedAssociations}
	}
	if op != opFind {
		return nil
	}
	if s.callers.finds == nil {
		s.callers.finds = map[string]*minute{}
	}
	m := s.callers.finds[k]
	if m == nil || now.Sub(m.start) >= time.Minute || now.Before(m.start) {
		for a, old := range s.callers.finds {
			if now.Sub(old.start) >= time.Minute {
				delete(s.callers.finds, a)
			}
		}
		m = &minute{start: now}
		s.callers.finds[k] = m
	}
	if m.n >= int64(perMinute) {
		return &Refusal{Status: StatusOutOfResources, Comment: "too many queries a minute from this caller", refusal: tenant.QRRefusedFinds}
	}
	m.n++
	return nil
}

// RefusedAssociation records an association the listener turned away
// although the receiver answers Query/Retrieve: a caller neither its
// storing callers nor its block admit. It is audited as a refusal and
// reported by the event qr_refused, as an operation refused is (report).
// Neither blocks the listener: the audit writer takes entries in batches,
// and the event is queued.
func (s *Service) RefusedAssociation(receiver tenant.Receiver, c Caller) {
	s.refusedAssociation(receiver, c, &Refusal{Status: StatusUnableToProcess, Comment: commentNotPermitted, refusal: tenant.QRRefusedNotListed})
}

// RefusedOverLimit records, as RefusedAssociation does, an association the
// listener turned away because the callers the caller's rule admits hold as
// many as the rule lets them (tenant.QRCaller.MaxAssociations).
func (s *Service) RefusedOverLimit(receiver tenant.Receiver, c Caller) {
	s.refusedAssociation(receiver, c, &Refusal{Status: StatusOutOfResources, Comment: "the caller's rule has as many associations open as it allows",
		refusal: tenant.QRRefusedAssociations})
}

// refusedAssociation audits and reports refusal as that of an association.
func (s *Service) refusedAssociation(receiver tenant.Receiver, c Caller, refusal *Refusal) {
	p, err := s.cfg.Store()
	if err != nil {
		return
	}
	r := Request{Receiver: receiver, Caller: c}
	s.cfg.Audit(p, s.entry(r, opAssociate, "", master.OutcomeRefused, refusal.Comment, nil))
	s.report(p, r, opAssociate, refusal)
}

// report reports a refusal of a Query/Retrieve attempt of the caller by
// the event qr_refused, when err is one of those (Refusal.refusal). A
// caller's refusals of one kind are reported at most once a reportEvery,
// one event counting those since the last; the receiver writes at most
// maxEventsPerMinute such events, and keeps at most maxRefusedKeys callers
// apart, counting the rest as "others". A refusal not reported at once is
// reported by a sweep after its window (sweep), never lost unless the
// queue of events is full. Events are written by a worker (enqueue), so a
// refusal never waits for the database.
func (s *Service) report(p tenant.Pipeline, r Request, op string, err error) {
	var rf *Refusal
	if !errors.As(err, &rf) || rf.refusal == "" {
		return
	}
	now := s.cfg.Now()
	caller := tenant.GroupCaller{CalledAETitle: r.Receiver.DIMSE.AETitle}
	if tenant.ValidateAETitle(r.Caller.CallingAE) == nil {
		caller.CallingAETitle = r.Caller.CallingAE
	}
	if a := r.Caller.Address.Unmap().WithZone(""); a.IsValid() {
		caller.Address = a.String()
	}
	key := refusedKey{caller: callerKey(r.Caller.Address, r.Caller.CertificateSHA256), refusal: rf.refusal}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.callers.p = p
	if s.callers.refused == nil {
		s.callers.refused = map[refusedKey]*refused{}
	}
	// A sweep reads every caller kept: a flood of refusals sweeps at most
	// once a sweepGap, the scheduled sweep doing the rest.
	if now.Sub(s.callers.swept) >= sweepGap || now.Before(s.callers.swept) {
		s.callers.swept = now
		s.sweepLocked(r.Receiver.Name, now)
	}
	e := s.callers.refused[key]
	if e == nil && len(s.callers.refused) >= maxRefusedKeys {
		key.caller = ""
		e = s.callers.refused[key]
	}
	if e == nil {
		e = &refused{}
		s.callers.refused[key] = e
	}
	e.n++
	e.op, e.caller = op, caller
	if key.caller == "" {
		// Others stand for many callers: none of them is named.
		e.caller = tenant.GroupCaller{CalledAETitle: caller.CalledAETitle}
	}
	if e.start.IsZero() || now.Sub(e.start) >= reportEvery || now.Before(e.start) {
		s.reportLocked(r.Receiver.Name, key, e, now)
	}
	s.scheduleSweepLocked(r.Receiver.Name)
}

// reportLocked queues the event of e's refusals, when the receiver may
// write one this minute, and starts e's next window.
func (s *Service) reportLocked(receiver string, key refusedKey, e *refused, now time.Time) {
	if now.Sub(s.callers.events.start) >= time.Minute || now.Before(s.callers.events.start) {
		s.callers.events = minute{start: now}
	}
	if s.callers.events.n >= maxEventsPerMinute {
		return
	}
	s.callers.events.n++
	ev, err := tenant.NewEvent(&tenant.QRRefused{Receiver: receiver, Caller: e.caller, Operation: qrOperation(e.op),
		Refusal: key.refusal, Count: e.n}, now.UTC())
	e.start, e.n = now, 0
	if err != nil {
		s.log.Warn("qr: a refused attempt's event could not be made", "kind", fault.KindOf(err).String())
		return
	}
	s.enqueue(s.callers.p, ev)
}

// sweepLocked reports the refusals waiting past their window and forgets
// the callers with none since theirs.
func (s *Service) sweepLocked(receiver string, now time.Time) {
	for k, e := range s.callers.refused {
		if now.Sub(e.start) < reportEvery && !now.Before(e.start) {
			continue
		}
		if e.n == 0 {
			delete(s.callers.refused, k)
			continue
		}
		s.reportLocked(receiver, k, e, now)
	}
}

// scheduleSweepLocked arms the sweep of refusals waiting, once, while any
// is kept.
func (s *Service) scheduleSweepLocked(receiver string) {
	if s.callers.sweeping || len(s.callers.refused) == 0 {
		return
	}
	s.callers.sweeping = true
	time.AfterFunc(s.sweepEvery(), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.callers.sweeping = false
		s.sweepLocked(receiver, s.cfg.Now())
		s.scheduleSweepLocked(receiver)
	})
}

// sweepEvery is how often the refusals waiting are swept.
func (s *Service) sweepEvery() time.Duration {
	if s.seams.sweepEvery > 0 {
		return s.seams.sweepEvery
	}
	return reportEvery
}

// queued is an event waiting to be written to a tenant's database.
type queued struct {
	p   tenant.Pipeline
	key string
	ev  tenant.EventRecord
}

// enqueue hands an event to the worker that writes them, starting it when
// none runs; an event past eventQueue is dropped and counted. Called with
// s.mu held.
func (s *Service) enqueue(p tenant.Pipeline, ev tenant.EventRecord) {
	select {
	case s.queue <- queued{p: p, key: s.cfg.NewID(), ev: ev}:
	default:
		s.dropped++
		s.log.Warn("qr: a refused attempt's event was dropped: too many waiting", "dropped", strconv.FormatInt(s.dropped, 10))
		return
	}
	if s.writing {
		return
	}
	s.writing = true
	go s.writeEvents()
}

// writeEvents writes the events queued until none is left, each within a
// bound so a database that does not answer holds no more than the queue.
func (s *Service) writeEvents() {
	for {
		s.mu.Lock()
		var q queued
		select {
		case q = <-s.queue:
		default:
			s.writing = false
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		events, ok := q.p.(tenant.Events)
		if !ok {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), eventWrite)
		_, err := events.AppendEvents(ctx, []tenant.EventAppend{{Key: q.key, Event: q.ev}})
		cancel()
		if err != nil {
			s.log.Warn("qr: a refused attempt's event could not be written", "kind", fault.KindOf(err).String())
		}
	}
}

// eventWrite bounds the write of one event of refusals.
const eventWrite = 10 * time.Second

// qrOperation returns an audit entry's method as the event names it.
func qrOperation(op string) tenant.QROperation {
	switch op {
	case opFind:
		return tenant.QROperationFind
	case opMove:
		return tenant.QROperationMove
	case opGet:
		return tenant.QROperationGet
	}
	return tenant.QROperationAssociate
}
