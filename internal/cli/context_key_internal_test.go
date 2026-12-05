// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestReadKeyFromATerminalIsNotEchoed guards the key typed at a terminal: a
// prompt is written to standard error, the read is the one that shows no
// characters (the seam stands for it), the key is in no output; a piped key
// gets no prompt.
func TestReadKeyFromATerminalIsNotEchoed(t *testing.T) {
	var stderr bytes.Buffer
	asked := false
	a := &app{env: Env{Stdin: strings.NewReader("never read"), Stderr: &stderr}}
	a.hidden = func(_ io.Reader, prompt func()) ([]byte, bool, error) {
		asked = true
		prompt()
		return []byte("k1-secret-text"), true, nil
	}
	key, err := a.readKey()
	if err != nil || key != "k1-secret-text" || !asked {
		t.Fatalf("key %q, err %v, asked %v", key, err, asked)
	}
	if !strings.Contains(stderr.String(), "Key (not shown): ") || strings.Contains(stderr.String(), "k1-secret-text") {
		t.Errorf("standard error holds %q", stderr.String())
	}

	stderr.Reset()
	piped := &app{env: Env{Stdin: strings.NewReader("k2-piped\n"), Stderr: &stderr}}
	piped.hidden = func(io.Reader, func()) ([]byte, bool, error) { return nil, false, nil }
	if key, err := piped.readKey(); err != nil || key != "k2-piped" || stderr.Len() != 0 {
		t.Errorf("a piped key: %q, %v, standard error %q", key, err, stderr.String())
	}
}

// TestReadKeyRefusesWhatAKeyIsNot guards the shape of a key read from standard
// input, the same as a key file's: at most client.MaxKeyBytes, printable
// without spaces, not empty; each message names standard input and none shows
// the key.
func TestReadKeyRefusesWhatAKeyIsNot(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"too long":     {strings.Repeat("k", 1025), "longer than a key can be (1024 bytes)"},
		"a space":      {"key with space", "holds characters a key does not have"},
		"a control":    {"key\x01x", "holds characters a key does not have"},
		"empty":        {"  \n", "standard input held no key"},
		"non-ASCII":    {"kéy", "holds characters a key does not have"},
		"at the bound": {strings.Repeat("k", 1024), ""},
	} {
		a := &app{env: Env{Stdin: strings.NewReader(c.in), Stderr: io.Discard}}
		a.hidden = func(io.Reader, func()) ([]byte, bool, error) { return nil, false, nil }
		_, err := a.readKey()
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "kkkk")):
			t.Errorf("%s: error %v, want %q", name, err, c.want)
		}
	}
}

// TestStaleStagedKeysAreSwept guards the leftovers of a run killed outright:
// a staged key file older than the age is removed at the next start, a newer
// one, a key file of a context and any other file stay.
func TestStaleStagedKeysAreSwept(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	for name, mtime := range map[string]time.Time{".key-old": old, ".key-new": time.Now(), "prod.key": old, "contexts.json": old} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	removeStaleKeys(dir, time.Now(), time.Hour)
	var left []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if strings.Join(left, " ") != ".key-new contexts.json prod.key" {
		t.Errorf("left %v, want only the old staged file gone", left)
	}
}

// TestRollbackKeepsAKeyThatWasThere guards the key file after a context could
// not be saved: one made by this run is removed, one that was there before
// (replaced by the move) is kept.
func TestRollbackKeepsAKeyThatWasThere(t *testing.T) {
	dir := t.TempDir()
	for existed, want := range map[bool]bool{false: false, true: true} {
		final := filepath.Join(dir, "k.key")
		if err := os.WriteFile(final, []byte("new\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		(&stdinKey{final: final, existed: existed}).rollback()
		if _, err := os.Stat(final); (err == nil) != want {
			t.Errorf("existed %v: the key file kept is %v, want %v", existed, err == nil, want)
		}
		_ = os.Remove(final)
	}
}
