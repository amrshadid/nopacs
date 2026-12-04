// SPDX-License-Identifier: Apache-2.0

//go:build unix

package dir

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
)

// lockName is the file at the root that PutIf takes a lock on. It begins with
// blob.ReservedPrefix, so no key can name it and no listing shows it, and it
// is not in the temporary directory, whose files Open removes: a lock file
// removed by another store's Open would let two writers hold "the" lock on
// different files.
const lockName = blob.ReservedPrefix + "cas.lock"

// casPoll is how long a wait for the file lock sleeps between tries; the lock
// is held for one write, so a wait is short.
const casPoll = 2 * time.Millisecond

// fileLock takes an exclusive advisory lock (flock(2)) on the lock file at
// the root, so another process of this host that opened the same directory
// waits for a conditional write in progress. The wait gives up when ctx ends.
// The returned release closes the file, which drops the lock, and so does the
// end of a process that dies holding it.
func (s *Store) fileLock(ctx context.Context) (func(), error) {
	f, err := s.root.OpenFile(lockName, os.O_RDWR|os.O_CREATE, fileMode)
	if err != nil {
		return nil, s.wrap(fault.Unavailable, err, "the storage could not open its lock file")
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) // #nosec G115 -- a descriptor number fits an int.
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, s.wrap(fault.Unavailable, err, "the storage could not take its lock")
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, fault.Wrap(fault.Unavailable, ctx.Err(), "the conditional put was canceled")
		case <-time.After(casPoll):
		}
	}
}
