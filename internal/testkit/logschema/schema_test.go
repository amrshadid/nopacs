// SPDX-License-Identifier: Apache-2.0

package logschema_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/amrshadid/nopacs/internal/obs"
	"github.com/amrshadid/nopacs/internal/testkit/logschema"
)

// repoRoot is the module's root, two folders above internal/testkit.
const repoRoot = "../../.."

var (
	scanOnce  sync.Once
	scanCalls []logschema.Call
	scanErr   error
)

// scanTree scans the repository once for every test of the package.
func scanTree(t *testing.T) []logschema.Call {
	t.Helper()
	scanOnce.Do(func() { scanCalls, scanErr = logschema.Scan(repoRoot) })
	if scanErr != nil {
		t.Fatal(scanErr)
	}
	return scanCalls
}

// TestEveryLogCallHoldsTheSchema guards the server's log as a contract: every
// call in the tree that writes a line has a constant message (so the event can
// be searched for by its text), only keys the registry in internal/obs names
// (so each has a written meaning and kind), and a key for every value. A line
// that breaks one of these fails here, naming its file and line.
func TestEveryLogCallHoldsTheSchema(t *testing.T) {
	t.Parallel()
	calls := scanTree(t)
	lines := 0
	for _, c := range calls {
		if !c.With {
			lines++
		}
		for _, p := range c.Problems {
			t.Errorf("%s:%d: %s", c.File, c.Line, p)
		}
		for _, k := range c.Keys {
			if _, ok := obs.LookupField(k); !ok {
				t.Errorf("%s:%d: the key %q is not in the registry of log fields (internal/obs/fields.go); add it with its kind and meaning, or use the key that already means this", c.File, c.Line, k)
			}
		}
	}
	// A scan that found almost nothing would pass every rule above.
	if lines < 400 {
		t.Fatalf("the scan found %d log calls, far fewer than the tree has: it is not reading the tree", lines)
	}
}

// TestEveryRegisteredFieldIsUsed guards the registry against keys nothing
// writes any more, which would keep a meaning in the reference for a field a
// reader can never see.
func TestEveryRegisteredFieldIsUsed(t *testing.T) {
	t.Parallel()
	used := map[string]bool{}
	for _, c := range scanTree(t) {
		for _, k := range c.Keys {
			used[k] = true
		}
	}
	for _, e := range obs.OwnEvents() {
		for _, k := range e.Keys {
			used[k] = true
		}
	}
	for _, f := range obs.Fields() {
		if !used[f.Key] {
			t.Errorf("the key %q is in the registry but no log call carries it; remove it", f.Key)
		}
	}
}

// TestTheScanRefusesWhatBreaksTheSchema writes a small module whose log calls
// break each rule and shows the scan reports every one with its line, so the
// test of the real tree cannot pass because the scan stopped seeing a form.
func TestTheScanRefusesWhatBreaksTheSchema(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.test/m\n\ngo 1.26\n")
	write("internal/x/x.go", `package x

import (
	"log/slog"
)

func f(log *slog.Logger, what, key string, attrs []slog.Attr) {
	log.Info("fine", "tenant", what)
	log.Info("built "+what, "tenant", what)
	log.Warn("odd list", "tenant")
	log.Error("variable key", key, what)
	log.LogAttrs(nil, slog.LevelInfo, "attrs", slog.String("kept", what), slog.Group("g", slog.Int("inner", 1)))
	log.With("with_key", 1).Debug("after with")
	log.Info("not a call of slog", "a", 1, attrs[0])
	log.LogAttrs(nil, slog.LevelInfo, "spread", attrs...)
	slog.Info("package function", "pkg_key", 1)
}
`)
	calls, err := logschema.Scan(dir)
	if err != nil {
		t.Fatal(err)
	}
	type want struct {
		line    int
		message string
		keys    []string
		problem string
		level   string
		with    bool
	}
	wants := []want{
		{8, "fine", []string{"tenant"}, "", "INFO", false},
		{9, "", []string{"tenant"}, "the message is not a constant string", "INFO", false},
		{10, "odd list", []string{"tenant"}, "has no value", "WARN", false},
		{11, "variable key", []string{}, "is not a constant string", "ERROR", false},
		{12, "attrs", []string{"kept", "g", "inner"}, "", "INFO", false},
		{13, "after with", nil, "", "DEBUG", false},
		{13, "", []string{"with_key"}, "", "", true},
		{14, "not a call of slog", []string{"a"}, "key cannot be read", "INFO", false},
		{15, "spread", nil, "given to the function", "INFO", false},
		{16, "package function", []string{"pkg_key"}, "", "INFO", false},
	}
	if len(calls) != len(wants) {
		t.Fatalf("the scan found %d calls, want %d: %+v", len(calls), len(wants), calls)
	}
	for i, w := range wants {
		c := calls[i]
		if c.File != "internal/x/x.go" || c.Line != w.line || c.Message != w.message || c.Level != w.level || c.With != w.with {
			t.Errorf("call %d = %s:%d %q %s with=%v, want line %d %q %s with=%v", i, c.File, c.Line, c.Message, c.Level, c.With, w.line, w.message, w.level, w.with)
		}
		if len(w.keys) > 0 && !slices.Equal(c.Keys, w.keys) || len(w.keys) == 0 && len(c.Keys) != 0 {
			t.Errorf("call at line %d has keys %v, want %v", w.line, c.Keys, w.keys)
		}
		got := strings.Join(c.Problems, "; ")
		if (w.problem == "") != (got == "") || !strings.Contains(got, w.problem) {
			t.Errorf("call at line %d has problems %q, want one with %q", w.line, got, w.problem)
		}
	}
}
