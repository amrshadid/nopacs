// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A series' manifest and metadata written again in place: by an instance
// delete's purge (the instance left out) and by a replace (the new
// revision in place of the old), and the digest of the metadata file each
// writes, which the catalog keeps (CatalogSeries.SidecarSHA256) so the file
// is checked like the instances it describes.

// metaWritten is what a rewrite of a series' manifest and metadata read and
// wrote: the SHA-256 of the manifest it read (before) and of the one it
// wrote (after), and of the metadata file it wrote (metadata, zero when
// the series had none to write again).
type metaWritten struct {
	before, after, metadata tenant.SHA256
}

// rewriteMetaLocked writes a series' manifest and metadata again on the
// storage named, inside the storage's write gate (gated), so a switch never
// finds half of them on the place it swaps away (rewriteMetaOn). The
// caller holds the series' lock.
func (e *Engine) rewriteMetaLocked(ctx context.Context, storage string, p label.Path, drop string, add *sidecar.Instance,
	file *manifest.File) (before, after, metadata tenant.SHA256, err error) {
	var w metaWritten
	err = e.gated(ctx, storage, func(st blob.Store) error {
		var err error
		w, err = e.rewriteMetaOn(ctx, st, p, drop, add, file)
		return err
	})
	return w.before, w.after, w.metadata, err
}

// rewriteMeta writes a series' manifest and metadata again on st, opened by
// a caller that holds the storage's write gate (hold), under the series'
// lock (rewriteMetaOn).
func (e *Engine) rewriteMeta(ctx context.Context, st blob.Store, storage string, p label.Path, drop string, add *sidecar.Instance,
	file *manifest.File) (metaWritten, error) {
	mk, err := layout.ManifestKey(p)
	if err != nil {
		return metaWritten{}, fault.Wrap(fault.Internal, err, "a manifest's key cannot be made")
	}
	unlock := e.lockSeries(storage, mk)
	defer unlock()
	return e.rewriteMetaOn(ctx, st, p, drop, add, file)
}

// rewriteMetaOn writes a series' manifest and metadata again at their keys
// on st: the instance drop left out (or replaced by add and file, a
// replace's new revision), and answers the SHA-256 of the manifest it read,
// of the one it wrote and of the metadata file it wrote. The metadata is
// written first: the manifest names what the series holds. The caller holds
// the series' lock and the storage's write gate.
func (e *Engine) rewriteMetaOn(ctx context.Context, st blob.Store, p label.Path, drop string, add *sidecar.Instance,
	file *manifest.File) (metaWritten, error) {
	var w metaWritten
	mk, _ := layout.ManifestKey(p)
	sk, _ := layout.MetadataKey(p)
	raw, err := readAll(ctx, st, mk, int64(manifest.MaxBytes))
	if err != nil {
		return w, err
	}
	w.before = sha256.Sum256(raw)
	if err := e.seams.at("meta-read"); err != nil {
		return w, err
	}
	m, err := manifest.Decode(bytes.NewReader(raw))
	if err != nil {
		return w, fault.Wrap(fault.Unavailable, err, "a series' manifest cannot be read")
	}
	files, err := e.heldFiles(ctx, st, p, m, func(uid string) bool { return uid == drop })
	if err != nil {
		return w, err
	}
	if file != nil {
		files = append(files, *file)
	}
	old, found, err := e.readMetadata(ctx, st, p, m)
	if err != nil {
		return w, err
	}
	if found {
		var buf bytes.Buffer
		var added []sidecar.Instance
		if add != nil {
			added = append(added, *add)
		}
		if _, err := sidecar.Merge(&buf, bytes.NewReader(old), sidecar.List(added), func(uid string) bool { return uid == drop }); err != nil {
			return w, fault.Wrap(fault.Unavailable, err, "a series' metadata cannot be written again")
		}
		sum := sha256.Sum256(buf.Bytes())
		if _, err := st.Put(ctx, sk, &buf); err != nil {
			return w, err
		}
		w.metadata = sum
	}
	b, err := e.sealManifest(ctx, files, w.metadata)
	if err != nil {
		return w, err
	}
	if _, err := st.Put(ctx, mk, bytes.NewReader(b)); err != nil {
		return w, err
	}
	w.after = sha256.Sum256(b)
	return w, nil
}

// seriesContents is the part of the tenant's database that lists the
// instances a series holds (tenant.SeriesContents).
type seriesContents interface {
	SeriesInstances(ctx context.Context, seriesUID string, page master.Page) ([]tenant.SeriesInstance, string, error)
}

// heldFiles returns the files a series' manifest written again lists, but
// those skip names: every instance the catalog holds in the series at p,
// as a reception writes it (the catalog's own list, from which every
// manifest is made), never the files of read, the manifest on the storage.
// A manifest is sealed when it is written, so one made from what the
// storage holds would seal whatever anyone who can write to the storage
// put there: an entry edited to name other bytes, an instance dropped, an
// older manifest put back. A database that cannot list the series (a
// store of a test's own) has read's files taken only when read carries
// the tenant's seal beside the metadata file as it is; one that does not
// is refused.
func (e *Engine) heldFiles(ctx context.Context, st blob.Store, p label.Path, read manifest.Manifest, skip func(uid string) bool) ([]manifest.File, error) {
	sr, ok := e.cfg.Store.(seriesReader)
	sc, ok2 := e.cfg.Store.(seriesContents)
	if !ok || !ok2 {
		key, err := e.manifestKey.Manifest(ctx, e.cfg.Store, e.cfg.Keys, e.cfg.TenantID)
		if err != nil {
			return nil, fault.Wrap(fault.KindOf(err), err, "a series' manifest cannot be checked: "+fault.Message(err))
		}
		sk, _ := layout.MetadataKey(p)
		_, meta, err := hashOf(ctx, st, sk)
		if err != nil && fault.KindOf(err) != fault.NotFound {
			return nil, err
		}
		if err := record.VerifyManifest(read, e.cfg.TenantID, key, meta); err != nil {
			return nil, fault.Wrap(fault.Precondition, err, "the series' manifest on the storage is not the one the archive sealed; it is not written again")
		}
		var out []manifest.File
		for _, f := range read.Files {
			if !skip(f.SOPInstanceUID) {
				out = append(out, f)
			}
		}
		return out, nil
	}
	series, err := sr.CatalogSeries(ctx, p)
	if err != nil {
		return nil, err
	}
	var out []manifest.File
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		ins, next, err := sc.SeriesInstances(ctx, series.SeriesUID, page)
		if err != nil {
			return nil, err
		}
		for _, in := range ins {
			if !skip(in.SOPInstanceUID) {
				out = append(out, manifest.File{Key: in.Key, Offset: in.Offset, Length: in.Length, Size: in.Size,
					SHA256: in.ArchivedSHA256.String(), SOPInstanceUID: in.SOPInstanceUID})
			}
		}
		if next == "" {
			return out, nil
		}
		page.Cursor = next
	}
}

// sealManifest returns the bytes of a series' manifest of files, sealed for
// the tenant under its manifest key, read once from its database with the
// installation keys (tenantkey.Manifest, record.SealManifest), with
// metadata, the digest of the series' metadata file written with it (zero
// for a series with none): every manifest a correction writes is sealed as
// a reception's is, so a rebuild with no catalog, here or on an
// installation the tenant moves to, takes it, and its metadata file, as the
// archive's and leaves out one that is not.
func (e *Engine) sealManifest(ctx context.Context, files []manifest.File, metadata tenant.SHA256) ([]byte, error) {
	key, err := e.manifestKey.Manifest(ctx, e.cfg.Store, e.cfg.Keys, e.cfg.TenantID)
	if err != nil {
		return nil, fault.Wrap(fault.KindOf(err), err, "a series' manifest cannot be sealed: "+fault.Message(err))
	}
	b, err := record.SealManifest(manifest.Manifest{Files: files}, e.cfg.TenantID, key, metadata)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "a series' manifest cannot be made")
	}
	return b, nil
}

// sidecarRecorder is the part of the tenant's database that keeps the
// digest of a series' metadata file rewritten without a publish
// (tenant.SidecarRewrites).
type sidecarRecorder interface {
	RecordSidecarRewritten(ctx context.Context, seriesUID, storage string, sidecar tenant.SHA256, now time.Time) (bool, error)
}

// seriesReader is the part of the tenant's database that reads a series by its
// labels (tenant.SeriesReads).
type seriesReader interface {
	CatalogSeries(ctx context.Context, p label.Path) (tenant.CatalogSeries, error)
}

// recordMeta keeps, once an instance delete's purge has ended, the digest
// of the metadata file it wrote on the series' primary, so a read, a scrub
// and the replicas check that file again rather than leave it unchecked
// until the series' next commit. It is called under the series' lock, and
// keeps the digest only while the catalog holds the manifest the purge
// wrote with it: a digest kept beside another manifest would name a file
// that manifest was not written with. A failure is logged: the file stays
// unchecked, never checked against the wrong digest.
func (e *Engine) recordMeta(ctx context.Context, s tenant.CorrectionSeries, manifestSum, metaSum tenant.SHA256) {
	rec, ok := e.cfg.Store.(sidecarRecorder)
	sr, reads := e.cfg.Store.(seriesReader)
	if !ok || !reads || metaSum.IsZero() {
		return
	}
	series, err := sr.CatalogSeries(ctx, s.Path)
	if err != nil || series.SeriesUID != s.SeriesUID || series.ManifestSHA256 != manifestSum {
		return
	}
	if _, err := rec.RecordSidecarRewritten(ctx, s.SeriesUID, s.Storage, metaSum, e.now()); err != nil {
		e.cfg.Log.Warn("a purged series' metadata digest could not be kept; the file is unchecked until the series' next commit",
			"error", fault.Message(err))
	}
}

// maxMetadataBytes bounds a series' metadata file a correction reads whole
// to merge: one larger is refused rather than held in memory.
const maxMetadataBytes = 1 << 30

// readMetadata reads the series' metadata file at p on st whole, once, and
// answers its bytes, or false when the series has none. The bytes merged
// are the bytes checked: a file neither the catalog nor the manifest read
// vouches for is refused (vouchMetadata), and nothing is read a second
// time, so a file put back on the storage between two reads cannot pass
// the check with one copy and be merged from the other.
func (e *Engine) readMetadata(ctx context.Context, st blob.Store, p label.Path, read manifest.Manifest) ([]byte, bool, error) {
	sk, err := layout.MetadataKey(p)
	if err != nil {
		return nil, false, fault.Wrap(fault.Internal, err, "a metadata file's key cannot be made")
	}
	b, err := readAll(ctx, st, sk, maxMetadataBytes)
	if fault.KindOf(err) == fault.NotFound {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if err := e.vouchMetadata(ctx, p, read, sha256.Sum256(b)); err != nil {
		return nil, false, err
	}
	return b, true, nil
}

// vouchMetadata refuses a series' metadata file read from a storage, of
// digest got, beside the manifest read, that neither the catalog's digest
// of the series' file nor the manifest's seal vouches for
// (record.VouchMetadata): merged and sealed again, an edit made on the
// storage would become the archive's own.
func (e *Engine) vouchMetadata(ctx context.Context, p label.Path, read manifest.Manifest, got tenant.SHA256) error {
	var kept tenant.SHA256
	if sr, ok := e.cfg.Store.(seriesReader); ok {
		sc, err := sr.CatalogSeries(ctx, p)
		switch {
		case err == nil:
			kept = sc.SidecarSHA256
		case fault.KindOf(err) != fault.NotFound:
			return err
		}
	}
	var key []byte
	if e.cfg.Keys != nil {
		k, err := e.manifestKey.Manifest(ctx, e.cfg.Store, e.cfg.Keys, e.cfg.TenantID)
		if err != nil {
			return fault.Wrap(fault.KindOf(err), err, "a series' metadata file cannot be checked: "+fault.Message(err))
		}
		key = k
	}
	err := record.VouchMetadata(got, kept, read, e.cfg.TenantID, key)
	if errors.Is(err, record.ErrMetadataUnvouched) {
		return fault.Wrap(fault.Precondition, err, "the series' metadata file on the storage is not the one the archive wrote; it is not written again")
	}
	return err
}
