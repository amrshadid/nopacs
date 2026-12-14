// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/fault"
)

// stagePrefix begins the name of the hidden folder a download is fetched
// into, inside the named folder. A name the assistant asks for cannot begin
// with a dot, so it never names one.
const stagePrefix = ".nopacs-download-"

// stageOut is the folder inside a stage that becomes the subfolder.
const stageOut = "out"

// randomHex is n random bytes in hex.
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never fails (Go 1.24 and later)
	return hex.EncodeToString(b)
}

// newStageName is the name of a new hidden folder for one download.
func newStageName() string { return stagePrefix + randomHex(8) }

// sweepStages removes the hidden folders of downloads that ended without
// removing theirs (the process was killed): a folder older than the longest
// a download may run is no one's. A link with the prefix is left as it is.
func sweepStages(base *os.Root, now time.Time) {
	f, err := base.Open(".")
	if err != nil {
		return
	}
	entries, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), stagePrefix) {
			continue
		}
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > mcpLongCall+time.Minute {
			_ = base.RemoveAll(e.Name())
		}
	}
}

// stage is the hidden folder one download is fetched into: made through the
// handle of the named folder, and given the subfolder's name only when the
// download is whole, so the subfolder is never seen half made.
type stage struct {
	base *os.Root
	name string
}

// newStage makes a stage in base.
func newStage(base *os.Root) (*stage, error) {
	s := &stage{base: base, name: newStageName()}
	if err := base.Mkdir(s.name, 0o700); err != nil {
		return nil, errors.New("INTERNAL: no folder for the download could be made inside the folder")
	}
	if err := s.check(); err != nil {
		s.remove()
		return nil, err
	}
	return s, nil
}

// path is the stage's path, by which the download writes into it.
func (s *stage) path() string { return filepath.Join(s.base.Name(), s.name) }

// out is the folder the download writes the set into.
func (s *stage) out() string { return filepath.Join(s.path(), stageOut) }

// selection is the file a search's frozen set is recorded in.
func (s *stage) selection() string { return filepath.Join(s.path(), "selection.json") }

// remove removes the stage and all it holds, never following a link.
func (s *stage) remove() { _ = s.base.RemoveAll(s.name) }

// check refuses a stage that its path no longer reaches: the download
// writes by path, so the folder named at start, reached through its handle,
// and the folder at its path must be one. A folder or link put in place of
// the named folder after the server started would otherwise take the files.
// Windows gives no file identity to compare without opening the file, and
// its folders under the person's profile are closed to others, so there
// only the kind is checked.
func (s *stage) check() error {
	viaHandle, err := s.base.Lstat(s.name)
	if err != nil || !viaHandle.IsDir() {
		return errors.New("INTERNAL: the folder for the download is not where it was made")
	}
	viaPath, err := os.Lstat(s.path())
	if err != nil || !viaPath.IsDir() || (runtime.GOOS != "windows" && !os.SameFile(viaHandle, viaPath)) {
		return errors.New("INTERNAL: the folder this server was started with is no longer at its path; nothing was kept: start the server again")
	}
	return nil
}

// finish counts what the stage holds, refusing anything but plain folders
// and files, and gives it the subfolder's name. It returns the files and
// bytes written.
func (s *stage) finish(name string) (files, bytes int64, err error) {
	if err := s.check(); err != nil {
		return 0, 0, err
	}
	err = fs.WalkDir(s.base.FS(), path.Join(s.name, stageOut), func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return nil
		case !d.Type().IsRegular():
			return errors.New("not a plain file")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files++
		bytes += info.Size()
		return nil
	})
	if err != nil {
		return 0, 0, errors.New("INTERNAL: the downloaded files could not be read back, or one is not a plain file; nothing was kept")
	}
	// Refused when the name was taken in the meantime. Should a folder be
	// put there between this look and the rename, a rename onto a folder
	// that holds anything fails, and one onto an empty folder or a link
	// replaces only that entry: nothing outside the folder is reached.
	if _, err := s.base.Lstat(name); err == nil {
		return 0, 0, mcpInvalid("a file or folder named %q already exists in the folder: name another", name)
	}
	if err := s.base.Rename(filepath.Join(s.name, stageOut), name); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return 0, 0, mcpInvalid("a file or folder named %q already exists in the folder: name another", name)
		}
		return 0, 0, errors.New("INTERNAL: the downloaded files could not be given the subfolder's name; nothing was kept")
	}
	return files, bytes, nil
}

// resumeHint ends the message of a download that stopped part way: the
// command line's advice, which does not hold here, as nothing is kept.
const resumeHint = "running the same download again continues"

// downloadFail words an error of the download as a tool error. The archive's
// refusals (a call's or a stream's) are worded as every tool words them; a
// call that got no answer is UNAVAILABLE; a refusal of this program's own
// keeps its kind; a failure on this computer is INTERNAL, its text on
// standard error only, as it may name a path. A refusal of the file-set's
// index or a damaged file is said in counts, never with the file or the
// instance it names. files is the size of the set, when known.
func (t *mcpTools) downloadFail(err error, stage string, files int64) error {
	var fe *fault.Error
	if errors.As(err, &fe) && strings.HasSuffix(fe.Message(), resumeHint) && errors.Unwrap(fe) != nil {
		err = errors.Unwrap(fe)
	}
	if errors.Is(err, download.ErrTooManyFrozen) {
		return tooLarge(fmt.Sprintf("the search finds more than %d files", mcpDownloadMaxFiles))
	}
	var ce *client.CallError
	switch {
	case client.Answered(err):
		return mcpRefusal(err)
	case errors.As(err, &ce), fault.KindOf(err) == fault.Unavailable:
		return t.fail(err)
	}
	msg := fault.Message(err)
	// Every path the download names is under its stage, whose name is
	// random, so this finds a path and nothing else.
	local := strings.Contains(msg, stage)
	switch kind := fault.KindOf(err); {
	case kind == fault.DataLoss:
		t.a.line("mcp: " + toolDownloadData + ": " + msg)
		return fmt.Errorf("DATA_LOSS: a file of the %d could not be fetched whole; nothing was kept. Try again; if it fails again, the person runs nopacs dataset download from the command line, which names the file", files)
	case kind == fault.Precondition:
		t.a.line("mcp: " + toolDownloadData + ": " + msg)
		return fmt.Errorf("FAILED_PRECONDITION: the %d files were fetched and checked, but a DICOMDIR could not be made of them (a file is not one the file-set's index can hold, or two files hold one instance); nothing was kept. Download with layout plain or bagit, or the person runs nopacs dataset download with --layout media, which names the file", files)
	case local:
	case kind == fault.Invalid:
		return errors.New("INVALID_ARGUMENT: " + msg)
	case kind == fault.NotFound:
		return errors.New("NOT_FOUND: " + msg)
	}
	t.a.line("mcp: " + toolDownloadData + ": " + msg)
	return errors.New("INTERNAL: the download could not be written into the folder; nothing was kept")
}
