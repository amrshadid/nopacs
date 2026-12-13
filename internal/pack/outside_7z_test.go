// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// sameExtracted compares every file a reader extracted under dir with the
// content the member generates: a reader that mangles a name, drops a member
// or alters a byte fails.
func sameExtracted(t *testing.T, reader, dir string, files []*testFile) {
	t.Helper()
	for _, f := range files {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f.path)))
		if err != nil {
			t.Fatalf("%s did not extract %q: %v", reader, f.path, err)
		}
		want := make([]byte, f.size)
		f.fill(0, want)
		if sha256.Sum256(got) != sha256.Sum256(want) {
			t.Fatalf("%s extracted %q with other content (%d bytes, want %d)", reader, f.path, len(got), len(want))
		}
	}
}

// TestOutsideReadersZipSevenZip has 7-Zip test and extract the stored ZIP, as a
// person on a desktop without unzip would, and compares every file's SHA-256.
// On Windows the archive is also read with PowerShell's Expand-Archive, the
// reader that platform ships. Each skips with its name when absent.
func TestOutsideReadersZipSevenZip(t *testing.T) {
	files := smallFiles()
	c := newContainer(t, Zip, members(files))
	dir := t.TempDir()
	arch := filepath.Join(dir, "a.zip")
	writeArchive(t, c, arch)

	t.Run("7z", func(t *testing.T) {
		sz := tool(t, "7zz", "7z", "7za")
		run(t, dir, sz, "t", arch)
		out := filepath.Join(dir, "x7z")
		run(t, dir, sz, "x", "-y", "-o"+out, arch)
		sameExtracted(t, "7-Zip", out, files)
	})
	t.Run("Expand-Archive", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("Expand-Archive is read only on Windows")
		}
		ps := tool(t, "powershell", "pwsh")
		out := filepath.Join(dir, "xps")
		run(t, dir, ps, "-NoProfile", "-NonInteractive", "-Command",
			"Expand-Archive -LiteralPath '"+arch+"' -DestinationPath '"+out+"'")
		sameExtracted(t, "Expand-Archive", out, files)
	})
}
