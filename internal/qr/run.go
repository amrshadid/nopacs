// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/send"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The pacing of a retrieve's writes to its job.
const (
	// progressItems is how many instances settle between two writes of a
	// retrieve's progress, at most.
	progressItems = 100
	// progressEvery is the longest a retrieve goes without writing its
	// progress while instances settle.
	progressEvery = 2 * time.Second
	// closeWait bounds the wait, after the last instance was taken, for
	// the library's outcome of each one it took. The library gives every
	// outcome before its final response, so the bound is only met when it
	// is stuck sending the last instance to a peer that takes nothing.
	closeWait = 2 * time.Minute
	// decodeWait bounds the wait of a C-MOVE, or of one instance of a
	// C-GET, for its place among the server's transcodes: the requestor is
	// sent nothing while it waits.
	decodeWait = 30 * time.Second
)

// errNotPlanned is an instance whose SOP class or transfer syntax neither
// its series' metadata file nor its own file meta information says.
var errNotPlanned = errors.New("qr: the instance's SOP class or transfer syntax is not known")

// errDisagrees is an instance whose file meta information names another
// SOP class or transfer syntax than its series' metadata file: the context
// it was planned on is not the one its bytes need.
var errDisagrees = errors.New("qr: the instance's file meta information disagrees with its series' metadata")

// The fixed phrases a retrieve's job failure says why with: never a value
// of the instance, nor an error's own text.
const (
	whyNotPlanned        = "its SOP class or transfer syntax is not known"
	whyDisagrees         = "its file meta information disagrees with its series' metadata"
	whyNoReadSlot        = "too many reads of archived bytes were open"
	whyNoDecodeSlot      = "no place to hold the instance decoded was free, with too many instances being converted"
	whyTooLarge          = "larger than transcode.max-bytes, and the peer accepted no context of its stored syntax"
	whyDamaged           = "its stored bytes do not match their checksum"
	whyNoClassContext    = "the peer accepted no presentation context for its SOP class"
	whyNoSyntaxContext   = "the peer accepted no presentation context for its SOP class in its stored syntax"
	whyUndecoded         = "its stored syntax is not one the archive decodes, and the peer accepted no context of it"
	whyDestination       = "the move destination could not be reached"
	whyCanceled          = "the retrieve was canceled before it was sent"
	whyAssociationEnded  = "the association with the requestor ended before it was sent"
	whyNotSent           = "it was not sent whole, or the peer gave no answer"
	whyPeerRefused       = "the peer refused it"
	whyPeerWarning       = "the peer accepted it with a warning"
	whyStoredUnavailable = "its stored bytes could not be read"
)

// Run sends a planned retrieve: a job of kind qr_move or qr_get, made
// running, and each instance handed to emit, which returns once the DICOM
// library has taken it (or with ctx's error when the retrieve is over);
// the library opens it (Item.Open), sends it, and reports how it ended
// (Item.Done), every item it took before its final response. What the job
// records of an instance is that outcome: sent when the peer answered
// Success, warned when it answered a warning (0001, Bxxx), refused with why
// otherwise: a failure status, no context accepted for it, a destination
// that could not be reached, a cancel, the requestor gone, an instance that
// could not be read, decoded or re-encoded. So the job's counts and its
// audit entry agree with the Failed SOP Instance UID List the requestor is
// sent. An instance never taken is not counted, and remains. The job ends
// canceled when the requestor canceled it (ctx ended), failed when the
// receiver stopped, and otherwise by what was sent, with the operation's
// audit entry in the same transaction. A retrieve past qr.max-retrieves of
// the receiver is refused A702 before its job is made.
func (s *Service) Run(ctx context.Context, rv *Retrieval, emit func(Item) error) error {
	limit, err := s.cfg.Settings(rv.p).QRMaxRetrieves(ctx)
	if err != nil {
		return err
	}
	if !s.acquire(limit) {
		err := &Refusal{Status: StatusOutOfResourcesSubOperations, Comment: "too many retrieves in progress; try again later"}
		s.cfg.Audit(rv.p, s.entry(rv.r.Request, rv.r.op(), rv.level, master.OutcomeRefused, err.Comment,
			map[string]string{detailInstances: strconv.Itoa(rv.Count())}))
		return err
	}
	defer s.release()
	kind := tenant.JobQRMove
	if rv.r.Get {
		kind = tenant.JobQRGet
	}
	callingAE := rv.r.Caller.CallingAE
	if tenant.ValidateAETitle(callingAE) != nil {
		callingAE = ""
	}
	address := ""
	if rv.r.Caller.Address.IsValid() {
		address = rv.r.Caller.Address.String()
	}
	kept, err := s.cfg.Settings(rv.p).FailuresKept(ctx)
	if err != nil {
		return err
	}
	job, err := rv.p.StartQRJob(ctx, tenant.QRJobStart{ID: s.cfg.NewID(), Kind: kind, Receiver: rv.r.Receiver.Name, CallingAE: callingAE,
		Address: address, Destination: rv.Destination.Name, Level: string(rv.level), Instances: int64(rv.Count()), Bytes: rv.bytes,
		Now: s.cfg.Now()})
	if err != nil {
		return err
	}
	// A C-MOVE takes no place among the server's transcodes: its
	// destination's accepted contexts, and so which of its instances are
	// converted, are seen by the DICOM library alone, so a place held for
	// the whole run would be held by every move, converting or not, and
	// starve the C-GETs and DICOMweb retrieves that convert. A move converts
	// one instance at a time, each held to transcode.max-bytes by the
	// library (Item.MaxBytes), and qr.max-retrieves bounds how many run.
	stores := s.cfg.Stores(rv.p)
	defer stores.Close()
	tr := &tracker{s: s, p: rv.p, job: job.ID, kept: kept, last: s.cfg.Now(), items: make([]itemState, rv.Count()),
		get: rv.r.Get, transcode: rv.Transcode, transcodeMax: rv.transcodeMax, syntaxes: map[string]int64{}}
	for i := range rv.items {
		if ctx.Err() != nil {
			break
		}
		tr.taking()
		if err := emit(tr.item(ctx, stores, rv.items, i)); err != nil {
			tr.notTaken()
			break
		}
	}
	tr.wait(s.closeWait())
	for i := range tr.items {
		tr.giveDecode(i)
	}
	// The job's end is written however the request ended: a canceled
	// retrieve's context is over, and its record is not.
	end := context.WithoutCancel(ctx)
	c := tr.finish(end)
	state, reason := stateOf(int64(rv.Count()), c.sent+c.warned, c.refused, ctx.Err() != nil, s.cfg.Stopping())
	details := map[string]string{detailJob: job.ID, detailInstances: strconv.Itoa(rv.Count()), detailSent: strconv.FormatInt(c.sent, 10),
		detailWarned: strconv.FormatInt(c.warned, 10), detailRefused: strconv.FormatInt(c.refused, 10), detailDestination: rv.Destination.Name}
	if t := transcoded(c.syntaxes); t != "" {
		details[detailTranscoded] = t
	}
	if d := rv.r.Receiver.DIMSE; !rv.r.Get && d.QueryRetrieve != nil && d.QueryRetrieve.MoveAsCalled {
		details[detailCallingAs] = d.AETitle
	}
	rv.studies(details)
	audit := s.entry(rv.r.Request, rv.r.op(), rv.level, auditOf(state), reason, details)
	if _, err := rv.p.EndQRJob(end, tenant.QRJobEnd{ID: job.ID, State: state, Reason: reason, Now: s.cfg.Now()}, audit); err != nil {
		s.log.Error("qr: a retrieve's job could not be ended; its receiver's next start fails it", "kind", fault.KindOf(err).String())
	}
	return nil
}

// transcoded returns the counts of the instances sent in a syntax other
// than their own, as "syntax=count" by syntax, joined by commas; empty for
// none.
func transcoded(by map[string]int64) string {
	out := make([]string, 0, len(by))
	for syntax, n := range by {
		out = append(out, syntax+"="+strconv.FormatInt(n, 10))
	}
	sort.Strings(out)
	return clip(strings.Join(out, ","), master.MaxAuditDetailValueLength)
}

// Unreached records a planned C-MOVE that is never run because its
// destination could not be resolved when the association to it was to be
// made (err says why: the block no longer lists it, or the server's
// senders are not ready), which the DICOM library answers A801 with every
// instance failed. No job was made and nothing was sent; the entry is a
// refusal's, written in batches.
func (s *Service) Unreached(rv *Retrieval, err error) {
	reason := "the move destination could not be reached"
	var r *Refusal
	if errors.As(err, &r) {
		reason = r.audited()
	}
	details := map[string]string{detailInstances: strconv.Itoa(rv.Count()), detailSent: "0", detailDestination: rv.Destination.Name}
	rv.studies(details)
	s.cfg.Audit(rv.p, s.entry(rv.r.Request, rv.r.op(), rv.level, master.OutcomeRefused, reason, details))
}

// studies sets in d the studies the retrieval planned, by their labels in
// the order first met (detailStudies, as many as fit in one detail), and how
// many there are (detailStudiesTotal); nothing for a plan of none.
func (rv *Retrieval) studies(d map[string]string) {
	seen := map[string]bool{}
	var b strings.Builder
	for _, it := range rv.items {
		p := it.path.Patient + "/" + it.path.Study
		if it.path.Patient == "" || it.path.Study == "" || seen[p] {
			continue
		}
		seen[p] = true
		if b.Len()+len(p)+1 > master.MaxAuditDetailValueLength {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(p)
	}
	if len(seen) == 0 {
		return
	}
	d[detailStudies] = b.String()
	d[detailStudiesTotal] = strconv.Itoa(len(seen))
}

// closeWait is the bound of the wait for the library's last outcomes.
func (s *Service) closeWait() time.Duration {
	if s.seams.closeWait > 0 {
		return s.seams.closeWait
	}
	return closeWait
}

// decodeWait is the bound of the wait for a place among the transcodes.
func (s *Service) decodeWait() time.Duration {
	if s.seams.decodeWait > 0 {
		return s.seams.decodeWait
	}
	return decodeWait
}

// acquire takes one of the receiver's retrieves, or reports false at limit.
func (s *Service) acquire(limit int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running >= limit {
		return false
	}
	s.running++
	return true
}

// release gives one back.
func (s *Service) release() {
	s.mu.Lock()
	s.running--
	s.mu.Unlock()
}

// itemState is what one instance of a retrieve came to before its outcome:
// why, when its open or its read found it could not be sent as it should,
// and whether its outcome was counted.
type itemState struct {
	code   tenant.JobFailureCode
	detail string
	done   bool
	// give gives back the instance's place among the server's transcodes,
	// while it holds one.
	give func()
}

// counts are what a retrieve's instances came to.
type counts struct {
	sent, warned, refused int64
	// syntaxes counts the instances the peer accepted in a syntax other
	// than their stored one, by that syntax.
	syntaxes map[string]int64
}

// tracker counts what a retrieve's instances came to and writes it to its
// job in batches.
type tracker struct {
	s    *Service
	p    tenant.Pipeline
	job  string
	kept int
	// get says the retrieve is a C-GET, sent on its requestor's own
	// association, whose accepted contexts an instance's open can read.
	get bool
	// transcode says the plan lets the library decode or re-encode an
	// instance for a peer that accepted no context of its stored syntax;
	// transcodeMax is transcode.max-bytes.
	transcode    bool
	transcodeMax int64

	mu      sync.Mutex
	items   []itemState
	pending tenant.QRJobProgress
	unsaved int
	last    time.Time
	sent    int64
	warned  int64
	refused int64
	// syntaxes are the counts of counts.syntaxes.
	syntaxes map[string]int64
	// open counts the instances taken whose outcome has not come; idle,
	// when set, is closed once none is open.
	open int
	idle chan struct{}
	// ended says the job's counts were read for its end: an outcome after
	// it (the library past closeWait) is not counted.
	ended bool
}

// taking counts an instance about to be handed to the library.
func (t *tracker) taking() {
	t.mu.Lock()
	t.open++
	t.mu.Unlock()
}

// notTaken takes back an instance the library did not take.
func (t *tracker) notTaken() {
	t.mu.Lock()
	t.closeOne()
	t.mu.Unlock()
}

// closeOne counts one instance's outcome come, under t.mu.
func (t *tracker) closeOne() {
	t.open--
	if t.open <= 0 && t.idle != nil {
		close(t.idle)
		t.idle = nil
	}
}

// wait waits until every instance taken has its outcome, or bound passed.
func (t *tracker) wait(bound time.Duration) {
	t.mu.Lock()
	if t.open <= 0 {
		t.mu.Unlock()
		return
	}
	idle := make(chan struct{})
	t.idle = idle
	t.mu.Unlock()
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case <-idle:
	case <-timer.C:
		t.s.log.Warn("qr: a retrieve ended before the library reported its last instance")
	}
}

// item returns the Item of the i-th planned instance.
func (t *tracker) item(ctx context.Context, stores *checkedread.Stores, items []planned, i int) Item {
	pl := items[i]
	maxBytes := int64(0)
	if t.transcode {
		maxBytes = t.transcodeMax
	}
	return Item{SOPClassUID: pl.class, SOPInstanceUID: pl.in.SOPInstanceUID, TransferSyntaxUID: pl.syntax, MaxBytes: maxBytes,
		Open: func(octx context.Context, asStored bool) (io.ReadCloser, error) {
			fail := func(code tenant.JobFailureCode, detail string, err error) (io.ReadCloser, error) {
				t.mark(i, code, detail)
				return nil, err
			}
			if pl.class == "" || pl.syntax == "" {
				return fail(tenant.FailureMetaUnreadable, whyNotPlanned, errNotPlanned)
			}
			if t.get && t.transcode && !asStored {
				// The library holds the instance whole, decoded, until its
				// sub-operation ends: that takes one of the places the
				// server's transcodes share, waited for as a C-MOVE waits.
				if err := t.takeDecode(octx, i); err != nil {
					return fail(tenant.FailureNotOnline, whyNoDecodeSlot, err)
				}
			}
			release, err := t.s.cfg.Reads.Take(t.s.owner())
			if err != nil {
				return fail(tenant.FailureNotOnline, whyNoReadSlot, err)
			}
			stored, err := send.OpenStored(octx, stores, pl.path, pl.in, t.s.log)
			if err != nil {
				release()
				return fail(send.StoredFailure(err), whyStoredUnavailable, err)
			}
			if stored.SOPClassUID != pl.class || stored.TransferSyntaxUID != pl.syntax {
				_ = stored.Close()
				release()
				return fail(tenant.FailureMetaUnreadable, whyDisagrees, errDisagrees)
			}
			return &itemReader{Stored: stored, done: func() {
				release()
				if stored.Damaged() {
					t.mark(i, tenant.FailureDamagedInStorage, whyDamaged)
				}
			}}, nil
		},
		Done: func(o Outcome) {
			t.giveDecode(i)
			t.outcome(ctx, i, pl, o)
		},
	}
}

// takeDecode waits up to decodeWait for a place among the server's
// transcodes and holds it for the i-th instance until its outcome. An
// instance that already holds one takes no second.
func (t *tracker) takeDecode(ctx context.Context, i int) error {
	t.mu.Lock()
	held := t.items[i].give != nil
	t.mu.Unlock()
	if held {
		return nil
	}
	wctx, cancel := context.WithTimeout(ctx, t.s.decodeWait())
	defer cancel()
	give, err := t.s.cfg.Reads.TakeDecode(wctx)
	if err != nil {
		return err
	}
	t.holdDecode(i, give)
	return nil
}

// holdDecode keeps the place the i-th instance holds among the server's
// transcodes until its sub-operation's outcome (giveDecode).
func (t *tracker) holdDecode(i int, give func()) {
	t.mu.Lock()
	t.items[i].give = give
	t.mu.Unlock()
}

// giveDecode gives back the place the i-th instance holds, when it holds
// one.
func (t *tracker) giveDecode(i int) {
	t.mu.Lock()
	give := t.items[i].give
	t.items[i].give = nil
	t.mu.Unlock()
	if give != nil {
		give()
	}
}

// mark keeps why the i-th instance cannot count as sent, found as it was
// opened or read; its outcome, when it comes, records it.
func (t *tracker) mark(i int, code tenant.JobFailureCode, detail string) {
	t.mu.Lock()
	if t.items[i].code == "" {
		t.items[i].code, t.items[i].detail = code, detail
	}
	t.mu.Unlock()
}

// outcome records how the library's sub-operation of the i-th instance
// ended, once, and writes the progress when enough settled or enough time
// went by.
func (t *tracker) outcome(ctx context.Context, i int, pl planned, o Outcome) {
	t.mu.Lock()
	st := &t.items[i]
	if st.done {
		t.mu.Unlock()
		return
	}
	st.done = true
	t.closeOne()
	if t.ended {
		t.mu.Unlock()
		return
	}
	code, detail := st.code, st.detail
	var status int32
	switch {
	case code != "":
	case o.NotSent != Answered:
		code, detail = t.reason(o.NotSent)
	case o.Status == storeSuccess:
	case warning(o.Status):
		code, detail, status = tenant.FailurePeerWarning, whyPeerWarning, int32(o.Status)
	default:
		code, detail, status = tenant.FailurePeerRefused, whyPeerRefused, int32(o.Status)
	}
	switch {
	case code == "":
		t.pending.Sent++
		t.pending.SentBytes += pl.in.Size
	case !code.Refused():
		t.pending.Warned++
		t.pending.WarnedBytes += pl.in.Size
	default:
		t.pending.Refused++
		t.pending.RefusedBytes += pl.in.Size
	}
	if (code == "" || !code.Refused()) && o.TransferSyntaxUID != "" && o.TransferSyntaxUID != pl.syntax {
		t.syntaxes[o.TransferSyntaxUID]++
	}
	if code != "" && len(t.pending.Failures) < tenant.MaxJobFailureBatch {
		t.pending.Failures = append(t.pending.Failures, tenant.JobFailure{SOPInstanceUID: pl.in.SOPInstanceUID, Path: pl.path,
			Code: code, PeerStatus: status, SOPClassUID: pl.class, TransferSyntaxUID: pl.syntax, Detail: detail,
			Time: t.s.cfg.Now().UTC().Truncate(time.Microsecond)})
	}
	t.unsaved++
	due := t.unsaved >= progressItems || t.s.cfg.Now().Sub(t.last) >= progressEvery
	t.mu.Unlock()
	if due {
		t.flush(context.WithoutCancel(ctx))
	}
}

// reason returns the failure code and phrase of an instance the library
// reports no status for, by the reason it gives.
func (t *tracker) reason(why NotSent) (tenant.JobFailureCode, string) {
	switch {
	case why == NoContext && t.transcode:
		// With transcoding any context of the class would have done.
		return tenant.FailureClassNotAccepted, whyNoClassContext
	case why == NoContext:
		return tenant.FailureSyntaxNotAccepted, whyNoSyntaxContext
	case why == Undecodable:
		return tenant.FailureSyntaxNotAccepted, whyUndecoded
	case why == TooLarge:
		return tenant.FailureTooLargeToTranscode, whyTooLarge
	case why == DestinationUnreachable:
		return tenant.FailurePeerUnaccounted, whyDestination
	case why == Canceled:
		return tenant.FailurePeerUnaccounted, whyCanceled
	case why == RequestorGone:
		return tenant.FailurePeerUnaccounted, whyAssociationEnded
	}
	return tenant.FailurePeerUnaccounted, whyNotSent
}

// flush writes the progress not yet written.
func (t *tracker) flush(ctx context.Context) {
	t.mu.Lock()
	p := t.pending
	t.pending = tenant.QRJobProgress{}
	t.unsaved = 0
	t.last = t.s.cfg.Now()
	t.sent += p.Sent
	t.warned += p.Warned
	t.refused += p.Refused
	t.mu.Unlock()
	if p.Sent == 0 && p.Warned == 0 && p.Refused == 0 {
		return
	}
	p.ID, p.Kept, p.Now = t.job, t.kept, t.s.cfg.Now()
	if _, err := t.p.RecordQRJob(ctx, p); err != nil {
		// What is not written is still counted, and the job's end says it.
		t.s.log.Warn("qr: a retrieve's progress could not be written", "kind", fault.KindOf(err).String())
	}
}

// finish writes the progress not yet written, counts no outcome after it,
// and returns what the instances came to.
func (t *tracker) finish(ctx context.Context) counts {
	t.mu.Lock()
	t.ended = true
	t.mu.Unlock()
	t.flush(ctx)
	t.mu.Lock()
	defer t.mu.Unlock()
	by := make(map[string]int64, len(t.syntaxes))
	for k, v := range t.syntaxes {
		by[k] = v
	}
	return counts{sent: t.sent, warned: t.warned, refused: t.refused, syntaxes: by}
}

// itemReader is an instance's stored data set as the library reads it; once
// closed, it gives back its read slot and notes damage found in its bytes.
type itemReader struct {
	*send.Stored
	done func()
	once sync.Once
}

// Close closes the read and records what it found.
func (r *itemReader) Close() error {
	err := r.Stored.Close()
	r.once.Do(r.done)
	return err
}
