// SPDX-License-Identifier: Apache-2.0

package header

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/naming"
)

// goldenKey is the naming key the golden labels were made under: 32 bytes,
// a test's own.
var goldenKey = []byte("golden-naming-key-0123456789abcd")

// goldenLine is what the default rule makes of one file: its three labels,
// or the level and fault that hold it, or why its header cannot be read.
func goldenLine(t *testing.T, path string, h naming.Hasher) string {
	t.Helper()
	f, err := os.Open(path) // #nosec G304 -- a test's own corpus files.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	hd, err := ReadOutline(f, info.Size(), MaxHeader)
	if err != nil {
		return "unreadable"
	}
	p, err := naming.Default().Labels(hd, h)
	var ne *naming.Error
	switch {
	case errors.As(err, &ne):
		return "held " + ne.Level + " " + ne.Attribute + " " + ne.Fault.String()
	case err != nil:
		t.Fatal(err)
	}
	return p.Patient + " " + p.Study + " " + p.Series
}

// TestDefaultRuleLabelsAreUnchanged guards that the default naming rule
// gives every public corpus file the labels it gave before naming rules
// had extractors, filters and counters, byte for byte: the receive
// package's own files always, and the pydicom corpus's when
// NOPACS_PYDICOM_CORPUS names it. A label is a storage key and a name
// people wrote down, so a change of the default would put a known
// patient's next study under a new patient. The golden file was made by
// the rule as it was, under goldenKey.
func TestDefaultRuleLabelsAreUnchanged(t *testing.T) {
	h, err := naming.NewHasher(goldenKey)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	gf, err := os.Open(filepath.Join("testdata", "naming-default.golden"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gf.Close() }()
	sc := bufio.NewScanner(gf)
	for sc.Scan() {
		name, line, ok := strings.Cut(sc.Text(), "\t")
		if ok && !strings.HasPrefix(name, "#") {
			want[name] = line
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	dirs := map[string]string{"receive": filepath.Join("..", "testdata")}
	if d := os.Getenv("NOPACS_PYDICOM_CORPUS"); d != "" {
		dirs["pydicom"] = d
	}
	checked := 0
	for prefix, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, en := range entries {
			if en.IsDir() || slices.Contains([]string{".md", ".txt", ".py", ".json", ".gz", ".bz2", ".zip"}, filepath.Ext(en.Name())) {
				continue
			}
			name := prefix + "/" + en.Name()
			w, ok := want[name]
			if !ok {
				t.Errorf("%s has no golden line", name)
				continue
			}
			if got := goldenLine(t, filepath.Join(dir, en.Name()), h); got != w {
				t.Errorf("%s: got %q, want %q", name, got, w)
			}
			checked++
		}
	}
	if checked < 20 {
		t.Fatalf("only %d files checked", checked)
	}
	t.Logf("%d files give the labels they gave", checked)
}
