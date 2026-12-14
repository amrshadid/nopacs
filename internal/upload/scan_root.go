// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
)

// ScanRoot scans a folder held open as root, and sub inside it ("" or "." for
// the whole), as Scan scans a folder: every file at any depth, found by the
// DICM prefix of PS3.10 7.1 and not by its name, grouped by Study Instance
// UID, every other file listed with its reason. Unlike Scan it opens nothing
// by a path string: each file is reached through root, which cannot be left
// by a "..", an absolute name or a link, and a link inside is left out as a
// skip. sub must be relative, with no ".." and no link on the way (Invalid
// otherwise). The paths of the plan are relative to root, in slash form, and the files
// stay readable while root is open.
func ScanRoot(ctx context.Context, root *os.Root, sub string, opts ScanOptions) (*Plan, error) {
	if root == nil {
		return nil, fault.New(fault.Invalid, "name a folder to upload")
	}
	dir, err := localSub(root, sub)
	if err != nil {
		return nil, err
	}
	s := newScanner(ctx, opts)
	shown := func(rel string) string { return path.Clean(filepath.ToSlash(rel)) }
	if err := s.walkRoot(root, dir, dir, shown); err != nil {
		return nil, err
	}
	return s.plan(), nil
}

// localSub checks that sub names a folder inside root: relative, local (no
// "..", no drive), and no symbolic link or non-folder on the way, each
// component looked at with Lstat through root. It returns the folder in
// slash form, "." for root itself.
func localSub(root *os.Root, sub string) (string, error) {
	if sub == "" || sub == "." {
		return ".", nil
	}
	local := filepath.FromSlash(sub)
	if filepath.IsAbs(local) || !filepath.IsLocal(local) {
		return "", fault.New(fault.Invalid, "the subfolder is inside the folder: relative, with no .. and no drive")
	}
	cur := ""
	for _, c := range strings.Split(filepath.Clean(local), string(filepath.Separator)) {
		if c == "." {
			continue
		}
		cur = filepath.Join(cur, c)
		info, err := root.Lstat(cur)
		switch {
		case err != nil:
			return "", fault.New(fault.Invalid, "no such folder inside the folder")
		case info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0:
			return "", fault.New(fault.Invalid, "the subfolder leads through a symbolic link, which is not followed")
		case !info.IsDir():
			return "", fault.New(fault.Invalid, "that is not a folder inside the folder")
		}
	}
	return filepath.ToSlash(filepath.Clean(local)), nil
}
