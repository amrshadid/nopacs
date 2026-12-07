// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	xterm "github.com/charmbracelet/x/term"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/contexts"
	"github.com/amrshadid/nopacs/internal/cli/profiledoc"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/secret"
)

// stagedKeyPrefix starts the name of the file a key read from standard input
// waits in until the server has accepted it.
const stagedKeyPrefix = ".key-"

// staleKeyAge is how old a staged key file must be before the next run removes
// it: a run killed outright (SIGKILL) cannot clean up after itself.
const staleKeyAge = time.Hour

// stdinKeyPath is where "context add --key-stdin" keeps the key of context
// name: NAME.key in the directory of the contexts file, which is kept private
// to the person (a name holds no separator, contexts.ValidName).
func stdinKeyPath(loc contexts.Location, name string) string {
	return filepath.Join(filepath.Dir(loc.Path), name+".key")
}

// readHidden reads a line from r with the characters not shown, when r is a
// terminal; ok is false when it is not, and nothing was read.
func readHidden(r io.Reader, prompt func()) (b []byte, ok bool, err error) {
	f, isFile := r.(*os.File)
	if !isFile || !xterm.IsTerminal(f.Fd()) {
		return nil, false, nil
	}
	prompt()
	b, err = xterm.ReadPassword(f.Fd())
	return b, true, err
}

// readKey reads the key from standard input: with the characters not shown
// after a prompt when it is a terminal, to its end otherwise. The key is
// returned whole and checked here, as a key file is when it is read, so a
// message names standard input and never shows the key. The terminal is told
// apart by the real input, never by a test's say-so (app.hidden is the seam).
func (a *app) readKey() (string, error) {
	if a.env.Stdin == nil {
		return "", fault.New(fault.Invalid, "--key-stdin has no standard input to read")
	}
	hidden := a.hidden
	if hidden == nil {
		hidden = readHidden
	}
	b, shown, err := hidden(a.env.Stdin, func() { _, _ = fmt.Fprint(a.env.Stderr, "Key (not shown): ") })
	if shown {
		_, _ = fmt.Fprintln(a.env.Stderr)
	}
	if err == nil && !shown {
		// Not a terminal: the key was piped, and no prompt belongs there.
		b, err = io.ReadAll(io.LimitReader(a.env.Stdin, client.MaxKeyBytes+1))
	}
	if err != nil {
		return "", fault.Wrap(fault.Invalid, err, "cannot read the key from standard input")
	}
	if len(b) > client.MaxKeyBytes {
		return "", fault.New(fault.Invalid, "the key on standard input is longer than a key can be ("+strconv.Itoa(client.MaxKeyBytes)+" bytes)")
	}
	text, err := secret.DecodeText(b)
	if err != nil {
		return "", fault.Wrap(fault.Invalid, err, "the key on standard input is in UTF-16 but ends in half a character")
	}
	key := strings.TrimSpace(text)
	if key == "" {
		return "", fault.New(fault.Invalid, "standard input held no key")
	}
	for i := range len(key) {
		if key[i] <= ' ' || key[i] > '~' {
			return "", fault.New(fault.Invalid, "the key on standard input holds characters a key does not have")
		}
	}
	return key, nil
}

// stdinKey is a key read from standard input on its way to NAME.key: written
// first to a file of its own beside it that only the person can open, moved
// into place once the server accepted the key, and taken away when the run
// ends any other way, by a signal included.
type stdinKey struct {
	final   string
	existed bool
	guard   *profiledoc.Guard

	mu     sync.Mutex
	staged string
}

// beginStdinKey reads the key and stages it beside final. A file already at
// final is refused unless replace is set, so a key file the person made is
// not overwritten unasked. Staged files an earlier run left (killed outright)
// are swept first. SIGTERM and SIGHUP remove the staged file and end the run
// until close.
func (a *app) beginStdinKey(final string, replace bool) (*stdinKey, error) {
	existed, err := checkKeyFileFree(final, replace)
	if err != nil {
		return nil, err
	}
	key, err := a.readKey()
	if err != nil {
		return nil, err
	}
	return a.stageKey(final, existed, key)
}

// checkKeyFileFree sweeps the staged files an earlier run left beside final
// and refuses a file already at final unless replace is set; existed says
// whether one is there.
func checkKeyFileFree(final string, replace bool) (existed bool, err error) {
	removeStaleKeys(filepath.Dir(final), time.Now(), staleKeyAge)
	_, statErr := os.Lstat(final)
	existed = statErr == nil
	if existed && !replace {
		return true, fault.New(fault.Conflict, "the file "+final+" exists; remove it, or give --replace to replace the key in it")
	}
	return existed, nil
}

// beginKey stages a key already in hand, as beginStdinKey does one read from
// standard input: "key request" makes its own key and keeps it in the file a
// context names by this one writer.
func (a *app) beginKey(final string, replace bool, key string) (*stdinKey, error) {
	existed, err := checkKeyFileFree(final, replace)
	if err != nil {
		return nil, err
	}
	return a.stageKey(final, existed, key)
}

// stageKey writes key beside final in a file only the person can open and
// arms the guard that removes it on a signal.
func (a *app) stageKey(final string, existed bool, key string) (*stdinKey, error) {
	dir := filepath.Dir(final)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot make the directory "+dir+" for the key: "+err.Error())
	}
	k := &stdinKey{final: final, existed: existed}
	exit := a.exit
	if exit == nil {
		exit = os.Exit
	}
	// Armed before the file exists, so a signal never finds it unguarded.
	k.guard = profiledoc.NewGuard(k.removeStaged, exit)
	f, err := secret.CreatePrivateTemp(dir, stagedKeyPrefix+"*")
	if err != nil {
		k.guard.Stop()
		return nil, fault.Wrap(fault.Invalid, err, "cannot write the key in "+dir+": "+err.Error())
	}
	k.mu.Lock()
	k.staged = f.Name()
	k.mu.Unlock()
	_, werr := f.WriteString(key + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		k.close()
		return nil, fault.Wrap(fault.Invalid, werr, "cannot write the key in "+dir)
	}
	return k, nil
}

// path is the staged file the server's answer is awaited with.
func (k *stdinKey) path() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.staged
}

// removeStaged takes the staged file away, if it is still there.
func (k *stdinKey) removeStaged() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.staged != "" {
		_ = os.Remove(k.staged)
		k.staged = ""
	}
}

// commit moves the staged key into place.
func (k *stdinKey) commit() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := os.Rename(k.staged, k.final); err != nil {
		return fault.Wrap(fault.Invalid, err, "cannot keep the key in "+k.final+": "+err.Error())
	}
	k.staged = ""
	return nil
}

// rollback takes the key file away again after a context that holds it could
// not be saved, unless a key was there before, which the move replaced.
func (k *stdinKey) rollback() {
	if !k.existed {
		_ = os.Remove(k.final)
	}
}

// close removes what is left of the staged file and disarms the guard.
func (k *stdinKey) close() {
	k.removeStaged()
	k.guard.Stop()
}

// removeStaleKeys removes, from dir, the staged key files this user owns that
// nothing has changed within age before now: what a run killed outright left.
func removeStaleKeys(dir string, now time.Time, age time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), stagedKeyPrefix) || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil || !ownedByCaller(info) || now.Sub(info.ModTime()) <= age {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
}
