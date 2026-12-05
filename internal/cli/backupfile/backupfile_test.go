// SPDX-License-Identifier: Apache-2.0

package backupfile_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/cli/backupfile"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/testkit"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// serve starts a fake server whose backup is data, with the size and SHA-256
// its summary states as given (zero and nil for the true ones), and a client
// for it.
func serve(t *testing.T, data []byte, size int64, sha []byte) *client.Client {
	t.Helper()
	fake := fakeserver.New()
	fake.SetBackup(data, false, size, sha)
	cl, err := client.New(client.Config{DataDir: fake.ServeUnix(t)})
	if err != nil {
		t.Fatalf("making a client: %v", err)
	}
	t.Cleanup(cl.Close)
	return cl
}

// left lists what is in dir, so a file or a part file left behind shows.
func left(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// TestToFileWritesTheWholeBackup guards the happy path: the file holds the
// streamed bytes exactly, it is readable by its owner alone, and nothing else
// is left beside it.
func TestToFileWritesTheWholeBackup(t *testing.T) {
	data := bytes.Repeat([]byte("encrypted backup bytes "), 100000) // Past one message of 1 MiB.
	cl := serve(t, data, 0, nil)
	dir := t.TempDir()
	out := filepath.Join(dir, "whole.backup")
	sum, err := backupfile.ToFile(t.Context(), cl, out)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out) //nolint:gosec // G304: the test's own file.
	if err != nil || !bytes.Equal(got, data) || sum.GetSizeBytes() != int64(len(data)) {
		t.Fatalf("the file holds %d bytes (%v), want %d", len(got), err, len(data))
	}
	if err := testkit.CheckPrivateFile(out); err != nil {
		t.Errorf("the backup is not readable by its owner alone: %v", err)
	}
	if names := left(t, dir); len(names) != 1 {
		t.Errorf("beside the backup: %v", names)
	}
}

// TestToFileLeavesNothingWhenTheSummaryDoesNotDescribeTheBytes guards the
// check before the name is given: a summary with another size or another
// SHA-256 than the bytes written fails and leaves neither the file nor its
// part file.
func TestToFileLeavesNothingWhenTheSummaryDoesNotDescribeTheBytes(t *testing.T) {
	data := bytes.Repeat([]byte("backup "), 1000)
	for name, c := range map[string]struct {
		size int64
		sha  []byte
	}{
		"another size": {size: int64(len(data)) + 1},
		"another SHA":  {sha: bytes.Repeat([]byte{7}, 32)},
	} {
		t.Run(name, func(t *testing.T) {
			cl := serve(t, data, c.size, c.sha)
			dir := t.TempDir()
			_, err := backupfile.ToFile(t.Context(), cl, filepath.Join(dir, "x.backup"))
			if err == nil || !strings.Contains(err.Error(), "is not the one the server's summary describes") {
				t.Fatalf("error %v, want the summary mismatch", err)
			}
			if names := left(t, dir); len(names) != 0 {
				t.Errorf("left behind: %v", names)
			}
		})
	}
}

// TestToFileNeverReplacesAFile guards an existing name: it is refused and the
// file keeps its bytes, with no part file beside it.
func TestToFileNeverReplacesAFile(t *testing.T) {
	cl := serve(t, []byte("new backup"), 0, nil)
	dir := t.TempDir()
	out := filepath.Join(dir, "kept.backup")
	if err := os.WriteFile(out, []byte("older backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := backupfile.ToFile(t.Context(), cl, out); err == nil {
		t.Fatal("a backup was written over an existing file")
	}
	if got, _ := os.ReadFile(out); string(got) != "older backup" { //nolint:gosec // G304: the test's own file.
		t.Errorf("the existing file now holds %q", got)
	}
	if names := left(t, dir); len(names) != 1 {
		t.Errorf("beside the file: %v", names)
	}
}
