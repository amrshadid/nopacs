// SPDX-License-Identifier: Apache-2.0

package obs

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// lineOf returns a log line of exactly n bytes, newline included, naming i.
func lineOf(i, n int) item {
	s := fmt.Sprintf("line %04d ", i)
	return item{time: time.Now(), line: []byte(s + strings.Repeat("x", n-len(s)-1) + "\n")}
}

// TestRotationAtTheBoundKeepsModeAndCount guards the file destination's
// bounds: the file rotates before it passes the size, only the newest Keep
// rotated files remain, every file is owner-only, and no line is lost or
// split between files.
func TestRotationAtTheBoundKeepsModeAndCount(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	path := filepath.Join(dir, "server.log")
	r, err := openRotating(FileConfig{Path: path, MaxBytes: 100, Keep: 3})
	if err != nil {
		t.Fatal(err)
	}
	const lines = 30 // 20 bytes each: five to a file
	for i := range lines {
		if err := r.write(lineOf(i, 20)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.close(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	want := []string{"server.log", "server.log.1", "server.log.2", "server.log.3"}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Fatalf("files = %v, want %v (the oldest beyond Keep must be removed)", names, want)
	}
	var kept int
	for _, n := range want {
		st, err := os.Stat(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		if st.Size() > 100 {
			t.Errorf("%s is %d bytes, over the bound of 100", n, st.Size())
		}
		if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %04o, want 0600", n, st.Mode().Perm())
		}
		b, _ := os.ReadFile(filepath.Join(dir, n))
		kept += strings.Count(string(b), "\n")
	}
	// The newest file holds the last lines; .1 the five before them.
	newest, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(newest), "line 0025") || !strings.Contains(string(newest), "line 0029") {
		t.Errorf("newest file = %q, want lines 25 to 29", newest)
	}
	older, _ := os.ReadFile(path + ".1")
	if !strings.HasPrefix(string(older), "line 0020") {
		t.Errorf("file .1 = %q, want it to begin at line 20", older)
	}
	if kept != 20 {
		t.Errorf("%d lines kept, want 20 (four files of five)", kept)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(dir)
		if st.Mode().Perm() != 0o700 {
			t.Errorf("folder has mode %04o, want 0700", st.Mode().Perm())
		}
	}
}

// TestRotationKeepingNone guards a bound of zero rotated files: the full
// file is removed and a new one started.
func TestRotationKeepingNone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.log")
	r, err := openRotating(FileConfig{Path: path, MaxBytes: 50, Keep: 0})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 7 {
		if err := r.write(lineOf(i, 20)); err != nil {
			t.Fatal(err)
		}
	}
	_ = r.close()
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("%d files, want only the log itself", len(entries))
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "line 0006") {
		t.Errorf("file = %q, want the last line", b)
	}
}

// TestAppendsToAnExistingFile guards a restart: lines already in the file
// stay, and count toward the bound.
func TestAppendsToAnExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.log")
	if err := os.WriteFile(path, []byte(strings.Repeat("o", 90)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := openRotating(FileConfig{Path: path, MaxBytes: 100, Keep: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.write(lineOf(1, 20)); err != nil {
		t.Fatal(err)
	}
	_ = r.close()
	old, _ := os.ReadFile(path + ".1")
	if len(old) != 91 {
		t.Errorf(".1 holds %d bytes, want the 91 of the earlier run", len(old))
	}
}

// TestRefusesAFileOthersCanRead guards the start: an existing log file that
// group or others can read is refused, with the command that fixes it, and
// is left as it was.
func TestRefusesAFileOthersCanRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no mode bits to check")
	}
	path := filepath.Join(t.TempDir(), "server.log")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil { //nolint:gosec // G306: the test needs a readable file to see it refused.
		t.Fatal(err)
	}
	_, err := openRotating(FileConfig{Path: path, MaxBytes: 100, Keep: 1})
	if err == nil {
		t.Fatal("a world-readable log file was accepted")
	}
	if !strings.Contains(err.Error(), "chmod 600 "+path) || !strings.Contains(err.Error(), "0644") {
		t.Errorf("error = %q, want the mode and the chmod command", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "old\n" {
		t.Errorf("the refused file was changed: %q", b)
	}
}

// TestRefusesALinkAsLogFile guards against a link planted where the log is
// written.
func TestRefusesALinkAsLogFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "server.log")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := openRotating(FileConfig{Path: link, MaxBytes: 100, Keep: 1}); err == nil || !strings.Contains(err.Error(), "not a plain file") {
		t.Errorf("error = %v, want a refusal of the link", err)
	}
}

// TestRotatingFileRefusesBadBounds guards the settings the file cannot work
// with.
func TestRotatingFileRefusesBadBounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.log")
	for name, cfg := range map[string]FileConfig{
		"no path":       {MaxBytes: 1},
		"no size":       {Path: path},
		"negative keep": {Path: path, MaxBytes: 1, Keep: -1},
	} {
		if _, err := openRotating(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestRefusesAFolderOthersCanWrite guards the folder: where another user can
// write they could replace the log with a file or a link of their own, so an
// existing folder open to group or others is refused, with the fix.
func TestRefusesAFolderOthersCanWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no mode bits to check")
	}
	dir := filepath.Join(t.TempDir(), "logs")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil { //nolint:gosec // G302: the test needs a writable folder to see it refused.
		t.Fatal(err)
	}
	_, err := openRotating(FileConfig{Path: filepath.Join(dir, "server.log"), MaxBytes: 100, Keep: 1})
	if err == nil || !strings.Contains(err.Error(), "chmod 700 "+dir) || !strings.Contains(err.Error(), "0777") {
		t.Errorf("error = %v, want a refusal with the mode and the chmod command", err)
	}
}

// TestOpenRefusesALinkAtThePath guards the open itself: a link put at the
// path after the first look is not followed (O_NOFOLLOW), so the file it names
// is never written to.
func TestOpenRefusesALinkAtThePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "server.log")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	r := &rotatingFile{cfg: FileConfig{Path: link, MaxBytes: 100, Keep: 1}}
	if err := r.open(); err == nil {
		t.Fatal("a link at the path was opened")
	}
	if b, _ := os.ReadFile(target); len(b) != 0 {
		t.Errorf("the link's target was written: %q", b)
	}
}

// TestRotatedFileOthersCanReadIsRefusedAtStart guards the old files: a
// rotated file with a loose mode is refused like the current one.
func TestRotatedFileOthersCanReadIsRefusedAtStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no mode bits to check")
	}
	path := filepath.Join(t.TempDir(), "server.log")
	if err := os.WriteFile(path+".2", []byte("old\n"), 0o644); err != nil { //nolint:gosec // G306: the test needs a readable file to see it refused.
		t.Fatal(err)
	}
	_, err := openRotating(FileConfig{Path: path, MaxBytes: 100, Keep: 3})
	if err == nil || !strings.Contains(err.Error(), "chmod 600 "+path+".2") {
		t.Errorf("error = %v, want a refusal of file .2", err)
	}
}

// TestFilePlantedAfterRotationIsNotWritten guards the reopen: a file another
// user put in place of the one just rotated, readable by others, is refused;
// the line is lost (the queue counts it) and the next one is written once the
// file is fixed.
func TestFilePlantedAfterRotationIsNotWritten(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no mode bits to check")
	}
	path := filepath.Join(t.TempDir(), "server.log")
	r, err := openRotating(FileConfig{Path: path, MaxBytes: 40, Keep: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	r.seams.beforeReopen = func() {
		if err := os.WriteFile(path, nil, 0o666); err != nil { //nolint:gosec // G306: the planted file the test expects to be refused.
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o666); err != nil { //nolint:gosec // G302: as above, regardless of the umask.
			t.Fatal(err)
		}
	}
	for i := range 2 {
		if err := r.write(lineOf(i, 20)); err != nil {
			t.Fatal(err)
		}
	}
	err = r.write(lineOf(2, 20)) // 60 bytes would pass 40: rotates
	if err == nil || !strings.Contains(err.Error(), "can be read by other users") {
		t.Fatalf("error = %v, want the planted file refused", err)
	}
	if b, _ := os.ReadFile(path); len(b) != 0 {
		t.Errorf("the planted file was written: %q", b)
	}
	r.seams.beforeReopen = nil
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.write(lineOf(3, 20)); err != nil {
		t.Fatalf("after the fix: %v", err)
	}
}
