package qr

import (
	"context"
	"errors"
	"io"
	"strconv"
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
	// settleWait is how long a retrieve waits, after it handed over its
	// last instance, for the library to open it: it opens an instance as
	// soon as it takes it, unless it skips it (no context to send it on, a
	// destination it could not reach, a cancel), so a second is far longer
	// than an open takes and short against a retrieve.
	settleWait = time.Second
	// closeWait bounds the wait for the last instance's send to end.
	closeWait = 2 * time.Minute
)

// errNotPlanned is an instance whose SOP class or transfer syntax neither
// its scan's metadata file nor its own file meta information says.
var errNotPlanned = errors.New("qr: the instance's SOP class or transfer syntax is not known")

// errDisagrees is an instance whose file meta information names another
// SOP class or transfer syntax than its scan's metadata file: the context
// it was planned on is not the one its bytes need.
var errDisagrees = errors.New("qr: the instance's file meta information disagrees with its scan's metadata")

// Run sends a planned retrieve: a job of kind qr_move or qr_get, made
// running, and each instance handed to emit, which returns once the DICOM
// library has taken it (or with ctx's error when the retrieve is over);
// the library opens it (Item.Open), sends it, and closes it. What the job
// records of an instance is what its read came to: sent when its bytes were
// read whole and passed on, refused with why when it could not be opened or
// its read ended short, and not counted when the library never opened it
// (no context accepted for it, a destination it could not reach), which
// leaves it remaining. The job ends canceled when the requestor canceled
// it (ctx ended), failed when the receiver stopped, and otherwise by what
// was sent, with the operation's audit entry in the same transaction. A
// retrieve past qr.max-retrieves of the receiver is refused A702 before
// its job is made.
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
	stores := s.cfg.Stores(rv.p)
	defer stores.Close()
	tr := &tracker{s: s, p: rv.p, job: job.ID, kept: kept, last: s.cfg.Now(), items: make([]itemState, rv.Count())}
	handed := -1
	for i := range rv.items {
		if ctx.Err() != nil {
			break
		}
		if err := emit(tr.item(ctx, stores, rv.items, i)); err != nil {
			break
		}
		handed = i
	}
	if handed >= 0 {
		tr.settle(handed, s.settleWait())
	}
	// The job's end is written however the request ended: a canceled
	// retrieve's context is over, and its record is not.
	end := context.WithoutCancel(ctx)
	sent, refused := tr.flush(end)
	state, reason := stateOf(int64(rv.Count()), sent, refused, ctx.Err() != nil, s.cfg.Stopping())
	audit := s.entry(rv.r.Request, rv.r.op(), rv.level, auditOf(state), reason, map[string]string{
		detailJob: job.ID, detailInstances: strconv.Itoa(rv.Count()), detailSent: strconv.FormatInt(sent, 10),
		detailRefused: strconv.FormatInt(refused, 10), detailDestination: rv.Destination.Name})
	if _, err := rv.p.EndQRJob(end, tenant.QRJobEnd{ID: job.ID, State: state, Reason: reason, Now: s.cfg.Now()}, audit); err != nil {
		s.log.Error("qr: a retrieve's job could not be ended; its receiver's next start fails it", "kind", fault.KindOf(err).String())
	}
	return nil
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
		reason = r.Comment
	}
	s.cfg.Audit(rv.p, s.entry(rv.r.Request, rv.r.op(), rv.level, master.OutcomeRefused, reason,
		map[string]string{detailInstances: strconv.Itoa(rv.Count()), detailSent: "0", detailDestination: rv.Destination.Name}))
}

// settleWait is the wait for the library to open the last instance.
func (s *Service) settleWait() time.Duration {
	if s.seams.settleWait > 0 {
		return s.seams.settleWait
	}
	return settleWait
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

// itemState is where one instance of a retrieve is.
type itemState struct {
	opened, closed chan struct{}
	openOnce       sync.Once
	closeOnce      sync.Once
}

// tracker counts what a retrieve's instances came to and writes it to its
// job in batches.
type tracker struct {
	s    *Service
	p    tenant.Pipeline
	job  string
	kept int

	mu      sync.Mutex
	items   []itemState
	pending tenant.QRJobProgress
	unsaved int
	last    time.Time
	sent    int64
	refused int64
}

// item returns the Item of the i-th planned instance.
func (t *tracker) item(ctx context.Context, stores *checkedread.Stores, items []planned, i int) Item {
	pl := items[i]
	st := &t.items[i]
	t.mu.Lock()
	st.opened, st.closed = make(chan struct{}), make(chan struct{})
	t.mu.Unlock()
	return Item{SOPClassUID: pl.class, SOPInstanceUID: pl.in.SOPInstanceUID, TransferSyntaxUID: pl.syntax,
		Open: func(octx context.Context) (io.ReadCloser, error) {
			st.openOnce.Do(func() { close(st.opened) })
			fail := func(code tenant.JobFailureCode, err error) (io.ReadCloser, error) {
				t.settled(ctx, pl, false, code)
				st.closeOnce.Do(func() { close(st.closed) })
				return nil, err
			}
			if pl.class == "" || pl.syntax == "" {
				return fail(tenant.FailureMetaUnreadable, errNotPlanned)
			}
			release, err := t.s.cfg.Reads.Take(t.s.owner())
			if err != nil {
				return fail(tenant.FailureNotOnline, err)
			}
			stored, err := send.OpenStored(octx, stores, pl.path, pl.in, t.s.log)
			if err != nil {
				release()
				return fail(send.StoredFailure(err), err)
			}
			if stored.SOPClassUID != pl.class || stored.TransferSyntaxUID != pl.syntax {
				_ = stored.Close()
				release()
				return fail(tenant.FailureMetaUnreadable, errDisagrees)
			}
			return &itemReader{Stored: stored, done: func(whole bool) {
				release()
				code := tenant.FailurePeerUnaccounted
				if stored.Damaged() {
					code, whole = tenant.FailureDamagedInStorage, false
				}
				t.settled(ctx, pl, whole, code)
				st.closeOnce.Do(func() { close(st.closed) })
			}}, nil
		}}
}

// settle waits until the library is done with the i-th instance: it opened
// and closed it, or it did not open it within wait, having skipped it.
func (t *tracker) settle(i int, wait time.Duration) {
	t.mu.Lock()
	st := &t.items[i]
	t.mu.Unlock()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-st.opened:
	case <-timer.C:
		return
	}
	bound := time.NewTimer(closeWait)
	defer bound.Stop()
	select {
	case <-st.closed:
	case <-bound.C:
	}
}

// settled records what an instance came to, and writes the progress when
// enough settled or enough time went by.
func (t *tracker) settled(ctx context.Context, pl planned, whole bool, code tenant.JobFailureCode) {
	t.mu.Lock()
	if whole {
		t.pending.Sent++
		t.pending.SentBytes += pl.in.Size
	} else {
		t.pending.Refused++
		t.pending.RefusedBytes += pl.in.Size
		if len(t.pending.Failures) < tenant.MaxJobFailureBatch {
			t.pending.Failures = append(t.pending.Failures, tenant.JobFailure{SOPInstanceUID: pl.in.SOPInstanceUID, Path: pl.path,
				Code: code, SOPClassUID: pl.class, TransferSyntaxUID: pl.syntax, Time: t.s.cfg.Now().UTC().Truncate(time.Microsecond)})
		}
	}
	t.unsaved++
	due := t.unsaved >= progressItems || t.s.cfg.Now().Sub(t.last) >= progressEvery
	t.mu.Unlock()
	if due {
		t.flush(context.WithoutCancel(ctx))
	}
}

// flush writes the progress not yet written, and returns the counts so far.
func (t *tracker) flush(ctx context.Context) (sent, refused int64) {
	t.mu.Lock()
	p := t.pending
	t.pending = tenant.QRJobProgress{}
	t.unsaved = 0
	t.last = t.s.cfg.Now()
	t.sent += p.Sent
	t.refused += p.Refused
	sent, refused = t.sent, t.refused
	t.mu.Unlock()
	if p.Sent == 0 && p.Refused == 0 {
		return sent, refused
	}
	p.ID, p.Kept, p.Now = t.job, t.kept, t.s.cfg.Now()
	if _, err := t.p.RecordQRJob(ctx, p); err != nil {
		// What is not written is still counted, and the job's end says it.
		t.s.log.Warn("qr: a retrieve's progress could not be written", "kind", fault.KindOf(err).String())
	}
	return sent, refused
}

// itemReader is an instance's stored data set as the library reads it: it
// says, once closed, whether it was read to its end.
type itemReader struct {
	*send.Stored
	whole bool
	done  func(whole bool)
	once  sync.Once
}

// Read reads the checked bytes, noting the end.
func (r *itemReader) Read(b []byte) (int, error) {
	n, err := r.Stored.Read(b)
	if errors.Is(err, io.EOF) {
		r.whole = true
	}
	return n, err
}

// Close closes the read and records what it came to.
func (r *itemReader) Close() error {
	err := r.Stored.Close()
	r.once.Do(func() { r.done(r.whole) })
	return err
}
