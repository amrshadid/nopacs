// SPDX-License-Identifier: Apache-2.0

package commitment_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/netip"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/commitment"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// fakeStore is the tenant's database as the service uses it: its senders,
// its commitments decided against the set of archived UIDs it holds, and
// the events and audit entries written. The rest of the pipeline is not
// reached.
type fakeStore struct {
	tenant.Pipeline
	tenant.Events

	mu       sync.Mutex
	senders  map[string]tenant.Sender
	held     map[string]bool
	rows     map[string]*fakeRow
	refused  []tenant.CommitmentRefused
	entries  []master.AuditEntry
	failures int
	// exhausted makes StartCommitment refuse as a receiver at its bound;
	// endFails makes EndCommitment fail; endDelay holds each EndCommitment
	// that long first; decides counts the full decisions and readies the
	// reads of CommitmentReady; mark is the catalog's mark.
	exhausted bool
	endFails  bool
	// endRefuses makes EndCommitment fail with an error that is not
	// the database being unavailable.
	endRefuses bool
	endDelay   time.Duration
	decides    int
	readies    int
	mark       string
	// series are the metadata files of the series the instances are in, and
	// placed says which series holds each archived UID.
	series map[label.Path]storedSeries
	placed map[string]label.Path
	// rowClasses are the SOP Classes the instance search rows hold, by
	// series and archived UID (tenant.SeriesClasses).
	rowClasses map[label.Path]map[string]string
}

// SeriesSOPClasses implements tenant.SeriesClasses.
func (s *fakeStore) SeriesSOPClasses(_ context.Context, path label.Path) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rowClasses[path], nil
}

// fakeRow is one commitment with its instances.
type fakeRow struct {
	rec       tenant.CommitmentRecord
	start     tenant.CommitmentStart
	decisions []*tenant.CommitmentDecision
}

func newFakeStore() *fakeStore {
	return &fakeStore{senders: map[string]tenant.Sender{}, held: map[string]bool{}, rows: map[string]*fakeRow{},
		series: map[label.Path]storedSeries{}, placed: map[string]label.Path{}}
}

// CommittedInstances answers the instances of the commitment decided
// committed, each with the series placed for it.
func (f *fakeStore) CommittedInstances(_ context.Context, id string) ([]tenant.CommittedInstance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[id]
	if !ok {
		return nil, fault.New(fault.NotFound, "no commitment")
	}
	var out []tenant.CommittedInstance
	for i, d := range r.decisions {
		// The store joins the instances table: an instance no longer held
		// is left out.
		if d != nil && d.Committed && f.held[r.start.Instances[i]] {
			out = append(out, tenant.CommittedInstance{Seq: i, SOPInstanceUID: r.start.Instances[i], Series: f.placed[r.start.Instances[i]]})
		}
	}
	return out, nil
}

// FailCommitmentInstances fails the instances at seqs with the reason.
func (f *fakeStore) FailCommitmentInstances(_ context.Context, id string, seqs []int, reason uint16) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.rows[id]
	if r.rec.State != tenant.CommitmentReporting {
		return nil
	}
	for _, seq := range seqs {
		if r.decisions[seq].Committed {
			r.decisions[seq] = &tenant.CommitmentDecision{Reason: reason}
			r.rec.Committed--
			r.rec.Failed++
		}
	}
	return nil
}

func (f *fakeStore) Sender(_ context.Context, name string) (tenant.Sender, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.senders[name]
	if !ok {
		return s, fault.New(fault.NotFound, "no sender")
	}
	return s, nil
}

func (f *fakeStore) StartCommitment(_ context.Context, s tenant.CommitmentStart, audit master.AuditEntry) (tenant.CommitmentRecord, error) {
	if err := s.Validate(); err != nil {
		return tenant.CommitmentRecord{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.exhausted {
		return tenant.CommitmentRecord{}, fault.New(fault.Exhausted, "at the bound")
	}
	for _, r := range f.rows {
		if r.start.TransactionKey != s.TransactionKey || r.rec.State.Ended() {
			continue
		}
		// As the store does: an open request of the same Calling AE Title
		// kept before the instant is taken the place of.
		if !s.SupersedeBefore.IsZero() && s.CallingAE != "" && r.rec.CallingAE == s.CallingAE && r.rec.RequestedAt.Before(s.SupersedeBefore) {
			r.rec.State, r.rec.EndedAt = tenant.CommitmentUndelivered, s.Now
			r.start.Request = nil
			continue
		}
		return tenant.CommitmentRecord{}, fault.New(fault.Conflict, "open")
	}
	r := &fakeRow{start: s, rec: tenant.CommitmentRecord{ID: s.ID, Receiver: s.Receiver, CallingAE: s.CallingAE, Address: s.Address, Sender: s.Sender,
		State: tenant.CommitmentPending, Instances: int64(len(s.Instances)), RequestedAt: s.Now, Deadline: s.Deadline}}
	r.decisions = make([]*tenant.CommitmentDecision, len(s.Instances))
	f.rows[s.ID] = r
	f.entries = append(f.entries, audit)
	return r.rec, nil
}

func (f *fakeStore) DecideCommitments(_ context.Context, receiver, id string, force, onlyDue bool, now time.Time) ([]tenant.CommitmentRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !onlyDue {
		f.decides++
	}
	var out []tenant.CommitmentRecord
	for _, r := range f.rows {
		if r.rec.Receiver != receiver || r.rec.State != tenant.CommitmentPending || (id != "" && r.rec.ID != id) ||
			(onlyDue && now.Before(r.rec.Deadline)) {
			continue
		}
		left := 0
		for i, u := range r.start.Instances {
			if r.decisions[i] == nil && f.held[u] {
				r.decisions[i] = &tenant.CommitmentDecision{Committed: true}
			}
			if r.decisions[i] == nil {
				left++
			}
		}
		if left > 0 && now.Before(r.rec.Deadline) && !force {
			continue
		}
		r.rec.Committed, r.rec.Failed = 0, 0
		for i := range r.decisions {
			if r.decisions[i] == nil {
				r.decisions[i] = &tenant.CommitmentDecision{Reason: tenant.CommitmentNoSuchObject}
			}
			if r.decisions[i].Committed {
				r.rec.Committed++
			} else {
				r.rec.Failed++
			}
		}
		r.rec.State, r.rec.DecidedAt, r.rec.NextAttempt = tenant.CommitmentReporting, now, now
		out = append(out, r.full())
	}
	return out, nil
}

// full returns the row's record with its request and decisions.
func (r *fakeRow) full() tenant.CommitmentRecord {
	rec := r.rec
	rec.Request = r.start.Request
	for _, d := range r.decisions {
		rec.Decisions = append(rec.Decisions, *d)
	}
	return rec
}

func (f *fakeStore) DueCommitmentReports(_ context.Context, receiver string, now time.Time, limit int) ([]tenant.CommitmentRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tenant.CommitmentRecord
	for _, r := range f.rows {
		if r.rec.Receiver == receiver && r.rec.State == tenant.CommitmentReporting && !r.rec.NextAttempt.After(now) && len(out) < limit {
			out = append(out, r.full())
		}
	}
	return out, nil
}

func (f *fakeStore) CommitmentReportFailed(_ context.Context, id string, next time.Time, lastError string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.rows[id]
	r.rec.Attempts++
	r.rec.NextAttempt, r.rec.LastError = next, lastError
	f.failures++
	return nil
}

func (f *fakeStore) CommitmentReady(_ context.Context, id string, _ bool, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readies++
	r := f.rows[id]
	if r.rec.State != tenant.CommitmentPending || !now.Before(r.rec.Deadline) {
		return true, nil
	}
	for i, u := range r.start.Instances {
		if r.decisions[i] == nil && !f.held[u] {
			return false, nil
		}
	}
	return true, nil
}

func (f *fakeStore) CommitmentMark(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mark, nil
}

func (f *fakeStore) EndCommitment(_ context.Context, e tenant.CommitmentEnd, audit master.AuditEntry) (tenant.CommitmentRecord, error) {
	if err := e.Validate(); err != nil {
		return tenant.CommitmentRecord{}, err
	}
	f.mu.Lock()
	delay, fails, refuses := f.endDelay, f.endFails, f.endRefuses
	f.mu.Unlock()
	time.Sleep(delay)
	if refuses {
		return tenant.CommitmentRecord{}, fault.New(fault.Conflict, "the tenant refuses writes")
	}
	if fails {
		return tenant.CommitmentRecord{}, fault.New(fault.Unavailable, "the database does not answer")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.rows[e.ID]
	if r.rec.State.Ended() {
		return r.rec, nil
	}
	if r.rec.State != tenant.CommitmentReporting {
		return r.rec, tenant.Precondition("still being decided")
	}
	r.rec.State, r.rec.EndedAt = e.State, e.Now
	r.start.Request = nil
	f.entries = append(f.entries, audit)
	return r.rec, nil
}

func (f *fakeStore) Commitment(_ context.Context, id string) (tenant.CommitmentRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rows[id].rec, nil
}

func (f *fakeStore) AppendEvents(_ context.Context, events []tenant.EventAppend) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range events {
		p, ok := tenant.DecodeEvent(e.Event.Type(), e.Event.Payload())
		if r, is := p.(*tenant.CommitmentRefused); ok && is {
			f.refused = append(f.refused, *r)
		}
	}
	return len(events), nil
}

// only returns the one row the store holds.
func (f *fakeStore) only(t *testing.T) *fakeRow {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.rows) != 1 {
		t.Fatalf("the store holds %d commitments, want 1", len(f.rows))
	}
	for _, r := range f.rows {
		return r
	}
	return nil
}

// sent is a report the service sent, to the sender it named.
type sent struct {
	sender string
	result *commitment.Result
}

// harness is a service over a fake store, whose remapping prefixes a UID
// with "9." and whose seal reverses the bytes, so neither an original UID
// nor a sealed copy reads the same in what the store keeps.
type harness struct {
	svc   *commitment.Service
	store *fakeStore
	mu    sync.Mutex
	sent  []sent
	fail  error
	audit []master.AuditEntry
	now   time.Time
	// current is the receiver as its listener runs it now.
	current tenant.Receiver
	// generation counts the services made, so their ids differ;
	// checkClasses gives the next one the means to read stored classes.
	generation   int
	checkClasses bool
	// processStart is when the harness's process started.
	processStart time.Time
}

// withSender gives the tenant the DIMSE sender ct1 of called AE title CT1,
// the caller's own, listed by the receiver the listener runs.
func (h *harness) withSender() {
	h.store.mu.Lock()
	h.store.senders["ct1"] = tenant.Sender{Name: "ct1", Type: tenant.SenderDIMSE, DIMSE: tenant.DIMSESender{CalledAETitle: "CT1"}}
	h.store.mu.Unlock()
	h.setCurrent(receiver(listed(time.Second, "ct1")))
}

// setCurrent sets the receiver the listener runs now.
func (h *harness) setCurrent(r tenant.Receiver) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.current = r
}

func reverse(b []byte) []byte {
	out := bytes.Clone(b)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{store: newFakeStore(), now: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	h.processStart = h.now
	h.svc = h.newService(t)
	return h
}

// restart replaces the service by a new one over the same store, as a
// server that stopped and started again does, d later: a new process.
func (h *harness) restart(t *testing.T, d time.Duration) {
	t.Helper()
	h.advance(d)
	h.processStart = h.now
	h.svc = h.newService(t)
}

// relisten replaces the service by a new one in the same process, d later,
// as editing the receiver does.
func (h *harness) relisten(t *testing.T, d time.Duration) {
	t.Helper()
	h.advance(d)
	h.svc = h.newService(t)
}

// StoredClasses is what the harness's series hold: the class of each
// instance by the archived UID, found says the metadata file is there, and
// failure is a read that fails now.
type storedSeries struct {
	classes map[string]string
	found   bool
	failure error
}

// newService makes the service of the harness.
func (h *harness) newService(t *testing.T) *commitment.Service {
	t.Helper()
	n := 0
	var idMu sync.Mutex
	var stored func(context.Context, label.Path) (map[string]string, bool, error)
	if h.checkClasses {
		stored = func(_ context.Context, path label.Path) (map[string]string, bool, error) {
			h.store.mu.Lock()
			defer h.store.mu.Unlock()
			s := h.store.series[path]
			return s.classes, s.found, s.failure
		}
	}
	svc, err := commitment.New(commitment.Config{
		StoredClasses: stored,
		ProcessStart:  h.processStart,
		Tenant:        "lab",
		Store:         func() (tenant.Pipeline, error) { return h.store, nil },
		ArchivedUID: func(_ context.Context, _, uid string) (string, error) {
			return "9." + uid, nil
		},
		Seal: func(_ context.Context, _, _ string, plain []byte) ([]byte, error) { return reverse(plain), nil },
		Open: func(_ context.Context, _, _ string, sealed []byte) ([]byte, error) { return reverse(sealed), nil },
		TransactionKey: func(_ context.Context, receiver, transaction string) (string, error) {
			sum := sha256.Sum256([]byte("key\x00" + receiver + "\x00" + transaction))
			return hex.EncodeToString(sum[:]), nil
		},
		CallerAssociations: func(context.Context) (int, error) { return 2, nil },
		Receiver: func() tenant.Receiver {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.current
		},
		Send: func(_ context.Context, sender string, r *commitment.Result) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.fail != nil {
				return h.fail
			}
			h.sent = append(h.sent, sent{sender: sender, result: r})
			return nil
		},
		Audit: func(_ tenant.Pipeline, e master.AuditEntry) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.audit = append(h.audit, e)
		},
		NewID: func() string {
			idMu.Lock()
			defer idMu.Unlock()
			n++
			return "id" + strconv.Itoa(h.generation) + "-" + strconv.Itoa(n)
		},
		Now: func() time.Time {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.now
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	commitment.SetPoll(svc, 5*time.Millisecond)
	h.generation++
	return svc
}

// advance moves the harness's clock.
func (h *harness) advance(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.now = h.now.Add(d)
}

// receiver returns a receiver whose block is c.
func receiver(c *tenant.Commitment) tenant.Receiver {
	return tenant.Receiver{Name: "ct", Type: tenant.ReceiverDIMSE, DIMSE: tenant.DIMSEReceiver{AETitle: "ARCHIVE", Commitment: c}}
}

// listed is a block admitting CT1 from 10.30.0.0/24.
func listed(wait time.Duration, destinations ...string) *tenant.Commitment {
	return &tenant.Commitment{Callers: []tenant.CallerRule{{CallingAETitle: "CT1", AddressRange: "10.30.0.0/24"}}, Wait: wait, Destinations: destinations}
}

// caller is CT1 at 10.30.0.7.
var caller = commitment.Caller{CallingAE: "CT1", CalledAE: "ARCHIVE", Address: netip.MustParseAddr("10.30.0.7"), Port: 4100}

// refs are the references a request names, as the requestor sent them.
var refs = []commitment.Reference{
	{SOPClassUID: "1.2.840.10008.5.1.4.1.1.2", SOPInstanceUID: "1.2.3.4.100"},
	{SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", SOPInstanceUID: "1.2.3.4.200"},
}

// request returns a request of the receiver with the block c.
func request(c *tenant.Commitment, transaction string) commitment.Request {
	return commitment.Request{Receiver: receiver(c), Caller: caller, TransactionUID: transaction, Instances: refs}
}

// errDown is a requestor that cannot be reached.
var errDown = errors.New("the requestor could not be associated with")
