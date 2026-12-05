// SPDX-License-Identifier: Apache-2.0

package checkedread

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// OwnBytes returns the range of an instance's own bytes in its object and
// their size: the whole object (length -1), or one instance's part of an
// object that holds several. What a scrub and a read both measure an
// instance's object against.
func OwnBytes(in tenant.SeriesInstance) (offset, length, size int64) {
	if in.Offset != 0 || in.Size != in.Length {
		return in.Offset, in.Length, in.Length
	}
	return 0, -1, in.Size
}

// InstanceRevision returns the revision an instance's key names, 0 for a key
// that is not one of the layout's.
func InstanceRevision(key string) int {
	k, err := layout.Parse(key)
	if err != nil || k.Kind != layout.Instance {
		return 0
	}
	return k.Rev()
}

// InstanceFinding returns the finding of the instance in, whose object is on
// the storage named storage, found damaged: the size and SHA-256 the catalog
// archived, and the revision its key names. The caller adds what was found
// (FoundSize and FoundSHA256), or makes it a finding of a missing object. A
// scrub and a read record the same finding.
func InstanceFinding(storage string, path label.Path, in tenant.SeriesInstance) tenant.ScrubFinding {
	_, _, size := OwnBytes(in)
	return tenant.ScrubFinding{Kind: tenant.FindingDamaged, Storage: storage, Key: in.Key, Path: path, SOPInstanceUID: in.SOPInstanceUID,
		Revision: InstanceRevision(in.Key), ExpectedSize: &size, ExpectedSHA256: in.ArchivedSHA256}
}

// confirmTimeout bounds the second read of a whole object that decides
// whether a read's difference is recorded, made after the request that found
// it has failed.
const confirmTimeout = 2 * time.Minute

// recordPrimaryDamage handles a read of the primary's object o that
// CopyChecked found not to be the catalog's bytes (err: ErrShort, ErrLong or
// ErrChecksum), so a repair or a replica need not wait for the next scrub.
//
// A read that ends early is not yet damage: a connection that dropped or a
// storage that stumbled ends a body as a short read, and a read the client
// cut off is not a mismatch at all. So the object is read once more, whole,
// and the difference is recorded only when that read finds it too, as a
// scrub believes a difference only when two reads find it
// (tenant.Scrubbing.RecordReadDamage).
//
// That second read runs on its own goroutine, apart from the request: the
// reader has its error at once, so a download is cut, a read's slot is
// given back and a sender's peer is answered without waiting for a whole
// object to be read again (a peer that timed out would count the damage as
// a link's failure). The goroutine opens the storage itself, since the
// request closes its own at its end. Counts bounds it (beginConfirm): one
// per object, MaxConfirms at once, none after Stop; a read found wrong
// beyond that, or with no Counts, is not confirmed, and the next scrub finds
// a real damage.
func (s *Stores) recordPrimaryDamage(o Opened, err error) {
	if o.obj.SOPInstanceUID == "" || o.obj.Path == (label.Path{}) || o.store == nil {
		return
	}
	if !errors.Is(err, ErrShort) && !errors.Is(err, ErrLong) && !errors.Is(err, ErrChecksum) {
		return
	}
	base, end, ok := s.counts.beginConfirm(s.tenantName, o.obj.Key)
	if !ok {
		return
	}
	c := confirm{opener: s.opener, tenant: s.tenantNow(), p: s.p, replicas: s.replicas, tenantName: s.tenantName, log: s.counts.Log,
		wrap: s.seams.wrap, now: s.now, obj: o.obj, storage: o.Storage}
	go func() {
		defer end()
		c.run(base)
	}()
}

// confirm is a confirming read of a primary's object a read found wrong:
// what it needs of the request's Stores, copied, since the request goes on
// and ends without it.
type confirm struct {
	opener     place.Opener
	tenant     place.Tenant
	p          tenant.Pipeline
	replicas   Replicas
	tenantName string
	log        *slog.Logger
	wrap       func(name string, s blob.Store) blob.Store
	now        func() time.Time
	obj        Object
	storage    string
}

// run reads the object again, whole, and records the difference when it
// finds it too. It is measured against the catalog's row now, not the
// reader's: an instance whose key a correction replaced, or that a scrub
// or an earlier read already marked, is left alone. The record names when
// this read began (ReadDamageRecord.Since), so a repair or a scrub that
// cleared the object's finding while it read is not undone by it. A
// confirming read that fails for any reason records nothing; a later read
// or scrub finds a real damage again. Nothing here names an object: the
// log carries the tenant and the storage.
func (c confirm) run(base context.Context) {
	ctx, cancel := context.WithTimeout(base, confirmTimeout)
	defer cancel()
	since := c.now()
	in, err := c.replicas.HeldInstance(ctx, c.obj.Path, c.obj.SOPInstanceUID)
	if err != nil {
		c.failed(ctx, err)
		return
	}
	if in.Key != c.obj.Key || in.Storage != c.storage || in.Damaged {
		return
	}
	row, err := c.p.Storage(ctx, c.storage)
	if err != nil {
		c.failed(ctx, err)
		return
	}
	st, err := c.opener.OpenForReading(ctx, c.tenant, row)
	if err != nil {
		return // the storage cannot be opened: says nothing of the bytes
	}
	if c.wrap != nil {
		st = c.wrap(c.storage, st)
	}
	defer func() { _ = st.Close() }() // Only read from; nothing to lose.
	offset, length, size := OwnBytes(in)
	got, sum, err := measure(ctx, st, in.Key, offset, length)
	if err != nil {
		return // not found, not online or not answering: says nothing of the bytes
	}
	if got == size && sum == in.ArchivedSHA256 {
		return
	}
	f := InstanceFinding(c.storage, c.obj.Path, in)
	f.FoundSize, f.FoundSHA256 = &got, sum
	_, made, err := c.replicas.RecordReadDamage(ctx, tenant.ReadDamageRecord{Finding: f, Now: c.now(), Since: since})
	if err != nil {
		c.failed(ctx, err)
		return
	}
	if made && c.log != nil {
		c.log.Error("checkedread: a read found an instance's object not what was archived; it is marked, and a repair can mend it",
			"tenant", c.tenantName, "storage", c.storage)
	}
}

// failed logs a confirm that could not ask or tell the tenant's database,
// unless the server's stop ended it.
func (c confirm) failed(ctx context.Context, err error) {
	if c.log == nil || ctx.Err() != nil {
		return
	}
	c.log.Warn("checkedread: bytes a read found wrong could not be confirmed or recorded as damage",
		"tenant", c.tenantName, "storage", c.storage, "kind", fault.KindOf(err).String())
}

// measure reads length bytes of key from offset on st, -1 for the whole
// object, and returns how many there were and their SHA-256. A failure to
// open or read is the error, as is an object not found.
func measure(ctx context.Context, st blob.Store, key string, offset, length int64) (int64, tenant.SHA256, error) {
	body, err := st.Read(ctx, key, offset, length)
	if err != nil {
		return 0, tenant.SHA256{}, err
	}
	defer func() { _ = body.Close() }() // Only read from; nothing to lose.
	h := sha256.New()
	n, err := io.Copy(h, body)
	if err != nil {
		return 0, tenant.SHA256{}, fault.Wrap(fault.Unavailable, err, "checkedread: the object could not be read to its end")
	}
	return n, tenant.SHA256(h.Sum(nil)), nil
}
