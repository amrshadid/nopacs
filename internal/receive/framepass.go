// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/frames"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// framePassRetry is how long the pass of frame tables waits after a pass
// that stopped on a failure (a storage or the database not answering)
// before it passes again from the first series.
const framePassRetry = time.Minute

// framePass gives the metadata sidecars written before frame tables
// existed their tables, and the series archived before the catalog kept
// their header values those values (frames.Run), once a start: every
// sidecar written after it starts has its tables already, and every series
// committed after it its values, because the archive step writes them, so
// one pass that ends leaves none to do. A pass that stops on a
// failure is run again after framePassRetry. One that ends with every
// series done is marked in the catalog (tenant.PassMarks), and a later start
// then reads only the metadata of the series whose digest the catalog lost;
// a start before that mark passes again, finding the series done by
// reading one small range of each.
// When it has ended the sidecars of the form before the series' header and
// the catalog's values are rewritten from the catalog (upgradePass), in the
// same goroutine, so a sidecar has its tables before it is rewritten, and
// then the version 3 headers written before they held the series' defacing
// record are given it (defacingPass).
// It runs while the workers run and ends with them.
func (p *Pipeline) framePass() {
	defer p.wg.Done()
	ctx := p.workCtx
	p.frameTables(ctx)
	if ctx.Err() == nil {
		p.upgradePass(ctx)
	}
	if ctx.Err() == nil {
		p.defacingPass(ctx)
	}
}

// frameTables runs the pass of frame tables until it ends without a failure
// or the pipeline stops.
func (p *Pipeline) frameTables(ctx context.Context) {
	cfg := frames.Config{
		Catalog: p.store,
		OpenStorage: func(ctx context.Context, name string) (blob.Store, error) {
			return p.cfg.OpenStorage(ctx, name)
		},
		Enter:       p.enterWrite,
		Lock:        p.passLock,
		HeaderLimit: p.headerLimit,
		Busy:        p.busy,
		Wake:        p.cfg.Wake,
		Clock:       p.cfg.Clock,
		Logger:      p.log,
		Sealer:      p.sealer(),
	}
	if ev, ok := p.store.(tenant.Events); ok {
		cfg.Events = ev
	}
	ended, err := p.store.PassEnded(ctx, tenant.PassFrames)
	if err != nil {
		// Read as not ended: the whole pass costs reads, never a series
		// left without its tables.
		p.log.Warn("whether the pass of frame tables ended before cannot be read; it passes over every series", "reason", fault.Message(err))
	}
	if ended {
		cfg.Settled = p.store
	}
	for ctx.Err() == nil {
		rep, err := frames.Run(ctx, cfg)
		if err == nil && !ended && rep.SeriesLeft == 0 {
			p.markPass(ctx, tenant.PassFrames)
		}
		if rep.SeriesDone > 0 {
			p.log.Info("frame tables were added to series archived before them", "series_done", rep.SeriesDone,
				"instances", rep.InstancesDone, "checked", rep.SeriesChecked)
		}
		if rep.SeriesFilled > 0 {
			p.log.Info("the catalog's header values were filled in for series archived before it kept them", "series_filled", rep.SeriesFilled)
		}
		if err == nil {
			return
		}
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			return
		}
		p.log.Warn("the pass of frame tables stopped; it passes again later", "reason", fault.Message(err))
		select {
		case <-ctx.Done():
			return
		case <-p.cfg.Clock.After(framePassRetry):
		}
	}
}

// sealer returns what the passes seal a series' manifest with beside the
// metadata file they rewrite, as the archive step seals it
// (encodeManifest); nil, leaving manifests as they are, for a pipeline
// given no keys, whose manifests are unsealed.
func (p *Pipeline) sealer() *frames.Sealer {
	if p.cfg.TenantID == "" || p.cfg.Keys == nil {
		return nil
	}
	return &frames.Sealer{TenantID: p.cfg.TenantID, Key: func(ctx context.Context) ([]byte, error) {
		return p.manifestKey.Manifest(ctx, p.store, p.cfg.Keys, p.cfg.TenantID)
	}}
}

// markPass records that the pass named ended with every series done, so the
// next start reads no series' metadata for it (tenant.PassMarks). A mark
// that fails is logged: the next start passes again, which costs reads and
// changes nothing.
func (p *Pipeline) markPass(ctx context.Context, pass string) {
	if err := p.store.MarkPassEnded(ctx, pass, p.now()); err != nil {
		p.log.Warn("a pass that ended with every series done could not be marked; the next start passes again", "pass", pass,
			"reason", fault.Message(err))
	}
}

// enterWrite asks the pipeline's write gate (Config.Pause) before a pass
// rewrites a series' sidecar on storage, as the archive step asks it before
// it writes: a switch of the storage to its replica then waits for the
// rewrite, or the rewrite for the switch. No gate admits every write.
func (p *Pipeline) enterWrite(ctx context.Context, storage string) (func(), error) {
	if p.cfg.Pause == nil {
		return func() {}, nil
	}
	return p.cfg.Pause.Enter(ctx, storage)
}

// passLock takes the lock the archive step holds while it writes the series'
// metadata and manifest on a storage, and returns its release.
func (p *Pipeline) passLock(storage string, path label.Path) func() {
	key, err := layout.ManifestKey(path)
	if err != nil {
		// A series the catalog lists has labels that make keys; the lock is
		// then still a lock of its own, by the labels.
		key = path.Patient + "/" + path.Study + "/" + path.Series
	}
	return p.lockSeries(storage, key)
}

// upgradePass rewrites the sidecars of the form before the series' header and
// the catalog's values (version 2) as version 3 from the catalog's rows
// (frames.Upgrade), once a start: the archive step writes version 3 for every
// series it makes after it starts, and for one it merges into a version 3
// sidecar, so a pass that ends leaves none to do. A series whose sidecar the
// catalog does not agree with is left as it is and reported in the log. A
// pass that stops on a failure is run again after framePassRetry, from the
// first series, which finds the series done by reading the first bytes of
// each. One that ends with no series left or waiting is marked in the
// catalog (tenant.PassMarks), and no later start runs it again.
func (p *Pipeline) upgradePass(ctx context.Context) {
	cfg := frames.UpgradeConfig{
		Catalog: p.store,
		OpenStorage: func(ctx context.Context, name string) (blob.Store, error) {
			return p.cfg.OpenStorage(ctx, name)
		},
		Enter:  p.enterWrite,
		Lock:   p.passLock,
		Busy:   p.busy,
		Clock:  p.cfg.Clock,
		Logger: p.log,
		Sealer: p.sealer(),
	}
	if ended, err := p.store.PassEnded(ctx, tenant.PassUpgrade); err != nil {
		p.log.Warn("whether the rewrite of older metadata ended before cannot be read; it passes over every series", "reason", fault.Message(err))
	} else if ended {
		return
	}
	for ctx.Err() == nil {
		rep, err := frames.Upgrade(ctx, cfg)
		if err == nil && rep.SeriesLeft == 0 && rep.SeriesWaiting == 0 {
			p.markPass(ctx, tenant.PassUpgrade)
		}
		if rep.SeriesDone > 0 {
			p.log.Info("series archived before the catalog's values were kept in their metadata were rewritten with them",
				"series_done", rep.SeriesDone, "instances", rep.InstancesDone, "checked", rep.SeriesChecked)
		}
		if rep.SeriesLeft > 0 || rep.SeriesWaiting > 0 {
			p.log.Warn("some series' metadata was left as it is", "disagreeing", rep.SeriesLeft, "waiting_for_frame_tables", rep.SeriesWaiting)
		}
		if err == nil {
			return
		}
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			return
		}
		p.log.Warn("the rewrite of older metadata stopped; it passes again later", "reason", fault.Message(err))
		select {
		case <-ctx.Done():
			return
		case <-p.cfg.Clock.After(framePassRetry):
		}
	}
}

// defacingPass writes each series' defacing record into the header of a
// version 3 sidecar written before the header held it (frames.FillDefacing),
// after upgradePass and as that pass is run: a rebuild reads the record from
// the header alone, and what defacing still guards (the structure sets drawn
// on a defaced series, a file sent again) is decided from it. The archive
// step writes the record into every header it writes, so a pass that ends
// leaves none to do; one that ends with no series left or waiting is marked
// in the catalog (tenant.PassDefacing), and no later start runs it again.
func (p *Pipeline) defacingPass(ctx context.Context) {
	cfg := frames.UpgradeConfig{
		Catalog: p.store,
		OpenStorage: func(ctx context.Context, name string) (blob.Store, error) {
			return p.cfg.OpenStorage(ctx, name)
		},
		Enter:  p.enterWrite,
		Lock:   p.passLock,
		Busy:   p.busy,
		Clock:  p.cfg.Clock,
		Logger: p.log,
		Sealer: p.sealer(),
	}
	if ended, err := p.store.PassEnded(ctx, tenant.PassDefacing); err != nil {
		p.log.Warn("whether the writing of defacing records into older metadata ended before cannot be read; it passes over every series",
			"reason", fault.Message(err))
	} else if ended {
		return
	}
	for ctx.Err() == nil {
		rep, err := frames.FillDefacing(ctx, cfg)
		if err == nil && rep.SeriesLeft == 0 && rep.SeriesWaiting == 0 {
			p.markPass(ctx, tenant.PassDefacing)
		}
		if rep.SeriesDone > 0 {
			p.log.Info("series defaced before their metadata kept the defacing record were rewritten with it",
				"series_done", rep.SeriesDone, "instances", rep.InstancesDone, "checked", rep.SeriesChecked)
		}
		if rep.SeriesLeft > 0 || rep.SeriesWaiting > 0 {
			p.log.Warn("some defaced series' metadata was left without its defacing record", "disagreeing", rep.SeriesLeft,
				"waiting_for_upgrade", rep.SeriesWaiting)
		}
		if err == nil {
			return
		}
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			return
		}
		p.log.Warn("the writing of defacing records into older metadata stopped; it passes again later", "reason", fault.Message(err))
		select {
		case <-ctx.Done():
			return
		case <-p.cfg.Clock.After(framePassRetry):
		}
	}
}

// busy reports whether reception is at work: a step in flight, or a file
// landed since the last time it was asked.
func (p *Pipeline) busy() bool {
	landed := p.stats.Landed.Load()
	moved := p.landedSeen.Swap(landed) != landed
	return moved || p.stepping.Load() > 0
}
