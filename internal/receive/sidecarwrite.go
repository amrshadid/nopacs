// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"crypto/sha256"
	"errors"
	"hash"
	"io"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/frames"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The series' metadata file written at archive: its lines merged with the
// file the storage holds, each read from the bytes put.

// putSidecar writes the series' metadata sidecar: the sidecar the storage
// holds, merged with this reception's instances, streamed to the storage as
// it is made, each instance's header and frame table read from its
// incoming copy only when its line is written. It returns the SHA-256 of
// the bytes put, which the commit keeps with the manifest's, so a replica's
// copy and a read of the file are checked against it. It sets values to what the
// first of those headers says of the series and its study (seriesValues),
// which the commit gives the catalog, so no header is read twice; that
// first line is made before the sidecar's header is written, which holds
// the values the catalog will keep. It sets instanceRows[i], one for each of
// puts, to the instance search row of puts[i], read from the data set its line's
// text is written from (instanceRow), which gives what that line gives any
// reader of the file.
//
// The header and the lines kept come from what the catalog holds (c): for
// a series the catalog does not hold, a sidecar on the storage is one an
// attempt that never committed wrote, and nothing of it is kept, since
// every line it holds is one the manifest does not list.
func (p *Pipeline) putSidecar(ctx context.Context, store blob.Store, key string, c seriesCatalog, seriesUID string, r tenant.Reception,
	at time.Time, puts []written, drop func(string) bool, ids tenant.CatalogIDs, values *tenant.SeriesValues, searched *search.Row,
	instanceRows []search.InstanceRow, vouch func(tenant.SHA256) error) (tenant.SHA256, error) {
	var old io.Reader
	var oldSum hash.Hash
	if c.hasSeries {
		rc, err := store.Read(ctx, key, 0, -1)
		switch {
		case err == nil:
			// The file kept is read once, through its digest, and the put is
			// cut off unless the catalog or the manifest vouches for exactly
			// the bytes merged (record.VouchMetadata).
			oldSum = sha256.New()
			old = io.TeeReader(rc, oldSum)
			defer func() { _ = rc.Close() }()
		case fault.KindOf(err) != fault.NotFound:
			return tenant.SHA256{}, storageError(err, "the series' metadata cannot be read")
		}
	}
	meta := p.sidecarMetaFor(ctx, r, c, seriesUID, at, ids)
	if err := p.withNumbers(ctx, &meta, r, c, seriesUID); err != nil {
		return tenant.SHA256{}, err
	}
	first, h, firstRow, err := p.sidecarLine(ctx, meta, puts[0])
	if err != nil {
		return tenant.SHA256{}, err
	}
	*values = seriesValues(h)
	*searched = p.searchRow(ctx, puts, h)
	meta.withValues(c, *values)
	instanceRows[0] = firstRow
	i := 0
	added := func() (sidecar.Instance, bool, error) {
		if i == len(puts) {
			return sidecar.Instance{}, false, nil
		}
		wr := puts[i]
		i++
		if i == 1 {
			return first, true, nil
		}
		in, _, row, err := p.sidecarLine(ctx, meta, wr)
		if err != nil {
			return sidecar.Instance{}, false, err
		}
		// Set here, by the goroutine that merges the lines; the caller
		// reads instanceRows only once that goroutine has ended.
		instanceRows[i-1] = row
		return in, true, nil
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, err := sidecar.MergeSeries(pw, old, meta.series, added, drop)
		if err == nil && old != nil {
			if _, err = io.Copy(io.Discard, old); err == nil {
				var got tenant.SHA256
				oldSum.Sum(got[:0])
				err = vouch(got)
			}
		}
		_ = pw.CloseWithError(err)
		done <- err
	}()
	w, perr := store.Put(ctx, key, pr)
	_ = pr.CloseWithError(errors.New("the storage stopped reading"))
	merr := <-done
	if merr != nil && !errors.Is(merr, io.ErrClosedPipe) {
		if fault.KindOf(merr) == fault.Internal {
			return tenant.SHA256{}, fault.Wrap(fault.Internal, merr, "the series' metadata cannot be made")
		}
		return tenant.SHA256{}, merr
	}
	if perr != nil {
		return tenant.SHA256{}, storageError(perr, "the series' metadata cannot be written")
	}
	return tenant.SHA256(w.SHA256), nil
}

// metadataVouch returns the check putSidecar makes of the series' metadata
// file it merges, of the series cat holds, before it replaces it: the file
// is the one the catalog keeps the digest of, or the manifest at
// manifestKey on store, read then, under the series' lock, lists the files
// of that series and is sealed beside it (record.VouchMetadata), or the
// file this step put itself (*wrote, once set: a commit tried again after
// the catalog's ids moved merges it). A pipeline given no keys checks the
// catalog's digest alone.
//
// The seal binds a manifest's files and the metadata digest to the tenant,
// not to the series' place: a sealed pair of another series of the tenant,
// copied over this one's, verifies. A manifest is therefore taken only when
// its files are under this series' own key (ownManifest); otherwise the
// catalog's digest alone decides.
func (p *Pipeline) metadataVouch(ctx context.Context, store blob.Store, manifestKey string, cat seriesCatalog, wrote *tenant.SHA256) func(tenant.SHA256) error {
	return func(got tenant.SHA256) error {
		if !wrote.IsZero() && got == *wrote {
			return nil
		}
		return p.vouchMetadata(ctx, manifestKey, cat, got, func() (manifest.Manifest, error) {
			return readManifest(ctx, store, manifestKey)
		})
	}
}

// vouchMetadata is metadataVouch's check of got, the digest of the
// metadata file of the series cat holds, with the series' manifest given
// by read, which is called only when the pipeline has keys: the archive
// step reads it from the storage (readManifest), and a join reads it and
// checks it against the catalog's own digest of it (joinRead).
func (p *Pipeline) vouchMetadata(ctx context.Context, manifestKey string, cat seriesCatalog, got tenant.SHA256, read func() (manifest.Manifest, error)) error {
	var key []byte
	var m manifest.Manifest
	if p.cfg.TenantID != "" && p.cfg.Keys != nil {
		k, err := p.manifestKey.Manifest(ctx, p.store, p.cfg.Keys, p.cfg.TenantID)
		if err != nil {
			return err
		}
		if m, err = read(); err != nil {
			return err
		}
		if !ownManifest(m, manifestKey) {
			m = manifest.Manifest{}
		}
		key = k
	}
	return record.VouchMetadata(got, cat.series.SidecarSHA256, m, p.cfg.TenantID, key)
}

// ownManifest reports whether m lists only files of the series whose
// manifest is at manifestKey: a decoded manifest's files are all of one
// series (manifest.Decode), and that series' path must be the key's.
func ownManifest(m manifest.Manifest, manifestKey string) bool {
	k, err := layout.Parse(manifestKey)
	if err != nil || k.Kind != layout.Manifest {
		return false
	}
	at, err := m.Path()
	return err == nil && at == k.Path
}

// sidecarLine returns the sidecar line of the written file wr, read from
// the bytes it put, the header read, and the instance search row of the
// line (instanceRow), read from the same data set its text is written from.
func (p *Pipeline) sidecarLine(ctx context.Context, meta sidecarMeta, wr written) (sidecar.Instance, *header.Header, search.InstanceRow, error) {
	h, table, sums, err := p.readLine(ctx, wr)
	if err != nil {
		return sidecar.Instance{}, nil, search.InstanceRow{}, err
	}
	in := p.lineOf(meta, wr)
	in.TransferSyntax = h.TransferSyntaxUID
	// A deflated data set's positions count inflated bytes (PS3.5 A.5), so
	// the sidecar's check would refuse them as outside the file and the series
	// could never be made; such a file has no place for its pixels.
	if h.HasPixelData && h.TransferSyntaxUID != header.TransferSyntaxDeflated {
		in.PixelData = &sidecar.PixelData{Offset: h.PixelData.Offset, Length: h.PixelData.Length}
		in.Frames, in.FrameSHA256 = table, sums
	}
	// The library builds the data set anew each time it is asked for: the
	// line's text and its search row are read from one.
	ds, err := h.Values()
	if err != nil {
		return in, h, search.InstanceRow{}, nil
	}
	if js, err := header.DatasetJSON(ds); err == nil {
		in.Dataset = js
	}
	return in, h, instanceRow(ds), nil
}

// readLine reads what a file's sidecar line holds from the bytes it put
// (its incoming copy, or the de-identified copy made from it): its header,
// its frame table (frames.Table) and each frame's checksum
// (frames.Checksums), from the same open file, whose bytes are those
// written to the storage, so the table's offsets are places in the
// archived file and the header is what the archive holds, never an
// original a profile changed. The frames' checksums are read in one pass
// with the file's own, which must be the one the bytes were put with: a
// copy that changed since is never given checksums that are not of the
// bytes archived. A header past the bound is read as its outline
// (ReadOutline), which gives the frame table and the catalog's values; its
// line then omits the data set (DICOMJSON refuses an outline), as the line
// of any header longer than sidecar.MaxDataset does.
func (p *Pipeline) readLine(ctx context.Context, wr written) (*header.Header, [][]sidecar.Range, []string, error) {
	f, err := p.openPut(wr)
	if err != nil {
		return nil, nil, nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, nil, fault.Wrap(fault.Unavailable, err, "a recorded file cannot be looked at")
	}
	size, sum := info.Size(), wr.sum
	h, err := header.ReadOutline(f, size, p.headerLimit(ctx))
	if err != nil {
		return nil, nil, nil, fault.Wrap(fault.Internal, err, "a recorded file's header cannot be read")
	}
	table, err := frames.Table(h, f)
	if err != nil {
		return nil, nil, nil, fault.Wrap(fault.Internal, err, "a recorded file's pixel data cannot be read")
	}
	if len(table) == 0 {
		// No frames to checksum: the header read is still of the bytes
		// put only when the file's checksum is theirs.
		whole, n, err := sumAt(f, size)
		if err != nil {
			return nil, nil, nil, err
		}
		if n != wr.size || whole != sum {
			return nil, nil, nil, fault.New(fault.Internal, "a recorded file changed after it was put; its header is not written as the archive's")
		}
		return h, table, nil, nil
	}
	sums, whole, err := frames.Checksums(io.NewSectionReader(f, 0, size), table)
	if err != nil {
		return nil, nil, nil, fault.Wrap(fault.Internal, err, "a recorded file's frames cannot be read")
	}
	if whole != sum {
		return nil, nil, nil, fault.New(fault.Internal, "a recorded file changed after it was received; its frames are not checksummed")
	}
	return h, table, sums, nil
}
