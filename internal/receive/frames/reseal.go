// SPDX-License-Identifier: Apache-2.0

package frames

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"hash"
	"io"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A series' manifest is sealed with the digest of its metadata file
// (record.SealManifest), so a pass that rewrites the metadata file writes
// the manifest again beside it, under the same lock and gate. First it
// reads the manifest and takes it only when it is the one the catalog names
// (beginReseal), so a manifest and metadata file put back from an older
// state of the series are not sealed again. The metadata file is read as
// it is merged, every read through a digest, and the put is cut off unless
// every read gave the same bytes and the manifest is sealed beside them
// (check): the pass never seals a file someone changed on the storage, nor
// one put back between two of its reads. Once the new file is put, it
// seals the same files beside the new file's digest and puts the manifest
// (finish), and the catalog records both digests together
// (tenant.SidecarRewrites.RecordSidecarResealed), which queues the
// replicas as any change of the series does.

// Sealer is what a pass seals a series' manifest with: the tenant's id and
// its manifest key (tenantkey.Manifest).
type Sealer struct {
	// TenantID is the tenant's id.
	TenantID string
	// Key returns the tenant's manifest key.
	Key func(ctx context.Context) ([]byte, error)
}

// errNotSealed is a series whose manifest is not sealed beside its
// metadata file as the storage holds them: the pass leaves the series as
// it is, and a rebuild leaves it out, until a correction or a reception
// writes both again from the catalog.
var errNotSealed = errors.New("the series' manifest is not sealed beside its metadata file; it is left as it is")

// resealing is a manifest checked before its series' metadata file is
// rewritten, to be sealed again beside the new one.
type resealing struct {
	s   *Sealer
	key []byte
	mk  string
	m   manifest.Manifest
	// before is the digest of the manifest's bytes as read.
	before tenant.SHA256
}

// beginReseal reads the manifest of the series at path on store and takes
// it only when its digest is catalog, the manifest digest the catalog keeps
// for the series. A nil Sealer, or a series with no manifest, reseals
// nothing (nil, nil).
func (s *Sealer) beginReseal(ctx context.Context, store blob.Store, path label.Path, catalog tenant.SHA256) (*resealing, error) {
	if s == nil || s.Key == nil {
		return nil, nil
	}
	mk, err := layout.ManifestKey(path)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "the series' labels make no key")
	}
	raw, ok, err := readAll(ctx, store, mk, int64(manifest.MaxBytes))
	if err != nil || !ok {
		return nil, err
	}
	before := tenant.SHA256(sha256.Sum256(raw))
	if before != catalog {
		return nil, errNotSealed
	}
	m, err := manifest.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errNotSealed
	}
	key, err := s.Key(ctx)
	if err != nil {
		return nil, err
	}
	return &resealing{s: s, key: key, mk: mk, m: m, before: before}, nil
}

// check answers nil when every read of the metadata file merged gave the
// same bytes and the manifest is sealed beside them; errNotSealed
// otherwise, which cuts the put off. A nil resealing checks nothing.
func (r *resealing) check(reads ...*hashedRead) error {
	if r == nil {
		return nil
	}
	var got tenant.SHA256
	for i, rd := range reads {
		sum, err := rd.sum()
		if err != nil {
			return err
		}
		if i == 0 {
			got = sum
		} else if sum != got {
			return errNotSealed
		}
	}
	return r.beside(got)
}

// beside answers nil when the manifest is sealed beside the metadata file
// of digest got, errNotSealed when it is not.
func (r *resealing) beside(got tenant.SHA256) error {
	if err := record.VerifyManifest(r.m, r.s.TenantID, r.key, got); err != nil {
		if errors.Is(err, record.ErrUnauthenticated) {
			return errNotSealed
		}
		return err
	}
	return nil
}

// hashedRead is a read of the metadata file a rewrite merges, through a
// SHA-256 of every byte it gives.
type hashedRead struct {
	r io.Reader
	h hash.Hash
}

// hashed returns r read through a SHA-256.
func hashed(r io.Reader) *hashedRead {
	h := sha256.New()
	return &hashedRead{r: io.TeeReader(r, h), h: h}
}

// Read implements io.Reader.
func (h *hashedRead) Read(p []byte) (int, error) { return h.r.Read(p) }

// sum reads what the merge left unread and answers the digest of every
// byte the read gave.
func (h *hashedRead) sum() (tenant.SHA256, error) {
	if _, err := io.Copy(io.Discard, h.r); err != nil {
		return tenant.SHA256{}, storageError(err, "the series' metadata cannot be read")
	}
	var out tenant.SHA256
	h.h.Sum(out[:0])
	return out, nil
}

// finishTimeout bounds the manifest's write after its metadata file is put.
const finishTimeout = 2 * time.Minute

// finish seals the manifest's files beside the metadata file of digest
// metadata, puts it, and answers its digest; a nil resealing writes
// nothing and answers zero. The metadata file is already on the storage, so
// a stop of the pass does not cancel this write: canceled between the two,
// the series would stay sealed beside the file it no longer holds until a
// writer seals it again, and a rebuild would leave it out.
func (r *resealing) finish(ctx context.Context, store blob.Store, metadata tenant.SHA256) (tenant.SHA256, error) {
	if r == nil {
		return tenant.SHA256{}, nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
	defer cancel()
	b, err := record.SealManifest(manifest.Manifest{Files: r.m.Files}, r.s.TenantID, r.key, metadata)
	if err != nil {
		return tenant.SHA256{}, fault.Wrap(fault.Internal, err, "the series' manifest cannot be sealed again")
	}
	if _, err := store.Put(ctx, r.mk, bytes.NewReader(b)); err != nil {
		return tenant.SHA256{}, storageError(err, "the series' manifest cannot be written")
	}
	return sha256.Sum256(b), nil
}

// was answers the digest of the manifest read, zero for a nil resealing.
func (r *resealing) was() tenant.SHA256 {
	if r == nil {
		return tenant.SHA256{}
	}
	return r.before
}

// readAll reads the object at key whole, up to limit bytes; false when
// there is none.
func readAll(ctx context.Context, store blob.Store, key string, limit int64) ([]byte, bool, error) {
	rc, err := store.Read(ctx, key, 0, -1)
	if fault.KindOf(err) == fault.NotFound {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, storageError(err, "the series' manifest cannot be read")
	}
	defer func() { _ = rc.Close() }() // Only read from.
	var buf bytes.Buffer
	n, err := buf.ReadFrom(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, false, storageError(err, "the series' manifest cannot be read")
	}
	if n > limit {
		return nil, false, errNotSealed
	}
	return buf.Bytes(), true, nil
}

// beginReseal reads the manifest of the series at path on the storage named
// storage, opened as store, to be sealed again beside the metadata file
// the rewrite puts (Sealer.beginReseal), against the manifest digest cat,
// the catalog, keeps for the series there; a series the catalog does not
// hold there with a manifest is errNotSealed, and left as it is. A pass
// given no Sealer reseals nothing.
func (r *runner) beginReseal(ctx context.Context, cat DigestCatalog, store blob.Store, storage string, path label.Path) (*resealing, error) {
	if r.cfg.Sealer == nil || cat == nil {
		return nil, nil
	}
	sc, held, err := seriesOf(ctx, cat, path, storage)
	if err != nil {
		return nil, err
	}
	if !held {
		return nil, errNotSealed
	}
	return r.cfg.Sealer.beginReseal(ctx, store, path, sc.ManifestSHA256)
}
