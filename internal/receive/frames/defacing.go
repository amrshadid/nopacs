// SPDX-License-Identifier: Apache-2.0

package frames

import (
	"context"
	"errors"
	"io"
	"log/slog"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// FillDefacing makes one pass over every series of the tenant, in label
// order, and writes each series' defacing record, as the catalog keeps it,
// into the header of a version 3 sidecar written before the header held
// one. A rebuild reads the record back from the header only, and the record
// decides what defacing still guards (a structure set drawn on the series is
// held; a file sent again is compared with the defaced copy), so a header
// without it would let a rebuilt catalog forget that the series was
// defaced. The catalog's records are asked a page of series at a time, and
// only a series that has one has its sidecar read, so a tenant with no
// defaced series costs one query a page.
//
// A sidecar of version 2 is given its record by Upgrade, which writes the
// whole header; such a series, and one of version 1, is counted waiting. A
// catalog that keeps no defacing records has nothing to write. It returns
// as Upgrade does: when every series was checked, or at the first failure
// that is not a fact of a series, a pass run again going on from the first
// series not done, each sidecar being replaced whole or not at all.
func FillDefacing(ctx context.Context, cfg UpgradeConfig) (UpgradeReport, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	u := &upgrader{
		runner: &runner{cfg: Config{OpenStorage: cfg.OpenStorage, Enter: cfg.Enter, Lock: cfg.Lock, Busy: cfg.Busy, Clock: cfg.Clock,
			Logger: cfg.Logger, Sealer: cfg.Sealer}},
		cat: cfg.Catalog,
	}
	records, ok := cfg.Catalog.(tenant.SeriesDefacings)
	if !ok {
		return u.rep, nil
	}
	cursor := ""
	for {
		page, err := cfg.Catalog.ListSeries(ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: seriesPage, Cursor: cursor})
		if err != nil {
			return u.rep, err
		}
		uids := make([]string, 0, len(page.Items))
		for _, sc := range page.Items {
			uids = append(uids, sc.SeriesUID)
		}
		var got map[string]tenant.SeriesDefacing
		if len(uids) > 0 {
			if got, err = records.SeriesDefacings(ctx, uids); err != nil {
				return u.rep, u.catalogError(err)
			}
		}
		for _, sc := range page.Items {
			if _, ok := got[sc.SeriesUID]; !ok {
				continue
			}
			if err := u.defacing(ctx, records, sc); err != nil {
				return u.rep, err
			}
		}
		if page.Next == "" {
			return u.rep, nil
		}
		cursor = page.Next
	}
}

// defacing checks one series the catalog keeps a defacing record for and,
// when its sidecar is of version 3 and its header lacks the record, writes
// the record into it.
func (u *upgrader) defacing(ctx context.Context, records tenant.SeriesDefacings, sc tenant.CatalogSeries) error {
	path := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
	store, err := u.storage(ctx, sc.Storage)
	if err != nil {
		return err
	}
	key, err := metadataKey(path)
	if err != nil {
		return err
	}
	at := u.cfg.Clock.Now()
	head, ok, err := readHead(ctx, store, key, sidecar.HeadLength)
	if err != nil {
		return err
	}
	u.rep.SeriesChecked++
	if err := u.pause(ctx, u.cfg.Clock.Now().Sub(at)); err != nil {
		return err
	}
	if !ok {
		u.cfg.Logger.Warn("defacing: a series has no metadata on its storage", "patient", path.Patient, "study", path.Study, "series", path.Series)
		return nil
	}
	switch sidecar.VersionOf(head) {
	case sidecar.Version:
	case sidecar.VersionFrames, 1:
		u.rep.SeriesWaiting++
		return nil
	default:
		u.rep.SeriesLeft++
		u.cfg.Logger.Warn("defacing: a series' metadata is not in a form this version reads; it is left as it is",
			"patient", path.Patient, "study", path.Study, "series", path.Series)
		return nil
	}
	n, err := u.rewriteDefacing(ctx, records, sc.Storage, path, key)
	return u.settle(ctx, sc.Storage, path, key, n, err)
}

// rewriteDefacing replaces the series' version 3 sidecar by the same lines
// under a header that holds the catalog's defacing record, admitted and
// locked as rewrite is, the manifest sealed again beside it. It returns how
// many lines it wrote, 0 when under the lock the sidecar is no longer of
// version 3, its header already holds a record, or the catalog no longer
// keeps one.
func (u *upgrader) rewriteDefacing(ctx context.Context, records tenant.SeriesDefacings, storage string, path label.Path, key string) (int64, error) {
	store, release, err := u.admit(ctx, storage)
	if err != nil {
		return 0, err
	}
	defer release()
	unlock := u.cfg.Lock(storage, path)
	defer unlock()
	current, err := u.headerOn(ctx, store, key)
	if err != nil || current == nil || current.Defacing != nil {
		return 0, err
	}
	sc, err := u.cat.CatalogSeries(ctx, path)
	if err != nil {
		return 0, u.catalogError(err)
	}
	if sc.SeriesUID != current.SeriesUID {
		return 0, errDisagree
	}
	d, err := records.SeriesDefacing(ctx, sc.SeriesUID)
	if err != nil {
		return 0, u.catalogError(err)
	}
	if d == nil {
		return 0, nil
	}
	series := *current
	series.Defacing = sidecar.DefacingOf(d)
	reseal, err := u.beginReseal(ctx, u.cat, store, storage, path)
	if err != nil {
		return 0, err
	}
	oldRead, err := store.Read(ctx, key, 0, -1)
	if err != nil {
		return 0, storageError(err, "the series' metadata cannot be read")
	}
	defer func() { _ = oldRead.Close() }()
	old := hashed(oldRead)
	if err := forgetDigest(ctx, u.cat, sc.SeriesUID, storage); err != nil {
		return 0, err
	}
	var n int64
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		// The lines are kept as they are: only the header is the catalog's.
		got, err := sidecar.MergeSeries(pw, old, series, sidecar.List(nil), nil)
		if err == nil {
			err = reseal.check(old)
		}
		n = int64(got)
		_ = pw.CloseWithError(err)
		done <- err
	}()
	w, perr := store.Put(ctx, key, pr)
	_ = pr.CloseWithError(errors.New("the storage stopped reading"))
	if merr := <-done; merr != nil && !errors.Is(merr, io.ErrClosedPipe) {
		return 0, merr
	}
	if perr != nil {
		return 0, storageError(perr, "the series' metadata cannot be written")
	}
	manifest, err := reseal.finish(ctx, store, tenant.SHA256(w.SHA256))
	if err != nil {
		return 0, err
	}
	if err := recordRewrite(ctx, u.cat, u.cfg.Logger, u.cfg.Clock.Now(), path, sc.SeriesUID, storage, w, reseal.was(), manifest); err != nil {
		return 0, err
	}
	return n, nil
}

// headerOn reads the series' header from the first line of its sidecar on
// store: nil when the sidecar is gone or no longer of version 3.
func (u *upgrader) headerOn(ctx context.Context, store blob.Store, key string) (*sidecar.SeriesHeader, error) {
	rc, err := store.Read(ctx, key, 0, -1)
	if err != nil {
		if fault.KindOf(err) == fault.NotFound {
			return nil, nil
		}
		return nil, storageError(err, "the series' metadata cannot be read")
	}
	defer func() { _ = rc.Close() }()
	version, h, err := sidecar.Head(rc)
	switch {
	case errors.Is(err, sidecar.ErrFormat):
		return nil, err
	case err != nil:
		return nil, storageError(err, "the series' metadata cannot be read")
	case version != sidecar.Version:
		return nil, nil
	}
	return h, nil
}
