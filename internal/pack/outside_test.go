// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// The outside readers are other implementations of the formats: a test that
// finds a tool absent skips with its name, so a missing tool never passes as a
// proof.

// tool returns the first of the candidates found on the PATH, or skips the
// test naming them.
func tool(t *testing.T, candidates ...string) string {
	t.Helper()
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	t.Skipf("none of %v is installed", candidates)
	return ""
}

// bsdtarTool returns libarchive's tar. On Windows that is the one in
// System32: the "tar" first on a runner's PATH is often Git's GNU tar,
// which reads "C:" in a path as a remote host and fails.
func bsdtarTool(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return tool(t, filepath.Join(os.Getenv("SystemRoot"), "System32", "tar.exe"))
	}
	return tool(t, "/usr/bin/bsdtar", "bsdtar", "tar")
}

// python returns the interpreter that reads the archives with tarfile and
// zipfile: NOPACS_PACK_PYTHON, or python3 on the PATH; the test skips when
// there is none.
func python(t *testing.T) string {
	t.Helper()
	p := os.Getenv("NOPACS_PACK_PYTHON")
	if p == "" {
		return tool(t, "python3")
	}
	if _, err := os.Stat(p); err != nil { //nolint:gosec // G703: the path is the test environment's own setting.
		t.Skipf("python %s is absent (NOPACS_PACK_PYTHON names another)", p)
	}
	return p
}

func run(t *testing.T, dir string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...) //nolint:gosec // G702: the tools and paths are the test's own.
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return string(out)
}

func writeArchive(t *testing.T, c *Container, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if n, err := io.Copy(f, c.NewReader(context.Background())); err != nil || n != c.Size() {
		t.Fatalf("writing %s: %d of %d bytes, %v", path, n, c.Size(), err)
	}
}

// expectedListing is "name size sha256" for every member, sorted.
func expectedListing(files []*testFile) []string {
	var out []string
	for _, f := range files {
		b := make([]byte, f.size)
		f.fill(0, b)
		out = append(out, fmt.Sprintf("%s %d %x", f.path, f.size, sha256.Sum256(b)))
	}
	sort.Strings(out)
	return out
}

func sortedLines(s string) []string {
	// Python on Windows ends its printed lines with CRLF.
	s = strings.ReplaceAll(s, "\r\n", "\n")
	out := append([]string(nil), strings.Split(strings.TrimSpace(s), "\n")...)
	sort.Strings(out)
	return out
}

const pyListTar = `import sys,tarfile,hashlib
with tarfile.open(sys.argv[1]) as t:
    for m in t:
        assert m.isreg() and m.mode == 0o644 and m.uid == 0 and m.gid == 0 and m.uname == '' and m.mtime == int(sys.argv[2]), m
        print(m.name, m.size, hashlib.sha256(t.extractfile(m).read()).hexdigest())
`

const pyListZip = `import sys,zipfile,hashlib
with zipfile.ZipFile(sys.argv[1]) as z:
    assert z.testzip() is None
    for i in z.infolist():
        assert i.compress_type == 0 and i.flag_bits & 0x800, i
        print(i.filename, i.file_size, hashlib.sha256(z.read(i)).hexdigest())
`

// TestOutsideReadersTar lists and extracts the tar with bsdtar and Python's
// tarfile and compares every name, size and content hash with what went in.
func TestOutsideReadersTar(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Windows' tar.exe decodes entry names through the ANSI code page
		// and skips a UTF-8 name it cannot map, so it cannot read the
		// non-ASCII names this test holds; Linux and macOS run it.
		t.Skip("Windows' tar.exe cannot read UTF-8 entry names")
	}
	bsdtar := bsdtarTool(t)
	py := python(t)
	files := smallFiles()
	c := newContainer(t, Tar, members(files))
	dir := t.TempDir()
	arch := filepath.Join(dir, "a.tar")
	writeArchive(t, c, arch)

	list := run(t, dir, bsdtar, "-tf", arch)
	// macOS bsdtar prints non-ASCII names decomposed (NFD), so those are only
	// counted here; Python below compares their exact bytes.
	var names, listed []string
	nonASCII := 0
	for _, f := range files {
		if isASCIIName(f.path) {
			names = append(names, f.path)
		} else {
			nonASCII++
		}
	}
	for _, l := range sortedLines(list) {
		if isASCIIName(l) {
			listed = append(listed, l)
		} else {
			nonASCII--
		}
	}
	sort.Strings(names)
	if strings.Join(listed, "\n") != strings.Join(names, "\n") || nonASCII != 0 {
		t.Fatalf("bsdtar lists\n%s\nwant the ASCII names\n%s", list, strings.Join(names, "\n"))
	}
	out := filepath.Join(dir, "x")
	if err := os.Mkdir(out, 0o750); err != nil {
		t.Fatal(err)
	}
	run(t, dir, bsdtar, "-xf", arch, "-C", out)
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(out, f.path))
		if err != nil {
			t.Fatalf("extracted %q: %v", f.path, err)
		}
		want := make([]byte, f.size)
		f.fill(0, want)
		if !bytes.Equal(b, want) {
			t.Fatalf("extracted %q differs", f.path)
		}
	}
	got := run(t, dir, py, "-I", "-c", pyListTar, arch, fmt.Sprint(testTime.Unix()))
	if g, w := sortedLines(got), expectedListing(files); strings.Join(g, "\n") != strings.Join(w, "\n") {
		t.Fatalf("python tarfile read\n%s\nwant\n%s", got, strings.Join(w, "\n"))
	}
}

// TestOutsideReadersZip tests the ZIP with unzip -t, unzip's extraction, and
// Python's zipfile.
func TestOutsideReadersZip(t *testing.T) {
	unzip := tool(t, "unzip")
	py := python(t)
	files := smallFiles()
	c := newContainer(t, Zip, members(files))
	dir := t.TempDir()
	arch := filepath.Join(dir, "a.zip")
	writeArchive(t, c, arch)

	if out := run(t, dir, unzip, "-t", arch); !strings.Contains(out, "No errors detected") {
		t.Fatalf("unzip -t: %s", out)
	}
	out := filepath.Join(dir, "x")
	run(t, dir, unzip, "-q", "-d", out, arch)
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(out, f.path))
		if err != nil {
			t.Fatalf("unzip extracted %q: %v", f.path, err)
		}
		want := make([]byte, f.size)
		f.fill(0, want)
		if !bytes.Equal(b, want) {
			t.Fatalf("unzip extracted %q differs", f.path)
		}
		if st, _ := os.Stat(filepath.Join(out, f.path)); st.Mode().Perm() != 0o644 {
			t.Fatalf("%q mode %v", f.path, st.Mode())
		}
	}
	got := run(t, dir, py, "-I", "-c", pyListZip, arch)
	if g, w := sortedLines(got), expectedListing(files); strings.Join(g, "\n") != strings.Join(w, "\n") {
		t.Fatalf("python zipfile read\n%s\nwant\n%s", got, strings.Join(w, "\n"))
	}
}

// TestOutsideReadersZip64 builds a ZIP with a 4 GiB entry and an entry count
// past 65535 as a sparse file (only headers and small members are written, the
// big entry stays a hole of zeros) and has unzip -t and Python's zipfile read
// it: the check for what the reader writes where archive/zip does not.
func TestOutsideReadersZip64(t *testing.T) {
	unzip := tool(t, "unzip")
	py := python(t)
	files := []*testFile{
		{path: "a.dcm", size: 100, seed: 1},
		{path: "big.dcm", size: 4<<30 + 5, zero: true},
		{path: "z.dcm", size: 513, seed: 2},
	}
	for i := 0; i < 65600; i++ {
		files = append(files, &testFile{path: fmt.Sprintf("n/%06d", i), size: 1, seed: byte(i)})
	}
	c := newContainer(t, Zip, members(files))
	if !c.zip64End {
		t.Fatal("no ZIP64 end records")
	}
	dir := t.TempDir()
	arch := filepath.Join(dir, "big.zip")
	f, err := os.Create(arch)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(c.Size()); err != nil {
		t.Fatal(err)
	}
	r := c.NewReader(context.Background())
	for _, s := range c.segs {
		if s.kind == segData && files[s.idx].zero {
			continue // a hole reads as zeros
		}
		buf := make([]byte, s.n)
		if _, err := r.ReadAt(buf, s.off); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(buf, s.off); err != nil {
			t.Fatal(err)
		}
	}
	st, _ := f.Stat()
	if disk, ok := diskBytes(st); !ok || disk > 50<<20 {
		t.Skip("this file system does not make sparse files; not writing 4 GiB")
	}
	if out := run(t, dir, unzip, "-t", arch); !strings.Contains(out, "No errors detected") {
		t.Fatalf("unzip -t: %.2000s", out)
	}
	const script = `import sys,zipfile
with zipfile.ZipFile(sys.argv[1]) as z:
    assert z.testzip() is None
    l = z.infolist()
    print(len(l), l[1].filename, l[1].file_size)
`
	if got := strings.TrimSpace(run(t, dir, py, "-I", "-c", script, arch)); got != fmt.Sprintf("65603 big.dcm %d", int64(4<<30+5)) {
		t.Fatalf("python zipfile: %q", got)
	}
}

// TestOutsideReadersBag extracts a bag from a tar and validates the directory
// with bagit-python (a full validation: --fast checks only the oxum), and
// extracts a plain layout and checks it with shasum -c.
func TestOutsideReadersBag(t *testing.T) {
	bsdtar := bsdtarTool(t)
	files := payloadFiles(7, 1500)
	pm := withSHA(files)
	dir := t.TempDir()

	bag, err := BagMembers(pm, BagOptions{Root: "bag1", Time: testTime, GroupID: "g-1", Index: 1, Count: 3})
	if err != nil {
		t.Fatal(err)
	}
	arch := filepath.Join(dir, "bag.tar")
	writeArchive(t, newContainer(t, Tar, bag), arch)
	out := filepath.Join(dir, "bag-out")
	if err := os.Mkdir(out, 0o750); err != nil {
		t.Fatal(err)
	}
	run(t, dir, bsdtar, "-xf", arch, "-C", out)

	t.Run("bagit-python", func(t *testing.T) {
		py := os.Getenv("NOPACS_PACK_BAGIT_PYTHON")
		if py == "" {
			py = python(t)
		}
		if err := exec.Command(py, "-I", "-c", "import bagit").Run(); err != nil { //nolint:gosec // G702: the interpreter is the test environment's own setting.
			t.Skipf("%s has no bagit module (NOPACS_PACK_BAGIT_PYTHON names a Python that has)", py)
		}
		got := run(t, dir, py, "-I", "-m", "bagit", "--validate", filepath.Join(out, "bag1"))
		if got != "" && !strings.Contains(got, "valid") {
			t.Fatalf("bagit: %s", got)
		}
		// A changed payload byte of the same length must fail the full validation.
		victim := filepath.Join(out, "bag1", "data", "s00", "IM-0000.dcm")
		b, _ := os.ReadFile(victim)
		b[0] ^= 1
		if err := os.WriteFile(victim, b, 0o600); err != nil { //nolint:gosec // G703: a path inside the test's temporary directory.
			t.Fatal(err)
		}
		if err := exec.Command(py, "-I", "-m", "bagit", "--validate", filepath.Join(out, "bag1")).Run(); err == nil { //nolint:gosec // G702: the interpreter is the test environment's own setting.
			t.Fatal("bagit validated a bag with a changed byte")
		}
	})

	t.Run("shasum", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			// The runner's shasum is a Perl .bat wrapper that cannot find
			// itself when started by its full path; Linux and macOS run it.
			t.Skip("shasum on Windows is a wrapper that cannot be started by path")
		}
		shasum := tool(t, "shasum", "sha256sum")
		plain, err := PlainLayout(pm, "set")
		if err != nil {
			t.Fatal(err)
		}
		arch := filepath.Join(dir, "plain.tar")
		writeArchive(t, newContainer(t, Tar, plain), arch)
		out := filepath.Join(dir, "plain-out")
		if err := os.Mkdir(out, 0o750); err != nil {
			t.Fatal(err)
		}
		run(t, dir, bsdtar, "-xf", arch, "-C", out)
		args := []string{"-c", "manifest-sha256.txt"}
		if filepath.Base(shasum) == "shasum" {
			args = []string{"-a", "256", "-c", "manifest-sha256.txt"}
		}
		got := run(t, filepath.Join(out, "set"), shasum, args...)
		if strings.Count(got, ": OK") != len(pm) || strings.Contains(got, "FAILED") {
			t.Fatalf("shasum -c:\n%s", got)
		}
	})
}

func isASCIIName(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
