// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amrshadid/go-dicom/dataset"

	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/deface"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/incoming"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenantkey"
)

// Pipeline is one tenant's reception pipeline: it takes files from sources
// (Accept), records or holds each, and carries each reception through its
// steps with leased work. Make one with New, run it with Start, end it with
// Stop.
type Pipeline struct {
	cfg   Config
	store tenant.Pipeline
	area  *incoming.Area
	log   *slog.Logger

	// started is when this process's pipeline started: a reception that
	// was receiving across a restart counts its quiet period from it.
	started time.Time

	receivers   *receiverCache
	ruleCache   ruleCache
	receptions  *receptionCache
	batch       *batcher
	seriesLocks keyedMutex
	// joinSeen keeps the frames of reference of joined studies' series a
	// reception vouched for (joinseen.go).
	joinSeen joinSeen
	// deid keeps the keys and engines of de-identification (deid.go).
	deid deid
	// manifestKey keeps the tenant's manifest key once read
	// (encodeManifest).
	manifestKey tenantkey.Cache
	// quota admits new files against the tenant's quota (quota.go).
	quota quotaGate
	// rejections keeps the count of pending rejection targets and the
	// bound on a note's targets (rejection.go).
	rejections rejectionState
	// defacing keeps the tenant's setting deface last read (deface.go).
	defacing defaceState

	// mu guards stopping and accepting, so Stop's wait cannot pass an
	// Accept, or a decision (enterDecision), that has just begun.
	mu        sync.Mutex
	stopping  bool
	accepting sync.WaitGroup
	// naming orders every name given to a held file around a release of
	// its record. A hold's writer holds it from the write of the record
	// until the recorded name is given (writeHolds, holdAtOnce); Release
	// holds it from its read of the record, through the landed name and
	// the store's release, to the recorded name it gives back when the
	// store refuses (releaseNamed). Without it a recorded name given
	// between a release's landed name and its recorded release (a hold's
	// write that lands after a release came in, its retry after a lost
	// commit answer, a second release's refusal) leaves the file recorded
	// with only a released row keeping it, which a crash before its check
	// leaves looking like a file let go, for the next start to tell apart.
	//
	// It is taken before any database transaction, and nothing that holds
	// a transaction, mu or the batcher's lock waits on it.
	naming nameLock

	// wg holds every goroutine the pipeline starts; Stop waits for it.
	wg sync.WaitGroup
	// stopWork ends the workers' loops; abort ends the steps in flight.
	stopWork, abort  context.CancelFunc
	workCtx, stepCtx context.Context
	poke             chan struct{}
	// due is the earliest due time of a unit queued for later, which an
	// idle worker's wait does not pass (idle.go).
	due       dueTimes
	batchStop chan struct{}
	running   atomic.Bool

	stats Stats
	// meter measures the throughput a status reports.
	meter meter
	// stepping counts the steps in flight, and landedSeen the files landed
	// when the pass of frame tables last asked (busy).
	stepping, landedSeen atomic.Int64

	// limit is the header bound last read and when (headerLimit).
	limit struct {
		mu    sync.Mutex
		bytes int64
		read  time.Time
	}

	// hook, when not nil, runs at each durable effect of each step, for a
	// test that stops the process there or watches the steps
	// (export_test.go).
	hook func(point string)
	// seams are what a test of this package sets beside hook.
	seams struct {
		// defaceTemplate is the head the defacing engine fits; nil is the
		// embedded template.
		defaceTemplate *deface.Template
		// decideFace decides in place of the defacing engine.
		decideFace func(context.Context, []*dataset.Dataset, deface.Options) (*deface.Plan, error)
		// keepTemps takes files found being written at start in as
		// landed ones, as on Windows (tempsMayBeOwed), on any system.
		keepTemps bool
		// notesUnseen makes landing read no file as a rejection note
		// (rejectionTitled), as a header that hides its title would, so a
		// test reaches the hold of a joined note after the profile.
		notesUnseen bool
	}
}

// Stats are the pipeline's running counts since it started.
type Stats struct {
	// Landed counts files kept in the incoming area and acknowledged.
	Landed atomic.Int64
	// Recorded counts files recorded as received.
	Recorded atomic.Int64
	// Held counts files held in quarantine by the receiving side.
	Held atomic.Int64
	// EarlyDuplicates counts files the catalog already held, whose bytes
	// were let go when they were recorded.
	EarlyDuplicates atomic.Int64
	// Refused counts files refused as a temporary failure.
	Refused atomic.Int64
	// Dropped counts files a discard rule dropped, by receiver.
	Dropped ReceiverCounts
	// StepsDone counts steps that completed; StepsFailed those that failed
	// an attempt.
	StepsDone, StepsFailed atomic.Int64
	// MissingFiles counts files the database says are in the incoming
	// area and that Recover did not find there.
	MissingFiles atomic.Int64
}

// New returns a pipeline for the tenant cfg names. It opens the tenant's
// incoming area and does nothing else until Start.
func New(cfg Config) (*Pipeline, error) {
	cfg, err := cfg.withDefaults()
	if err != nil {
		return nil, err
	}
	area, err := incoming.Open(cfg.IncomingRoot, cfg.Tenant)
	if err != nil {
		return nil, err
	}
	p := &Pipeline{
		cfg:        cfg,
		store:      cfg.Store,
		area:       area,
		log:        cfg.Logger.With("tenant", cfg.Tenant),
		receivers:  newReceiverCache(cfg.Store, cfg.Clock),
		receptions: newReceptionCache(),
		poke:       make(chan struct{}, 1),
		naming:     make(nameLock, 1),
	}
	p.batch = newBatcher(p)
	return p, nil
}

// nameLock is Pipeline.naming: a one-slot semaphore, so a waiter can give up
// when its context ends, which a sync.Mutex does not allow. A release request
// waits on it behind a hold's writer, and must not wait past its own
// deadline or cancel.
type nameLock chan struct{}

// holdWriteLimit bounds the database writes of one hold batch, which run
// under Pipeline.naming. Without a bound a database that never answers
// would keep the lock, and with it every release, forever. It is far above
// a healthy batch of holds (a few hundred rows in one transaction) and
// below the time an operator waits before calling the archive hung; a hold
// that times out is kept and tried again.
const holdWriteLimit = 2 * time.Minute

// Lock takes the lock and waits as long as it takes: for a hold's writer,
// whose own writes are bounded by holdWriteLimit.
func (l nameLock) Lock() { l <- struct{}{} }

// lock takes the lock, or gives up with the context's error as an
// Unavailable fault when ctx ends first, so a caller that can be asked again
// is never held by a writer that is slow.
func (l nameLock) lock(ctx context.Context) error {
	select {
	case l <- struct{}{}:
		return nil
	default:
	}
	select {
	case l <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fault.Wrap(fault.Unavailable, ctx.Err(), "the release waited too long for a hold being written; try again")
	}
}

// Unlock lets the lock go. It must follow a Lock or a successful lock.
func (l nameLock) Unlock() { <-l }

// Stats returns the pipeline's running counts.
func (p *Pipeline) Stats() *Stats { return &p.stats }

// now returns the clock's time, in UTC and to the microsecond a store keeps,
// so a time read back compares equal to the one written.
func (p *Pipeline) now() time.Time {
	return p.cfg.Clock.Now().UTC().Truncate(time.Microsecond)
}

// headerLimit returns the bound a file's header is read within: the one
// read from Config.HeaderLimit, again once HeaderLimitInterval has passed.
// A read that fails keeps the last bound, or header.MaxHeader before any,
// and is logged: a setting that cannot be read never stops a reception.
func (p *Pipeline) headerLimit(ctx context.Context) int64 {
	if p.cfg.HeaderLimit == nil {
		return header.MaxHeader
	}
	now := p.cfg.Clock.Now()
	p.limit.mu.Lock()
	defer p.limit.mu.Unlock()
	if p.limit.bytes > 0 && now.Sub(p.limit.read) < HeaderLimitInterval && !now.Before(p.limit.read) {
		return p.limit.bytes
	}
	n, err := p.cfg.HeaderLimit(ctx)
	switch {
	case err != nil:
		p.log.Warn("receive: the header limit could not be read; the last one is kept", "reason", fault.Message(err))
	case n > 0:
		p.limit.bytes = n
	}
	p.limit.read = now
	if p.limit.bytes <= 0 {
		return header.MaxHeader
	}
	return p.limit.bytes
}

// at runs the test hook at a named point.
func (p *Pipeline) at(point string) {
	if p.hook != nil {
		p.hook(point)
	}
}

// wake tells the live feed that a commit wrote events.
func (p *Pipeline) wake() { p.cfg.Wake() }

// wakeWorkers makes an idle worker look for work at once.
func (p *Pipeline) wakeWorkers() {
	select {
	case p.poke <- struct{}{}:
	default:
	}
}

// newID returns a random id in the form master.ValidateID takes: 128 bits in
// lowercase hex.
func newID() string { return randid.Hex(16) }

// derivedID returns an id made from parts, the same each time for the same
// parts: a record written again after a crash takes the id it took the first
// time, so the store skips it (HoldFiles skips an id it holds).
func derivedID(prefix string, parts ...string) string {
	h := sha256.New()
	for _, s := range parts {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return prefix + hex.EncodeToString(h.Sum(nil))[:40]
}

// safe returns the message of err that may be logged and kept: a fault's
// message, written to be shown, never a driver's raw text.
func safe(err error) string { return fault.Message(err) }

// reasonText returns err's safe message cut to what a unit's last error
// holds.
func reasonText(err error) string {
	s := safe(err)
	if s == "" {
		s = "the step failed"
	}
	if len(s) > tenant.MaxWorkTextLength {
		// A rune cut in two at the end is invalid UTF-8, which
		// ToValidUTF8 drops.
		s = s[:tenant.MaxWorkTextLength]
	}
	return strings.ToValidUTF8(s, "")
}

// keyedMutex is a set of mutexes by key, each made on first use and kept
// while held.
type keyedMutex struct {
	mu    sync.Mutex
	locks map[string]*keyedEntry
}

type keyedEntry struct {
	mu   sync.Mutex
	refs int
}

// lock locks key and returns its unlock.
func (k *keyedMutex) lock(key string) func() {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = map[string]*keyedEntry{}
	}
	e := k.locks[key]
	if e == nil {
		e = &keyedEntry{}
		k.locks[key] = e
	}
	e.refs++
	k.mu.Unlock()
	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		k.mu.Lock()
		e.refs--
		if e.refs == 0 {
			delete(k.locks, key)
		}
		k.mu.Unlock()
	}
}

// SeriesLocks are the locks of a tenant's series, by storage and manifest key,
// shared by every writer of a series' manifest and sidecar in the process
// (Config.SeriesLocks). Its zero value is ready to use.
type SeriesLocks struct {
	k keyedMutex
}

// Lock takes the lock of the series whose manifest is at manifestKey on the
// storage named storage, and returns its release.
func (s *SeriesLocks) Lock(storage, manifestKey string) func() {
	return s.k.lock(storage + "\x00" + manifestKey)
}

// itoa returns n in decimal.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// validUID reports whether s is a well-formed UID (PS3.5 9.1).
func validUID(s string) bool { return uid.Valid(s) }
