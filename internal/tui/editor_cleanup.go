// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/profiledoc"
)

// This file keeps a profile's text from lingering on disk when the program
// ends while the person's editor has it open. The text, which may hold the
// names of staff, is in a private file in a directory made for it, removed
// when the editor ends; a program killed in between
// would leave it, so a signal removes it, and the next start removes what an
// older, killed run left.

// editorDirPrefix is the fixed start of the name of the directory a document
// is edited in, which is how a leftover is recognized.
const editorDirPrefix = profiledoc.EditorDirPrefix

// editorLeftoverAge is how old an edit directory must be before the next
// start removes it: well past any editing session still open in another
// terminal, short enough that nothing stays for days.
const editorLeftoverAge = 6 * time.Hour

// editorCommand runs the person's editor for the terminal the program has
// released (it satisfies tea.ExecCommand). The guard against a termination is
// armed once the editor process exists and disarmed when it has ended, so it
// is live exactly while the editor runs: Bubble Tea ignores these signals
// only in its own windows of releasing and restoring the terminal. A signal
// in the window kills the editor, removes the document and ends the program;
// the terminal is already released then, so it is left as the editor's exit
// leaves it.
type editorCommand struct {
	cmd    *exec.Cmd
	remove func()
	exit   func(int)
}

// SetStdin gives the editor the terminal's input unless it has its own.
func (e *editorCommand) SetStdin(r io.Reader) {
	if e.cmd.Stdin == nil {
		e.cmd.Stdin = r
	}
}

// SetStdout gives the editor the terminal's output unless it has its own.
func (e *editorCommand) SetStdout(w io.Writer) {
	if e.cmd.Stdout == nil {
		e.cmd.Stdout = w
	}
}

// SetStderr gives the editor the terminal's error output unless it has its own.
func (e *editorCommand) SetStderr(w io.Writer) {
	if e.cmd.Stderr == nil {
		e.cmd.Stderr = w
	}
}

// Run runs the editor under the guard of profiledoc.RunEditor.
func (e *editorCommand) Run() error {
	return profiledoc.RunEditor(e.cmd, e.remove, e.exit)
}

// removeEditorLeftovers removes the directories under dir whose name starts
// with editorDirPrefix, that this user owns, and in which nothing (the
// directory or a file in it) was changed within age before now: what a run
// killed mid-edit left. On a shared temporary directory another user's are
// never touched. A symbolic link or a plain file with the prefix is not
// followed or removed. An edit left open and unsaved for longer than age in
// another terminal can lose its directory to this sweep: the age is long for
// that reason, and an editor that saves moves the file's time. It returns how
// many it removed.
func removeEditorLeftovers(dir string, now time.Time, age time.Duration) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), editorDirPrefix) || !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		path := filepath.Join(dir, e.Name())
		info, err := e.Info()
		if err != nil || !ownedByCaller(info) || now.Sub(newestChange(path, info)) <= age {
			continue
		}
		if os.RemoveAll(path) == nil {
			removed++
		}
	}
	return removed
}

// newestChange is the latest modification time of a directory and of what is
// directly in it.
func newestChange(path string, info os.FileInfo) time.Time {
	latest := info.ModTime()
	inside, err := os.ReadDir(path)
	if err != nil {
		return latest
	}
	for _, f := range inside {
		if fi, err := f.Info(); err == nil && fi.ModTime().After(latest) {
			latest = fi.ModTime()
		}
	}
	return latest
}
