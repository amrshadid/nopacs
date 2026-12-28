// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// job is one request of a send: a study and the indexes of its files.
type job struct {
	study int
	files []int
}

// sender is one send in progress.
type sender struct {
	soft context.Context
	hard context.Context
	// waits ends with soft, or as soon as a request finds the key
	// refused (refuse), so a worker waiting out a busy server's wait
	// stops then, not when the wait is over.
	waits  context.Context
	refuse context.CancelFunc
	store  Store
	plan   *Plan
	o      SendOptions

	mu       sync.Mutex
	sent     *Sent
	progress Progress
	streamed atomic.Int64
	// first is this machine's clock when the first request began; offset
	// is the server's clock less this machine's, from the first answer
	// that carried a Date, and hasOffset says one did.
	first     time.Time
	offset    time.Duration
	hasOffset bool
	fatal     error
}

// Send sends the plan's files through store to the receiver, study by
// study, in requests bounded by the options, Parallel at once, and returns
// what became of each file. A file whose request got no answer is sent
// again, up to Attempts times; a 429 or 503 is waited out by its
// Retry-After; files the answer does not list are sent once more. When ctx
// ends, no new request starts, the requests in flight have Grace to be
// answered, and every file not answered is reported NotSent or
// Unconfirmed, with Stopped set. A refused key (401, 403) or a tenant
// without the service (404) ends the send with an error, returned with
// what was sent before it.
func Send(ctx context.Context, store Store, plan *Plan, o SendOptions) (*Sent, error) {
	o = o.withDefaults()
	hard, cancelHard := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelHard()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			t := time.NewTimer(o.Grace)
			defer t.Stop()
			select {
			case <-t.C:
				cancelHard()
			case <-done:
			}
		case <-done:
		}
	}()
	waits, refuse := context.WithCancel(ctx)
	defer refuse()
	s := &sender{soft: ctx, hard: hard, waits: waits, refuse: refuse, store: store, plan: plan, o: o,
		sent: &Sent{Started: time.Now(), Results: make([][]FileResult, len(plan.Studies))}}
	s.progress.Studies = make([]StudyProgress, len(plan.Studies))
	for i, st := range plan.Studies {
		s.sent.Results[i] = make([]FileResult, len(st.Files))
		s.progress.Studies[i].Files = len(st.Files)
		s.progress.FilesTotal += len(st.Files)
		s.progress.BytesTotal += st.Bytes
	}
	jobs, inOrder := planJobs(plan, o.MaxRequestBytes, o.MaxParts)
	defer closeArchives(plan)
	s.report()
	queue := make(chan job)
	var wg sync.WaitGroup
	for range o.Parallel {
		wg.Go(func() {
			for j := range queue {
				s.run(j)
			}
		})
	}
	for _, j := range jobs {
		queue <- j
	}
	close(queue)
	wg.Wait()
	// The entries of a tar go one request at a time, in the archive's order,
	// so the tar is read once from its start.
	for _, j := range inOrder {
		s.run(j)
	}
	s.sent.Ended = time.Now()
	s.sent.Since = s.sinceTime()
	s.sent.Stopped = ctx.Err() != nil
	return s.sent, s.fatal
}

// withDefaults fills what the options left unset.
func (o SendOptions) withDefaults() SendOptions {
	if o.MaxRequestBytes <= 0 {
		o.MaxRequestBytes = DefaultRequestBytes
		if r := o.Receiver.MaxRequestBytes - requestOverhead; o.Receiver.MaxRequestBytes > requestOverhead && r < o.MaxRequestBytes {
			o.MaxRequestBytes = r
		}
	}
	if o.MaxParts <= 0 {
		o.MaxParts = DefaultParts
	}
	if o.Parallel <= 0 {
		o.Parallel = DefaultParallel
	}
	o.Parallel = min(o.Parallel, MaxParallel)
	if o.Attempts <= 0 {
		o.Attempts = DefaultAttempts
	}
	if o.MaxWait <= 0 {
		o.MaxWait = DefaultMaxWait
	}
	if o.Grace <= 0 {
		o.Grace = DefaultGrace
	}
	return o
}

// wait waits d, or until the send is stopped or the key is refused.
func (s *sender) wait(d time.Duration) error {
	if s.o.test.wait != nil {
		return s.o.test.wait(s.waits, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-s.waits.Done():
		return s.waits.Err()
	}
}

// stopped says whether no new request may start: the send was stopped, or
// a request found the key refused.
func (s *sender) stopped() bool {
	if s.soft.Err() != nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fatal != nil
}

// run sends one job's files until each has an outcome.
func (s *sender) run(j job) {
	pending := j.files
	lost, waits := 0, 0
	retriedOwed := false
	for len(pending) > 0 {
		if s.stopped() {
			detail := "the upload stopped before it was sent"
			s.mu.Lock()
			if s.fatal != nil {
				detail = fault.Message(s.fatal)
			}
			s.mu.Unlock()
			s.settle(j.study, pending, FileResult{Outcome: NotSent, Detail: detail})
			return
		}
		res := s.request(j.study, pending)
		pending = res.again
		switch {
		case res.split:
			if len(pending) == 1 {
				s.settle(j.study, pending, FileResult{Outcome: Refused, Detail: fmt.Sprintf("larger than the server takes in one request (HTTP %d)", res.status)})
				return
			}
			// The second half runs now as a request of its own; the first
			// half goes on in this loop.
			mid := len(pending) / 2
			s.retried()
			if inTar(s.plan.Studies[j.study].Files[pending[0]]) {
				// In the archive's order: the other way round would read the
				// tar from its start once more.
				s.run(job{study: j.study, files: append([]int(nil), pending[:mid]...)})
				pending = pending[mid:]
				continue
			}
			s.run(job{study: j.study, files: append([]int(nil), pending[mid:]...)})
			pending = pending[:mid]
		case res.fatal != nil:
			s.mu.Lock()
			if s.fatal == nil {
				s.fatal = res.fatal
			}
			s.mu.Unlock()
			s.refuse()
			s.settle(j.study, pending, FileResult{Outcome: NotSent, Detail: fault.Message(res.fatal)})
			return
		case res.waitFor > 0:
			waits++
			if waits > maxWaits {
				s.settle(j.study, pending, FileResult{Outcome: Unconfirmed, Detail: "the server asked to wait too many times"})
				return
			}
			s.waiting(fmt.Sprintf("the server is busy (HTTP %d): waiting %s", res.status, res.waitFor.Round(time.Second)))
			err := s.wait(res.waitFor)
			s.waiting("")
			if err != nil {
				continue // stopped: the loop settles the rest
			}
			s.retried()
		case res.lost != "":
			lost++
			if lost >= s.o.Attempts {
				s.settle(j.study, pending, FileResult{Outcome: Unconfirmed, Detail: res.lost + fmt.Sprintf(" (%d tries)", lost)})
				return
			}
			back := time.Duration(1<<min(lost-1, 5)) * time.Second
			s.waiting(res.lost + ": sending again in " + back.String())
			err := s.wait(back)
			s.waiting("")
			if err != nil {
				continue
			}
			s.retried()
		case len(pending) > 0:
			// The answer did not list these: sent once more by themselves,
			// then reported unconfirmed.
			if retriedOwed {
				s.settle(j.study, pending, FileResult{Outcome: Unconfirmed, Detail: "the server's answer did not list it"})
				return
			}
			retriedOwed = true
			s.retried()
		}
	}
}
