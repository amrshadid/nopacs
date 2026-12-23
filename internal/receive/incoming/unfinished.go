// SPDX-License-Identifier: Apache-2.0

package incoming

import (
	"errors"
	"io/fs"
	"os"
	"path"

	"github.com/amrshadid/nopacs/internal/fault"
)

// OpenUnfinished opens a file Scan found being written (Temp), for a start
// that holds it rather than removing it: where a power loss can undo the
// rename made before its sender was answered, the file may be owed.
func (a *Area) OpenUnfinished(e Entry) (*os.File, int64, error) {
	if _, _, err := ParsePath(e.Path); err != nil || e.State != Temp {
		return nil, 0, fault.New(fault.Internal, "only a file being written is opened as one")
	}
	f, err := a.root.OpenFile(e.Path+tempSuffix, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, 0, unavailable("a file being written cannot be opened", err)
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, 0, fault.New(fault.Internal, "a file being written is not a regular file")
	}
	return f, info.Size(), nil
}

// RecordUnfinished gives a file found being written its recorded name, once
// a row names it (a quarantine record written for it, or a received row a
// power loss outlived while undoing the file's renames), and syncs its
// directory: the row names the file at that path, and a start that finds
// it there with its row leaves it alone. A crash before the rename leaves the file under
// its first name, which the next start holds again under the same record. A
// name already at the recorded path is never replaced.
func (a *Area) RecordUnfinished(e Entry) error {
	if _, _, err := ParsePath(e.Path); err != nil || e.State != Temp {
		return fault.New(fault.Internal, "only a file being written is recorded as one")
	}
	if _, err := a.root.Lstat(e.Path); err == nil {
		return fault.New(fault.Internal, "the recorded name of a file being written is taken")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return unavailable("an incoming file cannot be looked at", err)
	}
	if err := a.steps.rename(a.root, e.Path+tempSuffix, e.Path); err != nil {
		return unavailable("a file being written cannot be named", err)
	}
	if err := a.steps.syncDir(a.root, path.Dir(e.Path)); err != nil {
		return unavailable("the incoming directory cannot be synced", err)
	}
	return nil
}

// Divert gives a file found being written another id in the same receiver,
// still under its first name, and returns it. The file keeps no row's path:
// it is held under a name no received row names, when its bytes are not
// the ones that row recorded. A crash after the rename leaves a file being
// written with no row, which a start finds as any other.
func (a *Area) Divert(e Entry) (Entry, error) {
	if _, _, err := ParsePath(e.Path); err != nil || e.State != Temp {
		return Entry{}, fault.New(fault.Internal, "only a file being written is diverted")
	}
	id := NewID()
	dir := e.Receiver + "/" + id[:2]
	if err := a.ensureDir(dir, e.Receiver); err != nil {
		return Entry{}, err
	}
	moved := Entry{Receiver: e.Receiver, ID: id, Path: dir + "/" + id, State: Temp, Size: e.Size, name: id + tempSuffix}
	if err := a.steps.rename(a.root, e.Path+tempSuffix, moved.Path+tempSuffix); err != nil {
		return Entry{}, unavailable("a file being written cannot be given another name", err)
	}
	if err := a.steps.syncDir(a.root, dir); err != nil {
		return Entry{}, unavailable("the incoming directory cannot be synced", err)
	}
	return moved, nil
}
