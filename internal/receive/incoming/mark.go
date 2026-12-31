// SPDX-License-Identifier: Apache-2.0

package incoming

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
)

// asReceivedSuffix ends the name of the mark that a file of a transfer may
// be archived as received (MarkAsReceived).
const asReceivedSuffix = ".as-received"

// droppedSuffix ends the name of the mark that a file's source was told it
// is not kept (MarkDropped).
const droppedSuffix = ".dropped"

// asReceivedMark is the whole content of such a mark. Anything else, a
// mark cut short included, is no mark.
var asReceivedMark = []byte("archive as received\n")

// droppedMark is the whole content of a mark MarkDropped writes.
var droppedMark = []byte("told dropped\n")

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
	return a.mark(path, asReceivedSuffix, asReceivedMark)
}

// MarkDropped writes, beside the file at a recorded path, the mark that a
// rule was found to drop it, before a source told of each file by itself is
// answered, for a start that finds the file with no row and no record of the
// drop (MarkedDropped): only then may it be dropped still. The mark is not
// synced: a crash of the machine that undoes it leaves the file kept.
func (a *Area) MarkDropped(path string) error {
	return a.mark(path, droppedSuffix, droppedMark)
}

// mark writes a mark of the suffix and content given beside the file.
func (a *Area) mark(path, suffix string, content []byte) error {
	if _, _, err := ParsePath(path); err != nil {
		return err
	}
	// A name there that is not a regular file is not written through: a
	// link would truncate what it points at, the received file itself
	// among them.
	if info, err := a.root.Lstat(path + suffix); err == nil && !info.Mode().IsRegular() {
		return unavailable("a mark cannot be made in the incoming area", fmt.Errorf("%s is not a regular file", path+suffix))
	}
	f, err := a.root.OpenFile(path+suffix, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return unavailable("a mark cannot be made in the incoming area", err)
	}
	_, werr := f.Write(content)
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
	return a.marked(path, asReceivedSuffix, asReceivedMark)
}

// MarkedDropped reports whether the mark MarkDropped writes is beside the
// file at a recorded path, whole; any doubt answers false, and the file is
// kept.
func (a *Area) MarkedDropped(path string) bool {
	return a.marked(path, droppedSuffix, droppedMark)
}

// marked reports whether a mark of the suffix and content is beside the file.
func (a *Area) marked(path, suffix string, content []byte) bool {
	if _, _, err := ParsePath(path); err != nil {
		return false
	}
	// The name itself must be a regular file: a link is not followed to
	// whatever holds the mark's words elsewhere in the area, since only
	// mark writes one, and never as a link.
	if info, err := a.root.Lstat(path + suffix); err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := a.root.OpenFile(path+suffix, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(content)) {
		return false
	}
	got, err := io.ReadAll(io.LimitReader(f, int64(len(content))+1))
	return err == nil && bytes.Equal(got, content)
}

// RemoveMark removes a mark Scan found, one whose file is no longer there:
// a removal of the file that a crash cut off before its mark went.
func (a *Area) RemoveMark(e Entry) error {
	if _, _, err := ParsePath(e.Path); err != nil || e.State != Mark {
		return fault.New(fault.Internal, "only a mark is removed as one")
	}
	suffix := asReceivedSuffix
	if strings.HasSuffix(e.name, droppedSuffix) {
		suffix = droppedSuffix
	}
	if err := a.root.Remove(e.Path + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return unavailable("a leftover mark cannot be removed", err)
	}
	return nil
}
