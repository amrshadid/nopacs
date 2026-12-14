// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// openPrepared reads length bytes from offset of a member of a package served
// in another transfer syntax: its converted bytes, written once to the
// package's own place on the storage it names. They are held to the length
// and, read whole, to the SHA-256 recorded when they were written, as an
// archived instance's bytes are. The archived instance is not looked at: a
// change to it ended the package, in the change's own transaction.
func (s *packageSource) openPrepared(ctx context.Context, m tenant.PackageMember, offset, length int64) (io.ReadCloser, error) {
	store, err := s.stores.Get(ctx, s.pk.PreparedStorage)
	if err != nil {
		return nil, preparedFailure(err)
	}
	body, err := store.Read(ctx, tenant.PreparedKey(s.pk.ID, m.Ord), offset, length)
	if err != nil {
		return nil, preparedFailure(err)
	}
	rc := &checkedBody{src: s, ctx: ctx, opened: checkedread.Opened{Body: body}, want: length, prepared: true}
	if offset == 0 && length == m.Size {
		rc.sum, rc.hash = m.SHA256, sha256.New()
	}
	return rc, nil
}

// preparedFailure is the answer to a prepared member that cannot be read or
// is not the bytes that were written: its bytes are the package's own, so a
// missing or changed one is a loss of the package, not of an archived
// instance, and the platform makes a new package.
func preparedFailure(err error) error {
	switch {
	case errors.Is(err, blob.ErrNotOnline):
		return notOnline(err, "a converted instance of the package cannot be read")
	case fault.KindOf(err) == fault.NotFound:
		return fault.Wrap(fault.DataLoss, err, "a converted instance of the package is missing from its storage; make a new package")
	case checkedread.Mismatched(err):
		return fault.Wrap(fault.DataLoss, err, "a converted instance of the package does not match what was written; the bytes already sent are not to be kept")
	case isFault(err):
		return storageFailure(err, "a converted instance of the package cannot be read; resume the download shortly")
	}
	return err
}
