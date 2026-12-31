// SPDX-License-Identifier: Apache-2.0

package incoming

import (
	"errors"
	"io/fs"

	"github.com/amrshadid/nopacs/internal/fault"
)

// StandIn gives the file at the recorded path from, under either of its
// names, the recorded name of the path to, whose own file is gone: the row
// that names to is kept by a second copy of the same bytes. It replaces
// whatever is at to, so the caller has asked that nothing is. The rename is
// one step, so a crash leaves the file at one of the two, and it is durable
// when StandIn returns. A mark beside from (MarkAsReceived) is let go:
// the row kept is to's, and the mark beside to, if any, is what was said of
// it.
func (a *Area) StandIn(from, to string) error {
	if _, _, err := ParsePath(from); err != nil {
		return err
	}
	receiver, id, err := ParsePath(to)
	if err != nil {
		return err
	}
	dir := receiver + "/" + id[:2]
	if err := a.ensureDir(receiver, "."); err != nil {
		return err
	}
	if err := a.ensureDir(dir, receiver); err != nil {
		return err
	}
	for _, name := range []string{from + landedSuffix, from} {
		err = a.root.Rename(name, to)
		if err == nil {
			// The file has moved whatever becomes of its mark: one left
			// behind has no file, and the next start removes it.
			_ = a.root.Remove(from + asReceivedSuffix)
			_ = a.root.Remove(from + droppedSuffix)
			return a.steps.syncDir(a.root, dir)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return unavailable("an incoming file cannot be renamed", err)
		}
	}
	return fault.New(fault.NotFound, "the incoming file is not there")
}
