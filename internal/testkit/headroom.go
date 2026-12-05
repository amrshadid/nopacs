// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
)

// Headroom is the free space a Go test's server keeps on its incoming
// area and storages. The built-in reserve (10% of a disk, or 10 GiB) is
// measured on the host disk, so a test run on a nearly full disk would see
// its own files refused for a reason that has nothing to do with the code
// under test; the proofs and checks set the same small reserve on their
// installation.
const Headroom = "1%,1GiB"

// Installation is the installation's settings as a test's server reads
// them: everything at its built-in default but storage.reserve, which is
// Headroom, so the host disk's free space never decides a test. A name it
// does not hold answers not found, as the master does for a setting never
// set.
type Installation struct{}

// Setting answers storage.reserve with Headroom and every other name with
// a not-found fault.
func (Installation) Setting(_ context.Context, name string) (string, error) {
	if name == "storage.reserve" {
		return Headroom, nil
	}
	return "", fault.New(fault.NotFound, "not set")
}
