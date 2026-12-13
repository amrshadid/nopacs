// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/fault"
)

// The bounds of the requests an upload sends, past the receiver's own.
const (
	// DefaultRequestBytes bounds one request's files to 256 MiB, below a
	// receiver's request bound when that is larger: a request lost on the
	// way is sent again whole, so a smaller one costs less to repeat and
	// shows its answer sooner.
	DefaultRequestBytes = 256 << 20
	// DefaultParts bounds one request to 500 files, far below the 10000
	// parts a NoPACs receiver reads in one request.
	DefaultParts = 500
	// DefaultParallel is how many requests are in flight at once.
	DefaultParallel = 2
	// MaxParallel bounds Parallel.
	MaxParallel = 8
	// DefaultAttempts is how many times a request that got no answer, or a
	// server failure (5xx), is sent before its files are reported
	// unconfirmed.
	DefaultAttempts = 5
	// maxWaits bounds the times a request waits for a server that asked it
	// to (429, 503) before its files are reported unconfirmed.
	maxWaits = 30
	// DefaultMaxWait is the longest one wait the server asks for is
	// honored: a server that asks for an hour is asked again sooner.
	DefaultMaxWait = 2 * time.Minute
	// defaultWait is the wait when a 429 or 503 names none.
	defaultWait = 5 * time.Second
	// DefaultGrace is how long a request in flight may go on after the
	// upload is stopped (Ctrl-C), so its answer says what became of its
	// files; past it the request is cut.
	DefaultGrace = 30 * time.Second
	// answerBound is how long the answer may take once a request's last
	// part is sent: the server answers once each part is kept, which takes
	// a moment, not this long.
	answerBound = 5 * time.Minute
	// requestOverhead is room a request's body takes past its files: the
	// multipart boundaries and part headers.
	requestOverhead = 64 << 10
)

// Outcome is what the answer said of one file. Its values are fixed words.
type Outcome string

// The outcomes of a file sent.
const (
	// Stored: the server kept the file and will archive it, hold it as a
	// duplicate, or quarantine it (Follow says which).
	Stored Outcome = "stored"
	// Warned: kept, with a warning reason (PS3.18 10.5.3, Table I.2-3).
	Warned Outcome = "warned"
	// Refused: the answer listed it as not kept, with its failure reason.
	Refused Outcome = "refused"
	// Unconfirmed: sent, and no answer said what became of it: the
	// connection was lost too often, or the server did not list it.
	// Running the upload again sends it again.
	Unconfirmed Outcome = "unconfirmed"
	// NotSent: the upload stopped before it was sent, or it changed on
	// this machine after the scan.
	NotSent Outcome = "not_sent"
)

// FileResult is what became of one file of the plan.
type FileResult struct {
	Outcome Outcome `json:"outcome"`
	// Reason is the failure or warning reason the answer gave, 0 for none.
	Reason uint16 `json:"reason,omitempty"`
	// Detail says it in words.
	Detail string `json:"detail,omitempty"`
}

// StudyProgress is how far one study of the plan is.
type StudyProgress struct {
	Files   int   `json:"files"`
	Done    int   `json:"done"`
	Stored  int   `json:"stored"`
	Refused int   `json:"refused"`
	Bytes   int64 `json:"bytes"`
}

// Progress is how far a send is. Every field is a copy.
type Progress struct {
	FilesTotal int   `json:"filesTotal"`
	BytesTotal int64 `json:"bytesTotal"`
	// FilesDone counts the files with an outcome; BytesDone sums their
	// sizes.
	FilesDone int   `json:"filesDone"`
	BytesDone int64 `json:"bytesDone"`
	// Streamed counts every byte sent, a request sent again included.
	Streamed int64 `json:"bytesStreamed"`
	// Rate is the bytes sent per second since the first request.
	Rate float64 `json:"rate"`
	// Waiting says why the send waits now, empty when it does not.
	Waiting string          `json:"waiting,omitempty"`
	Studies []StudyProgress `json:"studies"`
}

// SendOptions are how a send goes.
type SendOptions struct {
	// Receiver is the receiver the requests go to; its bounds bound them.
	Receiver Receiver
	// MaxRequestBytes and MaxParts bound one request; zero is
	// DefaultRequestBytes (or the receiver's bound, when smaller) and
	// DefaultParts.
	MaxRequestBytes int64
	MaxParts        int
	// Parallel is how many requests are in flight at once; zero is
	// DefaultParallel.
	Parallel int
	// Attempts, MaxWait and Grace: zero is DefaultAttempts,
	// DefaultMaxWait and DefaultGrace.
	Attempts int
	MaxWait  time.Duration
	Grace    time.Duration
	// OnProgress, when set, is told the progress after each change. It is
	// called from the requests' goroutines, one call at a time.
	OnProgress func(Progress)

	// test holds what a test changes.
	test sendSeams
}

// sendSeams are what a test of this package changes about a send.
type sendSeams struct {
	// wait waits d or until ctx ends; nil waits on a timer.
	wait func(ctx context.Context, d time.Duration) error
}

// Sent is what a send did: an outcome for each file of the plan.
type Sent struct {
	// Results holds, for each study of the plan, the outcome of each file,
	// in the plan's order.
	Results [][]FileResult `json:"-"`
	// Started and Ended are this machine's clock around the send.
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended"`
	// Since is the server's clock a little before the first request
	// began: this machine's start of it, moved by the server's clock as the
	// first answer's Date header gave it (this machine's clock less a
	// minute when no answer gave one). A file the upload sent arrived after
	// it.
	Since time.Time `json:"-"`
	// Requests counts the requests sent, Retries those sent again.
	Requests int `json:"requests"`
	Retries  int `json:"retries"`
	// Stopped says the send was stopped before every file was sent.
	Stopped bool `json:"stopped"`
}

// Requests splits a study's files into requests: consecutive files, each
// request at most maxParts files and maxBytes bytes of files, a file larger
// than maxBytes alone in its own. It returns each request as the indexes of
// its files.
func Requests(files []File, maxBytes int64, maxParts int) [][]int {
	var out [][]int
	var cur []int
	var bytes int64
	for i, f := range files {
		if len(cur) > 0 && (len(cur) >= maxParts || bytes+f.Size > maxBytes) {
			out = append(out, cur)
			cur, bytes = nil, 0
		}
		cur = append(cur, i)
		bytes += f.Size
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// FileBound is the largest file the receiver can take in a request: its
// file bound, and room for one file in its request bound.
func (r Receiver) FileBound() int64 {
	bound := r.MaxFileBytes
	if r.MaxRequestBytes > requestOverhead {
		if b := r.MaxRequestBytes - requestOverhead; bound <= 0 || b < bound {
			bound = b
		}
	}
	return bound
}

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
	var jobs []job
	for i, st := range plan.Studies {
		s.sent.Results[i] = make([]FileResult, len(st.Files))
		s.progress.Studies[i].Files = len(st.Files)
		s.progress.FilesTotal += len(st.Files)
		s.progress.BytesTotal += st.Bytes
		for _, idx := range Requests(st.Files, o.MaxRequestBytes, o.MaxParts) {
			jobs = append(jobs, job{study: i, files: idx})
		}
	}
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

// attempt is what one request said: the files to send again, and why.
type attempt struct {
	again []int
	// waitFor is the wait a 429 or 503 asked for.
	waitFor time.Duration
	status  int
	// lost says why the request got no usable answer, empty when it got one.
	lost  string
	fatal error
	// split says the request was too large for the server (413): its files
	// go again in smaller requests.
	split bool
}

// request sends one request of a study's files and gives each file the
// answer has an outcome for its outcome.
func (s *sender) request(study int, files []int) attempt {
	st := s.plan.Studies[study]
	ctx, cancel := context.WithCancel(s.hard)
	defer cancel()
	var bound *time.Timer
	defer func() {
		if bound != nil {
			bound.Stop()
		}
	}()
	var opened []int
	var changed []int
	i := 0
	next := func() (io.Reader, error) {
		for i < len(files) {
			idx := files[i]
			i++
			r, err := s.open(st.Files[idx], study)
			if err != nil {
				changed = append(changed, idx)
				continue
			}
			opened = append(opened, idx)
			return r, nil
		}
		if bound == nil {
			bound = time.AfterFunc(answerBound, cancel)
		}
		return nil, io.EOF
	}
	started := time.Now()
	s.began(started)
	ans, err := s.store.Store(ctx, st.UID, next)
	for _, idx := range changed {
		s.settle(study, []int{idx}, FileResult{Outcome: NotSent, Detail: "it changed on this machine after the scan, or could not be read: scan again"})
	}
	// The files the request never reached (it ended before asking for
	// them: a cut, an early refusal, a busy answer) were not sent: they go
	// back with whatever the request's end says, so a wait or a retry sends
	// them and a refused key settles them with its reason.
	unreached := append([]int(nil), files[i:]...)
	res := s.outcome(study, opened, started, ans, err)
	res.again = append(res.again, unreached...)
	if len(opened) == 0 && len(unreached) > 0 && res.waitFor == 0 && res.lost == "" && res.fatal == nil && !res.split {
		res.lost = "the server answered before any file was sent"
	}
	return res
}

// outcome reads how one request ended for the files it opened.
func (s *sender) outcome(study int, opened []int, started time.Time, ans Answer, err error) attempt {
	st := s.plan.Studies[study]
	if len(opened) == 0 {
		switch {
		case err == nil:
			s.clock(ans.Date, started)
			return s.answered(study, opened, ans)
		case s.hard.Err() != nil || s.soft.Err() != nil:
			return attempt{}
		}
		return attempt{lost: "the connection was lost"}
	}
	s.counted()
	var ce *changedError
	switch {
	case errors.As(err, &ce):
		// A file changed while it was sent: the request was cut there; it
		// is set aside and the others are sent again.
		s.settle(study, []int{ce.index(opened, st.Files)}, FileResult{Outcome: NotSent, Detail: "it changed on this machine while it was sent: scan again"})
		return attempt{again: without(opened, ce.index(opened, st.Files)), lost: "a file changed while it was sent"}
	case errors.Is(err, errUnreadableAnswer):
		s.clock(ans.Date, started)
		return attempt{again: opened, lost: "the server's answer could not be read"}
	case err != nil:
		if s.hard.Err() != nil || s.soft.Err() != nil {
			s.settle(study, opened, FileResult{Outcome: Unconfirmed, Detail: "the upload stopped while it was being sent; running it again sends it again"})
			return attempt{}
		}
		return attempt{again: opened, lost: "the connection was lost"}
	}
	s.clock(ans.Date, started)
	return s.answered(study, opened, ans)
}

// answered reads one answer: a status that refuses the request whole, or
// the account of each instance (PS3.18 10.5.3).
func (s *sender) answered(study int, opened []int, ans Answer) attempt {
	st := s.plan.Studies[study]
	switch code := ans.Status; {
	case code == http.StatusServiceUnavailable && (ans.Reason == reasonStorageNearlyFull || ans.Reason == reasonIncomingNearlyFull):
		// A disk below its reserve stays so until someone acts: waiting up to
		// an hour for it would only hide why the upload does not move.
		what := "the archive's storage is below its free-space reserve; free space or raise the reserve, then run the upload again"
		if ans.Reason == reasonIncomingNearlyFull {
			what = "the archive's incoming area is below its free-space reserve; free space or raise the reserve, then run the upload again"
		}
		return attempt{again: opened, fatal: fault.New(fault.Precondition, what)}
	case code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable:
		wait := ans.RetryAfter
		if wait <= 0 {
			wait = defaultWait
		}
		return attempt{again: opened, waitFor: min(wait, s.o.MaxWait), status: code}
	case code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusProxyAuthRequired:
		return attempt{again: opened, fatal: fault.New(fault.Denied, fmt.Sprintf("the server refused the key (HTTP %d): the receiver %s must be enabled and list it, and the key must hold writer or more on the tenant", code, s.o.Receiver.Name))}
	case code == http.StatusNotFound:
		return attempt{again: opened, fatal: fault.New(fault.NotFound, "the server has no STOW-RS service for the tenant at this address (HTTP 404)")}
	case code >= 300 && code < 400:
		return attempt{again: opened, fatal: fault.New(fault.Invalid, fmt.Sprintf("the server answered a redirect (HTTP %d), which is not followed: check the server address", code))}
	case code == http.StatusRequestEntityTooLarge:
		// The server keeps what it held whole before its bound, so the
		// request is sent again in halves; what it already has comes back
		// as duplicates.
		return attempt{again: opened, split: true, status: code}
	case code == http.StatusRequestTimeout || code >= 500:
		return attempt{again: opened, lost: fmt.Sprintf("the server failed the request (HTTP %d)", code)}
	}
	if ans.Result == nil || len(ans.Result.Stored)+len(ans.Result.Failed) == 0 {
		if ans.Status >= 200 && ans.Status < 300 {
			// Stored, and the server said no more.
			s.settle(study, opened, FileResult{Outcome: Stored})
			return attempt{}
		}
		s.settle(study, opened, FileResult{Outcome: Refused, Detail: fmt.Sprintf("the request was refused whole (HTTP %d)%s", ans.Status, refusalWords(ans.Body))})
		return attempt{}
	}
	stored := map[string]uint16{}
	failed := map[string]uint16{}
	for _, x := range ans.Result.Stored {
		stored[strings.TrimSpace(x.SOPInstanceUID)] = x.WarningReason
	}
	for _, x := range ans.Result.Failed {
		failed[strings.TrimSpace(x.SOPInstanceUID)] = x.FailureReason
	}
	var again []int
	for _, idx := range opened {
		u := st.Files[idx].SOPInstanceUID
		if w, ok := stored[u]; ok {
			r := FileResult{Outcome: Stored}
			if w != 0 {
				r = FileResult{Outcome: Warned, Reason: w, Detail: WarningWords(w)}
			}
			s.settle(study, []int{idx}, r)
			continue
		}
		if f, ok := failed[u]; ok {
			s.settle(study, []int{idx}, FileResult{Outcome: Refused, Reason: f, Detail: FailureWords(f)})
			continue
		}
		again = append(again, idx)
	}
	return attempt{again: again}
}

// refusalWords is the start of the server's own words for a refusal, on
// one line, for the detail: at most 200 characters.
func refusalWords(body string) string {
	body = strings.Join(strings.Fields(body), " ")
	if body == "" {
		return ""
	}
	if len(body) > 200 {
		cut := 200
		for cut > 0 && !utf8.RuneStart(body[cut]) {
			cut--
		}
		body = body[:cut] + "..."
	}
	return ": " + body
}

// FailureWords says a Failure Reason of a refused instance (PS3.18 Table
// I.2-2, PS3.4 Annex B) in words, with its number.
func FailureWords(code uint16) string {
	var w string
	switch {
	case code == 0x0110:
		w = "processing failure"
	case code == 0x0111:
		w = "duplicate SOP instance: the archive holds this instance as another file, or under another study or series; the file is held in quarantine"
	case code == 0x0112:
		w = "no such object instance"
	case code == 0x0117:
		w = "invalid object instance"
	case code == 0x0122:
		w = "SOP class not supported"
	case code == 0x0124:
		w = "not authorized"
	case code == 0xC122:
		w = "transfer syntax not supported"
	case code&0xFF00 == 0xA700:
		w = "refused, out of resources: the archive cannot take it now, or it is larger than the receiver takes; send it again later"
	case code&0xFF00 == 0xA900:
		w = "the file is not of the study the request named"
	case code&0xF000 == 0xC000:
		w = "the server cannot understand it as a DICOM file"
	default:
		w = "refused"
	}
	return fmt.Sprintf("%s (%04XH)", w, code)
}

// WarningWords says a Warning Reason of a stored instance (PS3.18 Table
// I.2-3) in words, with its number.
func WarningWords(code uint16) string {
	var w string
	switch code {
	case 0xB000:
		w = "stored with attributes coerced"
	case 0xB006:
		w = "stored with elements discarded"
	case 0xB007:
		w = "stored, though it does not match its SOP class"
	default:
		w = "stored with a warning"
	}
	return fmt.Sprintf("%s (%04XH)", w, code)
}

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

// changedError is a file whose bytes did not match its size at the scan
// as it was sent.
type changedError struct{ path string }

// Error says which file, by its path on this machine.
func (e *changedError) Error() string { return "upload: " + e.path + " changed while it was sent" }

// index is the index of the changed file among the opened ones.
func (e *changedError) index(opened []int, files []File) int {
	for _, idx := range opened {
		if files[idx].Path == e.path {
			return idx
		}
	}
	return opened[len(opened)-1]
}

// open opens a file of the plan for its part of a request: it must still
// be a regular file of the size the scan read (for a file of a disc, the
// very file the scan looked at, reached through the disc's folder), and it
// is read to exactly that size, counted as it goes.
func (s *sender) open(f File, study int) (io.Reader, error) {
	fh, err := f.openRead()
	if errors.Is(err, errChanged) {
		return nil, &changedError{path: f.Path}
	}
	if err != nil {
		return nil, err
	}
	info, err := fh.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size {
		_ = fh.Close()
		return nil, &changedError{path: f.Path}
	}
	return &partFile{f: fh, path: f.Path, left: f.Size, s: s}, nil
}

// partFile is one file's bytes as a part of a request: exactly the size the
// scan read, a file grown or cut since ending the request with a
// changedError.
type partFile struct {
	f    *os.File
	path string
	left int64
	s    *sender
}

// Read reads the file's next bytes.
func (p *partFile) Read(b []byte) (int, error) {
	if p.left <= 0 {
		// The size the scan read is reached: one more byte means it grew.
		var one [1]byte
		if n, _ := p.f.Read(one[:]); n > 0 {
			return 0, &changedError{path: p.path}
		}
		return 0, io.EOF
	}
	if int64(len(b)) > p.left {
		b = b[:p.left]
	}
	n, err := p.f.Read(b)
	p.left -= int64(n)
	p.s.streamed.Add(int64(n))
	if err == io.EOF && p.left > 0 {
		return n, &changedError{path: p.path}
	}
	if err == io.EOF {
		err = nil
	}
	return n, err
}

// Close closes the file.
func (p *partFile) Close() error { return p.f.Close() }
