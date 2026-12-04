// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package dir

import "context"

// fileLock takes no lock where flock(2) is not available: the mutex every
// store of the process shares excludes the stores of one process, and the
// directory driver is documented for one process per storage on these
// systems. A conditional write across processes there is not excluded.
func (*Store) fileLock(context.Context) (func(), error) { return func() {}, nil }
