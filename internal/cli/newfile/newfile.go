// SPDX-License-Identifier: Apache-2.0

// Package newfile writes a file a person named that must never replace one:
// an audit export or a backup, the evidence or the copy a person keeps
// outside the server. What is written goes to a temporary beside the name,
// readable by its owner alone, and is given the name only when it is whole,
// so a cut write leaves nothing at the name; a file at the name, one that
// appears while the write runs included, is never replaced.
//
// The command line and the interactive program write through this one
// package, so the two cannot drift apart in what they replace.
package newfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/secret"
)

// Absent returns a Precondition error when something is at path, a symbolic
// link included, and an Internal one when whether something is there cannot
// be told: what is written (what: "export", "backup") never replaces a
// file, nor guesses that none is there.
func Absent(path, what string) error {
	_, err := os.Lstat(path)
	switch {
	case err == nil:
		return fault.New(fault.Precondition, fmt.Sprintf("%s exists; writing the %s never replaces a file, so name another or remove it", output.Clean(path), what))
	case errors.Is(err, fs.ErrNotExist):
		return nil
	}
	return fault.Wrap(fault.Internal, err, "writing the "+what+": "+err.Error())
}

// CreatePart creates the temporary an export or a backup (what) is written
// to, beside out so it can be published by a link or a rename: a new file of
// a name no other file has (opened with O_EXCL, CREATE_NEW on Windows, so a
// symbolic link or a file put at a name it picks is never written through or
// truncated), read and written by its owner alone from its first byte (audit
// entries name who did what). The file is made by secret.CreatePrivateTemp:
// mode 0600 on Linux and macOS, and on Windows, where a mode is only the
// read-only attribute, a protected access list naming the current user
// alone, so a file written into a folder others may read does not take that
// folder's wider list. A rename keeps the list.
func CreatePart(out, what string) (*os.File, error) {
	dir, base := filepath.Split(out)
	if dir == "" {
		dir = "."
	}
	f, err := secret.CreatePrivateTemp(dir, "."+base+".*.part")
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "writing the "+what+": "+err.Error())
	}
	return f, nil
}

// Publish gives the written temporary part of an export or a backup (what)
// the name out, never replacing what is there: a hard link fails when out
// exists, at the moment it is made, so a file that appeared while it was
// written is refused, not replaced, and the temporary is removed after.
// Where a link cannot be made (Windows, or a file system without hard
// links) it renames after checking out is absent, which leaves a moment
// between the check and the rename in which a file made at out is replaced.
func Publish(part, out, what string) error {
	appeared := func() error {
		_ = os.Remove(part)
		return fault.New(fault.Precondition, fmt.Sprintf("%s appeared while the %s was written; the %s is not kept", output.Clean(out), what, what))
	}
	if runtime.GOOS != "windows" {
		err := os.Link(part, out)
		if err == nil {
			_ = os.Remove(part)
			return nil
		}
		if errors.Is(err, fs.ErrExist) {
			return appeared()
		}
	}
	if err := Absent(out, what); err != nil {
		if fault.KindOf(err) == fault.Precondition {
			return appeared()
		}
		_ = os.Remove(part)
		return err
	}
	if err := os.Rename(part, out); err != nil {
		_ = os.Remove(part)
		return fault.Wrap(fault.Internal, err, "writing the "+what+": "+err.Error())
	}
	return nil
}

// Write writes out whole with write, never replacing a file: it checks out
// is absent, writes to a temporary beside it, syncs and closes it, and gives
// it the name. On any failure only the temporary, which this function made,
// is removed.
func Write(out, what string, write func(w io.Writer) error) error {
	if err := Absent(out, what); err != nil {
		return err
	}
	file, err := CreatePart(out, what)
	if err != nil {
		return err
	}
	part := file.Name()
	defer func() {
		if file != nil {
			_ = file.Close()
		}
		if part != "" {
			_ = os.Remove(part)
		}
	}()
	if err := write(file); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return fault.Wrap(fault.Internal, err, "writing the "+what+": "+err.Error())
	}
	err, file = file.Close(), nil
	if err != nil {
		return fault.Wrap(fault.Internal, err, "writing the "+what+": "+err.Error())
	}
	if err := Publish(part, out, what); err != nil {
		return err
	}
	part = ""
	return nil
}

// WriteKey writes secret, alone on its line, to a new file out that only its
// owner can read (on Windows too): a private temporary beside out, synced,
// then given the name. Without replace a file at out is never replaced. With
// replace, a file at out is replaced only once the new one is whole, by a
// rename, so it is never left empty or cut: a key renewed into the file it
// was read from.
func WriteKey(secret, out string, replace bool) error {
	part, err := CreatePart(out, "key")
	if err != nil {
		return err
	}
	name := part.Name()
	_, err = fmt.Fprintln(part, secret)
	if err == nil {
		err = part.Sync()
	}
	if cerr := part.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(name)
		return fault.Wrap(fault.Internal, err, "writing the key to "+output.Clean(out)+": "+err.Error())
	}
	if !replace {
		return Publish(name, out, "key")
	}
	if err := os.Rename(name, out); err != nil {
		_ = os.Remove(name)
		return fault.Wrap(fault.Internal, err, "writing the key to "+output.Clean(out)+": "+err.Error())
	}
	return nil
}
