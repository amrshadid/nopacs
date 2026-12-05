// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestKeyOutSavesTheKey guards --out on key create and key rotate: the key is
// written alone to a private file and never printed; create refuses a file
// already there before any key is made; rotate replaces the key file it names
// with the successor, whole; --out with --json is refused before any request.
func TestKeyOutSavesTheKey(t *testing.T) {
	r := newRig(t)
	file := filepath.Join(t.TempDir(), "ci.key")
	res := r.run("key", "create", "--holder", "ci", "--out", file)
	if res.code != 0 || res.stdout != "" || !strings.Contains(res.stderr, "the key is saved in "+file) {
		t.Fatalf("create --out: %+v", res)
	}
	first := readKeyFile(t, file)
	if !strings.HasPrefix(first, "nopacs_k00000000001_") || strings.Contains(res.stderr, first) {
		t.Errorf("the saved key %q, standard error %q", first, res.stderr)
	}
	if err := testkit.CheckPrivateFile(file); err != nil {
		t.Errorf("the key file: %v", err)
	}

	before := r.fake.Requests()
	if res := r.run("key", "create", "--holder", "ci", "--out", file); res.code != 5 || r.fake.Requests() != before ||
		!strings.Contains(res.stderr, "exists") || readKeyFile(t, file) != first {
		t.Errorf("create --out over a file: %+v", res)
	}
	if res := r.run("key", "create", "--holder", "ci", "--out", file+".2", "--json"); res.code != 2 || r.fake.Requests() != before {
		t.Errorf("create --out --json: %+v", res)
	}

	res = r.run("key", "rotate", "k00000000001", "--out", file)
	if res.code != 0 || res.stdout != "" {
		t.Fatalf("rotate --out over the key file: %+v", res)
	}
	if got := readKeyFile(t, file); !strings.HasPrefix(got, "nopacs_k00000000002_") {
		t.Errorf("after rotate the file holds %q, want the successor", got)
	}
	if err := testkit.CheckPrivateFile(file); err != nil {
		t.Errorf("the rotated key file: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(file), ".*.part")); len(left) != 0 {
		t.Errorf("temporaries left: %v", left)
	}
}

// readKeyFile returns the key a file holds, without its line end.
func readKeyFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- the test's own file.
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(string(b), "\n")
}
