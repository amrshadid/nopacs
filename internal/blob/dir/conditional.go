// SPDX-License-Identifier: Apache-2.0

package dir

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"sync"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
)

var _ blob.Conditional = (*Store)(nil)

// casLocks holds one lock per storage directory of the process, so every store
// the process opens on a directory (Open, OpenBeside) excludes the others
// before the file lock is asked.
var casLocks sync.Map // absolute root path -> chan struct{}

// Version returns a SHA-256 of the object's bytes as its version: the bytes
// are what a conditional writer read, so a version that names them cannot be
// confused by a rename that keeps a size and a time. The object is read
// whole, which is why a conditional object is small
// (blob.MaxConditionalBytes). A key that holds nothing is blob.NoVersion.
func (s *Store) Version(ctx context.Context, key string) (blob.Version, error) {
	if err := s.begin(ctx); err != nil {
		return blob.NoVersion, err
	}
	if err := blob.CheckKey(key); err != nil {
		return blob.NoVersion, err
	}
	rc, err := s.Read(ctx, key, 0, -1)
	if fault.KindOf(err) == fault.NotFound {
		return blob.NoVersion, nil
	}
	if err != nil {
		return blob.NoVersion, err
	}
	defer func() { _ = rc.Close() }()
	b, err := blob.ReadBounded(rc)
	if err != nil {
		return blob.NoVersion, err
	}
	sum := sha256.Sum256(b)
	return blob.Version(hex.EncodeToString(sum[:])), nil
}

// PutIf writes r to key only if the object's version is still current; see
// blob.Conditional. The check and the rename happen under a lock on the
// storage's directory: a mutex shared by every store the process opens on it,
// and, on Unix, an advisory lock on a file at its root, which excludes the
// other processes of the host. A Put that does not come through PutIf is not
// excluded: a contended key is written only by PutIf. The lock is taken for
// no longer than one write, and a call whose context ends while waiting for
// it writes nothing.
func (s *Store) PutIf(ctx context.Context, key string, r io.Reader, current blob.Version) (blob.Written, error) {
	if err := s.beginWrite(ctx); err != nil {
		return blob.Written{}, err
	}
	if err := blob.CheckKey(key); err != nil {
		return blob.Written{}, err
	}
	b, err := blob.ReadBounded(r)
	if err != nil {
		return blob.Written{}, err
	}
	unlock, err := s.lockCAS(ctx)
	if err != nil {
		return blob.Written{}, err
	}
	defer unlock()
	now, err := s.Version(ctx, key)
	if err != nil {
		return blob.Written{}, err
	}
	if now != current {
		return blob.Written{}, blob.ChangedError()
	}
	return s.Put(ctx, key, bytes.NewReader(b))
}

// lockCAS takes the lock PutIf holds across its check and its rename, and
// returns its release.
func (s *Store) lockCAS(ctx context.Context) (func(), error) {
	id := s.rootPaths[len(s.rootPaths)-1]
	v, _ := casLocks.LoadOrStore(id, make(chan struct{}, 1))
	gate := v.(chan struct{})
	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return nil, fault.Wrap(fault.Unavailable, ctx.Err(), "the conditional put was canceled")
	}
	unfile, err := s.fileLock(ctx)
	if err != nil {
		<-gate
		return nil, err
	}
	return func() {
		unfile()
		<-gate
	}, nil
}
