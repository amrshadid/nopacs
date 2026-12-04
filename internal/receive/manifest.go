// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// eachSeriesInstance calls fn for each instance the catalog holds in the series
// of the series, whichever reception confirmed it, a page at a time
// (tenant.SeriesContents).
func (p *Pipeline) eachSeriesInstance(ctx context.Context, seriesUID string, fn func(tenant.SeriesInstance) error) error {
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		ins, next, err := p.store.SeriesInstances(ctx, seriesUID, page)
		if err != nil {
			return err
		}
		for _, in := range ins {
			if err := fn(in); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		page.Cursor = next
	}
}

// manifestFile is a catalog instance as a manifest lists it: the checksum
// is that of what was written and read back.
func manifestFile(in tenant.SeriesInstance) manifest.File {
	return manifest.File{Key: in.Key, Offset: in.Offset, Length: in.Length, Size: in.Size, SHA256: in.ArchivedSHA256.String(), SOPInstanceUID: in.SOPInstanceUID}
}

// seriesManifest returns the manifest of the series of the Series Instance UID as it is to
// be written now: every instance the catalog holds in the series, whichever
// reception confirmed it, with this reception's files added. It is made
// from the catalog, never from what is on the storage, so a manifest a
// crash or another process left short is made whole by the next one
// written, and an entry a failed reception left behind is not carried on:
// the catalog lists only what was confirmed. A UID this reception writes is
// claimed by it, so the catalog holds none under it; its file is listed
// once.
func (p *Pipeline) seriesManifest(ctx context.Context, seriesUID string, files []manifest.File) (manifest.Manifest, error) {
	ours := make(map[string]bool, len(files))
	for _, f := range files {
		ours[f.SOPInstanceUID] = true
	}
	var held []manifest.File
	if err := p.eachSeriesInstance(ctx, seriesUID, func(in tenant.SeriesInstance) error {
		if !ours[in.SOPInstanceUID] {
			held = append(held, manifestFile(in))
		}
		return nil
	}); err != nil {
		return manifest.Manifest{}, err
	}
	m, _, err := manifest.Merge(manifest.Manifest{Files: held}, files)
	return m, err
}

// seriesListed checks that every instance the catalog holds in the series of
// the series, confirmed by this reception or by another, is in the series'
// manifest with its key, place, size and checksum: an instance missing
// from a manifest is unreachable to a reader of the storage alone, whoever
// archived it.
// It returns the catalog's instances of the series by UID, which the
// verification reads again (manifestHeld, and each file confirmed).
func (p *Pipeline) seriesListed(ctx context.Context, seriesUID string, listed map[string]manifest.File) (map[string]tenant.SeriesInstance, error) {
	held := make(map[string]tenant.SeriesInstance, len(listed))
	err := p.eachSeriesInstance(ctx, seriesUID, func(in tenant.SeriesInstance) error {
		if e, ok := listed[in.SOPInstanceUID]; !ok || e != manifestFile(in) {
			return notWhole("the series' manifest does not list an instance the catalog holds in the series")
		}
		held[in.SOPInstanceUID] = in
		return nil
	})
	return held, err
}

// encodeManifest returns the bytes of a series' manifest as the archive
// step writes it: sealed for the tenant under its manifest key, read once
// from its database with the installation keys (Config.TenantID,
// Config.Keys, tenantkey.Manifest), so a rebuild from the storages alone,
// here or on an installation the tenant moves to, takes it as the
// archive's, with metadata, the digest of the series' metadata file written
// just before it; unsealed when the pipeline was given no keys.
func (p *Pipeline) encodeManifest(ctx context.Context, m manifest.Manifest, metadata tenant.SHA256) ([]byte, error) {
	if p.cfg.TenantID == "" || p.cfg.Keys == nil {
		return manifest.Encode(m)
	}
	key, err := p.manifestKey.Manifest(ctx, p.store, p.cfg.Keys, p.cfg.TenantID)
	if err != nil {
		return nil, err
	}
	return record.SealManifest(m, p.cfg.TenantID, key, metadata)
}
