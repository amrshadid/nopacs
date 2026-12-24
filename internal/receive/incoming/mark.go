// SPDX-License-Identifier: Apache-2.0

package incoming

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/amrshadid/nopacs/internal/fault"
)

// asReceivedSuffix ends the name of the mark that a file of a transfer may
// be archived as received (MarkAsReceived).
const asReceivedSuffix = ".as-received"

// asReceivedMark is the whole content of such a mark. Anything else, a
// mark cut short included, is no mark.
var asReceivedMark = []byte("archive as received\n")

// MarkAsReceived writes, beside the file at a recorded path, the mark that
// its source did not require it de-identified, for a start that finds the
// file with no row (MarkedAsReceived): the row that says so may be lost
// with the commits of a database put back to an earlier time, and nothing
// else on the disk says it. The mark is not synced: a crash of the machine
// that undoes it leaves the file without it, judged as one that must be
// de-identified, the side that archives nothing wrongly; and a database is
// put back long after the mark was written back by the system. A mark
// already there is written again.
func (a *Area) MarkAsReceived(path string) error {
	if _, _, err := ParsePath(path); err != nil {
		return err
	}
	// A name there that is not a regular file is not written through: a
	// link would truncate what it points at, the received file itself
	// among them.
	if info, err := a.root.Lstat(path + asReceivedSuffix); err == nil && !info.Mode().IsRegular() {
		return unavailable("a mark cannot be made in the incoming area", fmt.Errorf("%s is not a regular file", path+asReceivedSuffix))
	}
	f, err := a.root.OpenFile(path+asReceivedSuffix, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return unavailable("a mark cannot be made in the incoming area", err)
	}
	_, werr := f.Write(asReceivedMark)
	if err := errors.Join(werr, f.Close()); err != nil {
		return unavailable("a mark cannot be written in the incoming area", err)
	}
	return nil
}

// MarkedAsReceived reports whether the mark MarkAsReceived writes is beside
// the file at a recorded path, whole. Any doubt answers false: no mark, a
// mark that is not a regular file, one whose content is not exactly the
// mark, and one that cannot be read, so a file is never taken for one that
// may be archived as received on a word the disk does not give clearly.
func (a *Area) MarkedAsReceived(path string) bool {
	if _, _, err := ParsePath(path); err != nil {
		return false
	}
	// The name itself must be a regular file: a link is not followed to
	// whatever holds the mark's words elsewhere in the area, since only
	// MarkAsReceived writes a mark, and never as a link.
	if info, err := a.root.Lstat(path + asReceivedSuffix); err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := a.root.OpenFile(path+asReceivedSuffix, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(asReceivedMark)) {
		return false
	}
	got, err := io.ReadAll(io.LimitReader(f, int64(len(asReceivedMark))+1))
	return err == nil && bytes.Equal(got, asReceivedMark)
}

// RemoveMark removes a mark Scan found, one whose file is no longer there:
// a removal of the file that a crash cut off before its mark went.
func (a *Area) RemoveMark(e Entry) error {
	if _, _, err := ParsePath(e.Path); err != nil || e.State != Mark {
		return fault.New(fault.Internal, "only a mark is removed as one")
	}
	if err := a.root.Remove(e.Path + asReceivedSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return unavailable("a leftover mark cannot be removed", err)
	}
	return nil
}
