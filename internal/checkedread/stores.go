// SPDX-License-Identifier: Apache-2.0

package checkedread

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Replicas is what a read that turns from its primary asks the tenant's
// database: the series' Series Instance UID when the reader knows only its labels, the
// replicas in step for it now, whether an instance's key is still the
// catalog's, and where to record an object of a replica, or of the primary,
// found wrong. A
// read that its primary serves asks none of it.
type Replicas interface {
	// CatalogSeries answers the series with the labels of path: its series, and
	// the digest of its metadata file now, asked before a replica's file is
	// recorded as damaged.
	CatalogSeries(ctx context.Context, path label.Path) (tenant.CatalogSeries, error)
	// InStepReplicas answers, per series, the replicas in step for its series
	// at the catalog's manifest digest now.
	InStepReplicas(ctx context.Context, seriesUIDs []string) (map[string][]string, error)
	// RecordReplicaDamage records an object of a replica found missing or
	// wrong.
	RecordReplicaDamage(ctx context.Context, d tenant.ReplicaDamageRecord) (bool, error)
	// RecordReadDamage records a primary's object that a read found, and a
	// second read confirmed, not to be what was archived.
	RecordReadDamage(ctx context.Context, r tenant.ReadDamageRecord) (tenant.ScrubFinding, bool, error)
	// HeldInstance answers the catalog's row of an instance now, asked
	// before a replica's object is recorded as damage, so a key a new
	// revision replaced is never recorded.
	HeldInstance(ctx context.Context, path label.Path, sopInstanceUID string) (tenant.SeriesInstance, error)
}

// Recalls is what a read of an object not online asks the tenant's
// database: the object's recall, so the answer can say whether waiting
// brings it back (tenant.Recalls).
type Recalls interface {
	// Recall answers the row of the object at key on storage, and whether
	// there is one.
	Recall(ctx context.Context, storage, key string) (tenant.Recall, bool, error)
}

// Stores opens the storages a read reaches, each once, for the tenant
// whose pipeline it holds, and closes them at its end. Its Open, Stat and
// Source read an archived object from its primary, or from a replica in
// step when the primary cannot serve it (Open).
type Stores struct {
	opener   place.Opener
	tenantID func(ctx context.Context, name string) (string, error)
	p        tenant.Pipeline
	replicas Replicas
	// recalls is the tenant's database's recalls, nil for one that keeps
	// none: a read not online then says nothing of a recall.
	recalls    Recalls
	tenantName string
	// mu guards tenant, open, opening, closed and served: one Stores is shared by the
	// parallel workers of a transfer's copy and of a send, and two of them
	// opening their first storage at once wrote the map together, which
	// the Go runtime answers by ending the whole server.
	mu     sync.Mutex
	tenant place.Tenant
	open   map[string]blob.Store
	// opening are the storages being opened, by name: the lock is not held
	// while a storage opens (a storage that does not answer would stop
	// every worker, those reading other storages too), so a second worker
	// asking for the same name waits on the first one's opening instead.
	opening map[string]*storeOpening
	// closed is set by Close: a storage whose opening ends after it is
	// closed again, never kept.
	closed bool
	// served names the storages that served a read, in the order first
	// served; counts, when set, counts the reads a replica served.
	served []string
	counts *Counts
	seams  storesSeams
}

// storesSeams are what a test changes in Stores.
type storesSeams struct {
	// wrap, when set, wraps each storage as it is opened.
	wrap func(name string, s blob.Store) blob.Store
	// now, when set, is the clock of a damage record.
	now func() time.Time
}

// NewStores returns the storages of the tenant named name, none open yet.
// tenantID finds the tenant's identifier from its name, once, when the first
// storage is opened; opener opens a storage for reading.
func NewStores(opener place.Opener, tenantID func(ctx context.Context, name string) (string, error), p tenant.Pipeline, name string) *Stores {
	s := &Stores{opener: opener, tenantID: tenantID, p: p, replicas: p, tenantName: name, open: map[string]blob.Store{},
		opening: map[string]*storeOpening{}}
	if rc, ok := p.(Recalls); ok {
		s.recalls = rc
	}
	return s
}

// WithCounts makes s count the reads a replica served, and the replicas'
// objects found wrong, in c, and returns s.
func (s *Stores) WithCounts(c *Counts) *Stores {
	s.counts = c
	return s
}

// Get returns the storage named name, opening it on first use. A storage
// that cannot be opened is the storage not answering or the server's
// fault, as the opener says.
func (s *Stores) Get(ctx context.Context, name string) (blob.Store, error) {
	for {
		s.mu.Lock()
		// Closed first: a storage opened before Close is closed by it, and
		// handing it out would fail the read with the storage's own error.
		if s.closed {
			s.mu.Unlock()
			return nil, errStoresClosed
		}
		if st, ok := s.open[name]; ok {
			s.mu.Unlock()
			return st, nil
		}
		if op, ok := s.opening[name]; ok {
			// Another worker opens it: a storage is opened once however many
			// workers ask for it first at the same moment.
			s.mu.Unlock()
			select {
			case <-op.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if op.err != nil && ctx.Err() == nil && (errors.Is(op.err, context.Canceled) || errors.Is(op.err, context.DeadlineExceeded)) {
				// The opening ended with its own worker's request, not this
				// one's: open it again.
				continue
			}
			return op.st, op.err
		}
		op := &storeOpening{done: make(chan struct{})}
		s.opening[name] = op
		s.mu.Unlock()
		return s.openOnce(ctx, name, op)
	}
}

// openOnce opens the storage named name for op, the opening Get recorded,
// and ends op whatever happens: a panic in the opener still removes the
// opening and wakes the workers waiting on it, which otherwise would wait
// for good, every later read of that storage with them.
func (s *Stores) openOnce(ctx context.Context, name string, op *storeOpening) (blob.Store, error) {
	var lateClose blob.Store
	defer func() {
		s.mu.Lock()
		delete(s.opening, name)
		if op.err == nil && op.st == nil {
			// The opener panicked: the waiters see a fault, not a nil storage.
			op.err = fault.New(fault.Internal, "a storage could not be opened")
		}
		s.mu.Unlock()
		close(op.done)
		if lateClose != nil {
			_ = lateClose.Close() // Only opened; nothing to lose.
		}
	}()
	op.st, op.err = s.openStore(ctx, name)
	s.mu.Lock()
	if op.err == nil && s.closed {
		lateClose, op.st, op.err = op.st, nil, errStoresClosed
	}
	if op.err == nil {
		s.open[name] = op.st
	}
	s.mu.Unlock()
	return op.st, op.err
}

// storeOpening is a storage being opened by one worker; done is closed when
// st or err is set.
type storeOpening struct {
	done chan struct{}
	st   blob.Store
	err  error
}

// errStoresClosed is a storage asked for after its Stores was closed.
var errStoresClosed = fault.New(fault.Unavailable, "the read has ended; its storages are closed")

// openStore opens the storage named name for reading, without s.mu held,
// finding the tenant's identifier first if no storage was opened yet.
func (s *Stores) openStore(ctx context.Context, name string) (blob.Store, error) {
	tn := s.tenantNow()
	if tn.ID == "" {
		id, err := s.tenantID(ctx, s.tenantName)
		if err != nil {
			return nil, err
		}
		tn = place.TenantOf(id, s.tenantName, s.p)
		s.mu.Lock()
		s.tenant = tn
		s.mu.Unlock()
	}
	srow, err := s.p.Storage(ctx, name)
	if err != nil {
		return nil, err
	}
	st, err := s.opener.OpenForReading(ctx, tn, srow)
	if err != nil {
		return nil, err
	}
	if w := s.seams.wrap; w != nil {
		st = w(name, st)
	}
	return st, nil
}

// Served returns the names of the storages that served a read through
// Open, Stat or a Source, in the order each first served, for the audit
// entry of the request: more than one when a replica served some of its
// instances.
func (s *Stores) Served() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.served)
}

// servedBy notes that the storage named name served a read.
func (s *Stores) servedBy(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(s.served, name) {
		s.served = append(s.served, name)
	}
}

// opened returns the storage named name if it is open, nil if not.
func (s *Stores) opened(name string) blob.Store {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open[name]
}

// tenantNow returns the tenant the storages are opened for, empty until the
// first is opened.
func (s *Stores) tenantNow() place.Tenant {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tenant
}

// now is the time of a damage record.
func (s *Stores) now() time.Time {
	if f := s.seams.now; f != nil {
		return f()
	}
	return time.Now()
}

// Close closes every storage opened; a second Close does nothing. The
// storages are closed without the lock held, so a storage slow to close
// does not stop the workers still asking (each is refused at once).
func (s *Stores) Close() {
	s.mu.Lock()
	s.closed = true
	open := s.open
	s.open = map[string]blob.Store{}
	s.mu.Unlock()
	for _, st := range open {
		_ = st.Close() // Only read from; nothing to lose.
	}
}
