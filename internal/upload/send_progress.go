// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"time"
)

// clock keeps, from the first answer that carries one, the server's clock
// less this machine's: the answer's Date (whole seconds, so up to a second
// behind) less this machine's clock as the answer came, which the request's
// way back makes later still, so the offset errs early, never late.
func (s *sender) clock(date time.Time, _ time.Time) {
	if date.IsZero() {
		return
	}
	off := time.Until(date)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasOffset {
		s.offset, s.hasOffset = off, true
	}
}

// began keeps when the first request began, by this machine's clock.
func (s *sender) began(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.first.IsZero() || t.Before(s.first) {
		s.first = t
	}
}

// sinceTime is the server's clock a little before the first request began:
// the request's start moved to the server's clock by the offset, less two
// seconds for the Date's whole-second precision. With no Date from the
// server, this machine's clock less a minute, for a clock that runs fast.
// A request that never began gives the send's own start.
func (s *sender) sinceTime() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	first := s.first
	if first.IsZero() {
		first = s.sent.Started
	}
	if !s.hasOffset {
		return first.Add(-time.Minute)
	}
	return first.Add(s.offset - 2*time.Second)
}

// without is list less one value.
func without(list []int, v int) []int {
	out := make([]int, 0, len(list))
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

// settle gives files of a study their outcome, once: a file already
// settled keeps its first.
func (s *sender) settle(study int, files []int, r FileResult) {
	s.mu.Lock()
	sp := &s.progress.Studies[study]
	for _, idx := range files {
		if s.sent.Results[study][idx].Outcome != "" {
			continue
		}
		s.sent.Results[study][idx] = r
		size := s.plan.Studies[study].Files[idx].Size
		sp.Done++
		sp.Bytes += size
		s.progress.FilesDone++
		s.progress.BytesDone += size
		switch r.Outcome {
		case Stored, Warned:
			sp.Stored++
		case Refused:
			sp.Refused++
		case Dropped:
			sp.Dropped++
		}
	}
	s.mu.Unlock()
	s.report()
}

// counted counts a request sent.
func (s *sender) counted() {
	s.mu.Lock()
	s.sent.Requests++
	s.mu.Unlock()
}

// retried counts a request about to be sent again.
func (s *sender) retried() {
	s.mu.Lock()
	s.sent.Retries++
	s.mu.Unlock()
}

// waiting records why the send waits, and tells.
func (s *sender) waiting(why string) {
	s.mu.Lock()
	s.progress.Waiting = why
	s.mu.Unlock()
	s.report()
}

// report tells OnProgress the progress as it stands, one call at a time.
func (s *sender) report() {
	if s.o.OnProgress == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.progress
	p.Studies = append([]StudyProgress(nil), s.progress.Studies...)
	p.Streamed = s.streamed.Load()
	if el := time.Since(s.sent.Started).Seconds(); el > 0 {
		p.Rate = float64(p.Streamed) / el
	}
	s.o.OnProgress(p)
}
