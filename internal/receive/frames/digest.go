// SPDX-License-Identifier: Apache-2.0

package frames

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The catalog keeps the SHA-256 of each series' metadata file
// (tenant.CatalogSeries.SidecarSHA256), against which reads and scrubs check
// every copy. A pass that rewrites a file drops the digest before its put
// (forgetDigest) and records the new one after (recordRewrite): a record
// that fails then leaves the file unchecked, never checked against the file
// it replaced, which would make every copy read as changed and keep the
// replicas from ever being in step. A file a pass leaves as it is gets its
// digest recorded when the catalog keeps none, or when the storage's own
// SHA-256 of it shows another (settleDigest): so a record lost after a put
// is made by the next pass, and a series archived before digests were kept
// gets one.

// DigestCatalog is what a pass asks of the catalog about a metadata file's
// digest: the series as it stands, and the records of the file.
type DigestCatalog interface {
	// CatalogSeries is tenant.SeriesReads.CatalogSeries.
	CatalogSeries(ctx context.Context, path label.Path) (tenant.CatalogSeries, error)
	tenant.SidecarRewrites
}

// forgetDigest drops the digest the catalog keeps of the metadata file of
// the series of series on storage, before a pass puts a new file there.
func forgetDigest(ctx context.Context, rec tenant.SidecarRewrites, seriesUID, storage string) error {
	if rec == nil {
		return nil
	}
	if _, err := rec.ForgetSidecar(ctx, seriesUID, storage); err != nil {
		return err
	}
	return nil
}

// settleDigest records, for a series whose metadata file at key the pass
// leaves as it is, the file's digest when the catalog keeps none, or keeps
// one the storage's own SHA-256 of the file (where the storage keeps one)
// shows is of another file. A file the storage keeps no SHA-256 of and the
// catalog has a digest for is not read: the scrub reads every file whole.
// The file is read, and the catalog read again, admitted by the gate of
// writes to the storage and under the series' lock, as a rewrite is, so no
// change of the series comes between the read and the record.
func (r *runner) settleDigest(ctx context.Context, cat DigestCatalog, storage string, path label.Path, key string) error {
	if cat == nil {
		return nil
	}
	sc, held, err := seriesOf(ctx, cat, path, storage)
	if err != nil || !held {
		return err
	}
	if !sc.SidecarSHA256.IsZero() {
		store, err := r.storage(ctx, storage)
		if err != nil {
			return err
		}
		info, err := store.Stat(ctx, key)
		if fault.KindOf(err) == fault.NotFound {
			return nil
		}
		if err != nil {
			return storageError(err, "the series' metadata cannot be read")
		}
		if !info.HasSHA256 || tenant.SHA256(info.SHA256) == sc.SidecarSHA256 {
			return nil
		}
	}
	store, release, err := r.admit(ctx, storage)
	if err != nil {
		return err
	}
	defer release()
	unlock := r.cfg.Lock(storage, path)
	defer unlock()
	sum, ok, err := fileSum(ctx, store, key)
	if err != nil || !ok {
		return err
	}
	if sc, held, err = seriesOf(ctx, cat, path, storage); err != nil || !held || sc.SidecarSHA256 == sum {
		return err
	}
	// The digest kept is one a writer may later take the file by
	// (record.VouchMetadata), so a file the manifest the catalog names is
	// not sealed beside is not recorded: it is a file changed on the
	// storage, which the scrub reports, never one the archive wrote.
	reseal, err := r.cfg.Sealer.beginReseal(ctx, store, path, sc.ManifestSHA256)
	if err == nil && reseal != nil {
		err = reseal.beside(sum)
	}
	if errors.Is(err, errNotSealed) {
		r.cfg.Logger.Warn("a series' metadata file is not the one its manifest is sealed beside; its digest is not recorded",
			"patient", path.Patient, "study", path.Study, "series", path.Series)
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := cat.RecordSidecarRewritten(ctx, sc.SeriesUID, storage, sum, r.cfg.Clock.Now()); err != nil {
		return err
	}
	return nil
}

// seriesOf returns the catalog's series at path, and whether it is held on
// storage with a manifest digest (a series gone, moved or without one has no
// metadata digest to keep).
func seriesOf(ctx context.Context, cat DigestCatalog, path label.Path, storage string) (tenant.CatalogSeries, bool, error) {
	sc, err := cat.CatalogSeries(ctx, path)
	if fault.KindOf(err) == fault.NotFound {
		return sc, false, nil
	}
	if err != nil {
		return sc, false, err
	}
	return sc, sc.Storage == storage && !sc.ManifestSHA256.IsZero(), nil
}

// fileSum returns the SHA-256 of the object at key: the storage's own when
// it keeps one, else from the object read whole; false when there is none.
func fileSum(ctx context.Context, store blob.Store, key string) (tenant.SHA256, bool, error) {
	info, err := store.Stat(ctx, key)
	if fault.KindOf(err) == fault.NotFound {
		return tenant.SHA256{}, false, nil
	}
	if err != nil {
		return tenant.SHA256{}, false, storageError(err, "the series' metadata cannot be read")
	}
	if info.HasSHA256 {
		return tenant.SHA256(info.SHA256), true, nil
	}
	rc, err := store.Read(ctx, key, 0, -1)
	if fault.KindOf(err) == fault.NotFound {
		return tenant.SHA256{}, false, nil
	}
	if err != nil {
		return tenant.SHA256{}, false, storageError(err, "the series' metadata cannot be read")
	}
	defer func() { _ = rc.Close() }() // Only read from.
	h := sha256.New()
	if _, err := io.Copy(h, rc); err != nil {
		return tenant.SHA256{}, false, storageError(err, "the series' metadata cannot be read")
	}
	return tenant.SHA256(h.Sum(nil)), true, nil
}
