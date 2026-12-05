// SPDX-License-Identifier: Apache-2.0

package blob

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/amrshadid/nopacs/internal/fault"
)

// Version names the state of one object at one moment: an opaque token a
// store gives for what it holds at a key, which differs for different
// bytes. A store may give the same token for two objects of the same bytes.
// NoVersion names a key that holds nothing.
type Version string

// NoVersion is the version of a key that holds no object. As the condition of
// PutIf it means "only if nothing is there".
const NoVersion Version = ""

// MaxConditionalBytes is the largest object a conditional write takes: the
// objects it is for are small records that processes contend for (an owner
// record), read whole and rewritten whole. A larger one is Invalid.
const MaxConditionalBytes = 1 << 20

// ErrVersionChanged is in the chain of the Precondition error PutIf returns
// when the object is no longer the version the write was made against: another
// writer got there first, and nothing was written.
var ErrVersionChanged = errors.New("the object is not the version the write was made against")

// ErrConditionalUnsupported is in the chain of the Unavailable error a store
// returns for a conditional write when the storage behind it does not enforce
// the condition (an S3 server that ignores If-Match and If-None-Match): a
// write that could not be held to its condition is never made.
var ErrConditionalUnsupported = errors.New("the storage does not enforce conditional writes")

// Conditional is a Store that can write an object only if it is still the
// version the writer read: a compare-and-swap, so two writers that read the
// same record cannot both replace it. Every driver of the archive has it; a
// wrapper that hides the driver's methods does not, and a caller then asks
// for the driver's own store.
//
// The condition holds against other PutIf calls on the key, from any process
// that reaches the storage (an S3 server enforces it; a directory enforces it
// among the processes of one host). A plain Put to the key is not held to
// it: a key that is contended is written only by PutIf.
type Conditional interface {
	Store
	// Version returns the version of the object at key, or NoVersion, with a
	// nil error, when the key holds nothing. Read the version before the
	// bytes it is to guard (ReadVersioned): an object replaced between the
	// two is then a version that is already out of date, which the write
	// refuses, and never bytes newer than their version.
	Version(ctx context.Context, key string) (Version, error)
	// PutIf writes everything r yields to key, as Put does, only if the
	// object's version is current now (NoVersion: only if the key holds
	// nothing). When it is not, PutIf returns a Precondition error with
	// ErrVersionChanged in its chain and writes nothing. At most
	// MaxConditionalBytes are taken; more is Invalid, having written
	// nothing.
	PutIf(ctx context.Context, key string, r io.Reader, current Version) (Written, error)
}

// ReadVersioned reads the whole object at key from st with the version it was
// read at, for a PutIf to guard: the version is taken before the bytes, and a
// key that holds nothing answers nil bytes and NoVersion. A store that is not
// Conditional is refused as Invalid; an object over MaxConditionalBytes is
// Invalid too.
func ReadVersioned(ctx context.Context, st Store, key string) ([]byte, Version, error) {
	c, ok := st.(Conditional)
	if !ok {
		return nil, NoVersion, fault.New(fault.Invalid, "the storage cannot write conditionally")
	}
	// An object replaced or removed between the version and the read is read
	// again: its new version is the one that guards its new bytes.
	for range 4 {
		v, err := c.Version(ctx, key)
		if err != nil {
			return nil, NoVersion, err
		}
		if v == NoVersion {
			return nil, NoVersion, nil
		}
		rc, err := c.Read(ctx, key, 0, -1)
		if fault.KindOf(err) == fault.NotFound {
			continue
		}
		if err != nil {
			return nil, NoVersion, err
		}
		b, err := ReadBounded(rc)
		_ = rc.Close()
		if err != nil {
			return nil, NoVersion, err
		}
		return b, v, nil
	}
	return nil, NoVersion, fault.New(fault.Unavailable, "the object kept changing while it was read")
}

// ReadBounded reads r to its end, which must come within MaxConditionalBytes;
// a longer stream is Invalid. A driver's PutIf reads its input with it, so
// every driver refuses the same size.
func ReadBounded(r io.Reader) ([]byte, error) {
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(r, MaxConditionalBytes+1))
	if err != nil {
		return nil, fmt.Errorf("storage put: reading the object: %w", err)
	}
	if n > MaxConditionalBytes {
		return nil, fault.New(fault.Invalid, "a conditional write takes at most 1 MiB")
	}
	return buf.Bytes(), nil
}

// ChangedError returns the error of a PutIf whose condition no longer holds.
func ChangedError() error {
	return fault.Wrap(fault.Precondition, ErrVersionChanged, "another writer changed the object since it was read; nothing was written")
}
