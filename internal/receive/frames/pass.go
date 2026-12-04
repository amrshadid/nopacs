// SPDX-License-Identifier: Apache-2.0

package frames

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Clock is the pass's source of time: Now for an event's time, After for
// each wait. The reception pipeline's clock is one.
type Clock interface {
	// Now returns the current time.
	Now() time.Time
	// After returns a channel that receives once d has passed.
	After(d time.Duration) <-chan time.Time
}

// Catalog lists a tenant's series, fills in the header values of one
// archived without them, and keeps the digest of each metadata file
// (DigestCatalog), which is all the pass asks of its database.
type Catalog interface {
	// ListSeries is tenant.SeriesReads.ListSeries.
	ListSeries(ctx context.Context, filter tenant.SeriesFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error)
	tenant.SeriesValueFill
	DigestCatalog
}

// The pass's bounds and pace.
const (
	// seriesPage is how many series one read of the catalog lists.
	seriesPage = 500
	// batchRanges and batchInstances bound one batch of a series' tables
	// held at once: a series with more is rewritten once a batch, the last
	// rewrite making it complete.
	batchRanges    = 1 << 20
	batchInstances = 1 << 16
	// busyFactor is how many times as long as an instance took the pass
	// waits after it while the pipeline is busy; when it is not, it waits
	// as long as the instance took.
	busyFactor = 9
	// busyFloor is the least it waits after an instance while the
	// pipeline is busy.
	busyFloor = 50 * time.Millisecond
)

// Config is what a pass is handed. Every port is given; none is opened
// here.
type Config struct {
	// Catalog lists the tenant's series.
	Catalog Catalog
	// Events is the tenant's feed, for the pass's progress; nil writes no
	// event.
	Events tenant.Events
	// OpenStorage opens one of the tenant's storages by name. The store is
	// the caller's: the pass never closes it. It is asked again for each
	// series, and again once Enter has admitted a rewrite, so a storage
	// whose place changed meanwhile (switched to its replica) is written on
	// the place its name names then.
	OpenStorage func(ctx context.Context, name string) (blob.Store, error)
	// Enter asks the gate every write to a storage asks before it lands
	// bytes there, before a series' sidecar is rewritten, and returns its
	// release, called once the rewrite has ended. An error writes nothing
	// and stops the pass, which is run again later from the first series not
	// done. Nil admits every rewrite.
	Enter func(ctx context.Context, storage string) (release func(), err error)
	// Lock takes the lock the archive step holds while it writes a series'
	// metadata and manifest on a storage, and returns its release.
	Lock func(storage string, path label.Path) (unlock func())
	// HeaderLimit is the most bytes of a file read as its header (the
	// setting receiver.header-limit).
	HeaderLimit func(ctx context.Context) int64
	// Busy says the pipeline has a step in flight or files arriving; the
	// pass then slows to a fraction of its pace. Nil is never busy.
	Busy func() bool
	// Wake is called after the pass wrote an event. Nil does nothing.
	Wake func()
	// Clock is the pass's clock.
	Clock Clock
	// Logger receives the pass's log lines: labels, counts and fault
	// messages only. Nil discards them.
	Logger *slog.Logger
	// Settled is set when an earlier pass over this catalog ended with
	// every series done (tenant.PassMarks): no series is then of the form
	// before frame tables, and every series archived since has its header
	// values, so the pass reads only the metadata of the series whose
	// digest the catalog lost, which Settled lists, to record it again,
	// instead of the start of every series' metadata. Nil passes over
	// every series.
	Settled Unrecorded

	// Sealer seals a series' manifest again beside the metadata file a
	// rewrite puts (reseal.go). Nil leaves manifests as they are: a
	// pipeline given no keys writes them unsealed.
	Sealer *Sealer

	// seams are a test's changes to the pass's bounds.
	seams seams
}

// seams are the bounds a test makes smaller, to see a series done in several
// batches without a series of that many instances; zero is the default.
type seams struct {
	// batchInstances is the most lines one batch gives a table.
	batchInstances int
}

// Report is what a pass did.
type Report struct {
	// SeriesChecked counts the series whose metadata version was read.
	SeriesChecked int64
	// SeriesDone counts the series whose metadata was rewritten complete.
	SeriesDone int64
	// InstancesDone counts the instances given a table.
	InstancesDone int64
	// SeriesFilled counts the series listed without a modality whose header
	// values were handed to the catalog.
	SeriesFilled int64
	// SeriesLeft counts the series left for the next pass to try again (a
	// sidecar that changed under the pass, or one a batch could not give a
	// table to): a pass that leaves any has not ended with every series
	// done.
	SeriesLeft int64
}

// Run makes one pass over every series of the tenant, in label order, and
// gives each series' metadata of version 1 the frame tables its lines lack,
// and each series the catalog lists without a modality, whatever its
// metadata's version, the header values its files say (the catalog's
// values, kept since a later version than the series may have been archived
// by).
// It returns when every series was checked, or at the first failure that is
// not a fact of a file (a storage or the database not answering, ctx
// ending), with what it did so far; a pass run again goes on from the
// first series not done, and a pass over series all done changes nothing.
func Run(ctx context.Context, cfg Config) (Report, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	r := &runner{cfg: cfg}
	if cfg.Settled != nil {
		return r.rep, r.settled(ctx)
	}
	cursor := ""
	for {
		page, err := cfg.Catalog.ListSeries(ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: seriesPage, Cursor: cursor})
		if err != nil {
			return r.rep, err
		}
		for _, sc := range page.Items {
			path := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
			if err := r.series(ctx, sc.Storage, path, sc.SeriesUID); err != nil {
				return r.rep, err
			}
			if sc.Values.Modality == "" {
				if err := r.fill(ctx, sc, path); err != nil {
					return r.rep, err
				}
			}
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	if r.rep.SeriesDone > 0 {
		r.event(ctx, &tenant.FramesAdded{SeriesDone: r.rep.SeriesDone, InstancesDone: r.rep.InstancesDone, Finished: true}, "end")
	}
	return r.rep, nil
}

// runner is one pass in progress.
type runner struct {
	cfg Config
	rep Report
}

// Unrecorded lists the series whose metadata digest the catalog lost
// (tenant.PassMarks.SidecarsUnrecorded).
type Unrecorded interface {
	// SidecarsUnrecorded is tenant.PassMarks.SidecarsUnrecorded.
	SidecarsUnrecorded(ctx context.Context, after string, limit int) ([]tenant.CatalogSeries, error)
}

// settled is the pass over a settled catalog (Config.Settled): only the
// series whose metadata digest the catalog lost have their file read, and
// their digest recorded again (settleDigest); every other series costs no
// read of its storage.
func (r *runner) settled(ctx context.Context) error {
	after := ""
	for {
		page, err := r.cfg.Settled.SidecarsUnrecorded(ctx, after, seriesPage)
		if err != nil {
			return err
		}
		for _, sc := range page {
			path := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
			key, err := metadataKey(path)
			if err != nil {
				return err
			}
			at := r.cfg.Clock.Now()
			r.rep.SeriesChecked++
			if err := r.settleDigest(ctx, r.cfg.Catalog, sc.Storage, path, key); err != nil {
				return err
			}
			if err := r.pause(ctx, r.cfg.Clock.Now().Sub(at)); err != nil {
				return err
			}
		}
		if len(page) < seriesPage {
			return nil
		}
		after = page[len(page)-1].SeriesUID
	}
}

// storage returns the storage of that name, opened for one series' reads: a
// store kept for the whole pass would go on naming the place a switch of
// the storage left.
func (r *runner) storage(ctx context.Context, name string) (blob.Store, error) {
	return r.cfg.OpenStorage(ctx, name)
}

// admit asks the gate of writes to the storage named and, once it admits
// the write, opens the storage, so the write lands on the place the name
// names after any switch the gate held it through. It returns the store
// and the gate's release, which the caller calls once its write has ended.
func (r *runner) admit(ctx context.Context, name string) (blob.Store, func(), error) {
	release := func() {}
	if r.cfg.Enter != nil {
		var err error
		if release, err = r.cfg.Enter(ctx, name); err != nil {
			return nil, nil, err
		}
	}
	store, err := r.cfg.OpenStorage(ctx, name)
	if err != nil {
		release()
		return nil, nil, err
	}
	return store, release, nil
}

// pause waits after a piece of work that took worked: as long again, or
// busyFactor times as long and at least busyFloor while the pipeline is
// busy, so reception always has the larger share.
func (r *runner) pause(ctx context.Context, worked time.Duration) error {
	d := worked
	if r.cfg.Busy != nil && r.cfg.Busy() {
		d = max(worked*busyFactor, busyFloor)
	}
	if d <= 0 {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.cfg.Clock.After(d):
		return nil
	}
}

// event appends one progress event, at the clock's time. A failure is
// logged: the progress itself is in the sidecars, which an event only
// reports.
func (r *runner) event(ctx context.Context, p *tenant.FramesAdded, keyed string) {
	if r.cfg.Events == nil {
		return
	}
	ev, err := tenant.NewEvent(p, r.cfg.Clock.Now().UTC().Truncate(time.Microsecond))
	if err != nil {
		r.cfg.Logger.Error("frames: an event the pass made is not valid; it is not written", "reason", fault.Message(err))
		return
	}
	sum := sha256.Sum256([]byte(keyed + "\x00" + ev.Payload() + "\x00" + ev.Time().String()))
	if _, err := r.cfg.Events.AppendEvents(ctx, []tenant.EventAppend{{Key: "frames-" + hex.EncodeToString(sum[:20]), Event: ev}}); err != nil {
		r.cfg.Logger.Warn("frames: a progress event could not be written", "reason", fault.Message(err))
		return
	}
	if r.cfg.Wake != nil {
		r.cfg.Wake()
	}
}

// recordRewrite tells the catalog that the metadata file of the series of
// seriesUID, at path, on storage was rewritten as the bytes w, still under the series'
// lock and the gate's admission: the catalog keeps the file's digest and
// queues the series' replicas, which hold the old file. A file rewritten
// without its manifest is otherwise news to nothing that copies or checks
// it. When the manifest was written again beside it (resealing), from the
// manifest of digest was to the one of digest manifest, the catalog takes
// the new manifest's digest in the same record. The digest of the file it
// replaced was dropped before the put (forgetDigest), so a record that
// fails here leaves the file unchecked until the next pass records it
// (settleDigest). A record the catalog declines (a purge or a correction
// that rewrites the series meanwhile, or, for a reseal, a manifest digest
// the catalog no longer names) is logged to log: the catalog then names a
// file or manifest the storage no longer holds until the writer that holds
// the series writes both again.
func recordRewrite(ctx context.Context, rec tenant.SidecarRewrites, log *slog.Logger, now time.Time, path label.Path, seriesUID, storage string,
	w blob.Written, was, manifest tenant.SHA256) error {
	if rec == nil || tenant.SHA256(w.SHA256).IsZero() {
		return nil
	}
	var err error
	recorded := false
	if manifest.IsZero() {
		recorded, err = rec.RecordSidecarRewritten(ctx, seriesUID, storage, tenant.SHA256(w.SHA256), now)
	} else {
		// The manifest is written; its digest is recorded even when the
		// pass is stopped, or the catalog would name a manifest the storage
		// no longer holds.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
		defer cancel()
		recorded, err = rec.RecordSidecarResealed(rctx, seriesUID, storage, tenant.SHA256(w.SHA256), was, manifest, now)
	}
	if err == nil && !recorded {
		log.Warn("the catalog did not record a series' metadata file rewritten; it names another until the series is written again",
			"patient", path.Patient, "study", path.Study, "series", path.Series, "storage", storage, "manifest_written", !manifest.IsZero())
	}
	return err
}

// metadataKey returns the key of the series' sidecar.
func metadataKey(path label.Path) (string, error) {
	key, err := layout.MetadataKey(path)
	if err != nil {
		return "", fault.Wrap(fault.Internal, err, "the series' labels make no key")
	}
	return key, nil
}

// readHead reads the first bytes of the series' sidecar, the ones that say
// its version, or reports that there is none.
func readHead(ctx context.Context, store blob.Store, key string, n int) ([]byte, bool, error) {
	rc, err := store.Read(ctx, key, 0, int64(n))
	if fault.KindOf(err) == fault.NotFound {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, storageError(err, "the series' metadata cannot be read")
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(io.LimitReader(rc, int64(n)))
	if err != nil {
		return nil, false, storageError(err, "the series' metadata cannot be read")
	}
	return b, true, nil
}

// storageError keeps a storage's failure with its kind: one the storage
// does not classify is the storage not answering.
func storageError(err error, message string) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	k := fault.KindOf(err)
	if k == fault.Internal {
		k = fault.Unavailable
	}
	return fault.Wrap(k, err, message)
}
