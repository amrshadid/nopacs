// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"testing"
)

func payloadFiles(n int, size int64) []*testFile {
	files := make([]*testFile, n)
	for i := range files {
		files[i] = &testFile{path: fmt.Sprintf("s%02d/IM-%04d.dcm", i/3, i), size: size + int64(i), seed: byte(i + 1)}
	}
	return files
}

func withSHA(files []*testFile) []Member {
	ms := members(files)
	for i, f := range files {
		b := make([]byte, f.size)
		f.fill(0, b)
		ms[i].SHA256 = sha256.Sum256(b)
	}
	return ms
}

// TestBagMembers guards the bag's tag files byte for byte: the two lines of
// bagit.txt, the manifest of the payload under data/ with percent-encoded
// line breaks, bag-info with the oxum, date and group fields, and a tag
// manifest that hashes the other three.
func TestBagMembers(t *testing.T) {
	files := payloadFiles(4, 100)
	files[1].path = "odd%name\nx.dcm"
	pm := withSHA(files)
	bag, err := BagMembers(pm, BagOptions{Root: "bag-1", Time: testTime, GroupID: "pkg-7", Index: 2, Count: 12})
	if err != nil {
		t.Fatal(err)
	}
	text := func(i int) string {
		return string(readAll(t, readerOf(t, bag[i])))
	}
	names := []string{"bag-1/bagit.txt", "bag-1/bag-info.txt", "bag-1/manifest-sha256.txt", "bag-1/tagmanifest-sha256.txt"}
	for i, n := range names {
		if bag[i].Path != n {
			t.Fatalf("member %d is %q, want %q", i, bag[i].Path, n)
		}
	}
	if got := text(0); got != "BagIt-Version: 1.0\nTag-File-Character-Encoding: UTF-8\n" {
		t.Fatalf("bagit.txt %q", got)
	}
	wantInfo := "Bag-Group-Identifier: pkg-7\nBag-Count: 2 of 12\nBagging-Date: 2026-12-13\nPayload-Oxum: 406.4\n"
	if got := text(1); got != wantInfo {
		t.Fatalf("bag-info.txt %q, want %q", got, wantInfo)
	}
	man := text(2)
	if !strings.Contains(man, fmt.Sprintf("%x  data/s00/IM-0000.dcm\n", pm[0].SHA256)) ||
		!strings.Contains(man, "  data/odd%25name%0Ax.dcm\n") || strings.Count(man, "\n") != 4 {
		t.Fatalf("manifest %q", man)
	}
	wantTag := ""
	for _, i := range []int{0, 1, 2} {
		wantTag += fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(text(i))), strings.TrimPrefix(names[i], "bag-1/"))
	}
	if got := text(3); got != wantTag {
		t.Fatalf("tagmanifest %q, want %q", got, wantTag)
	}
	if bag[4].Path != "bag-1/data/s00/IM-0000.dcm" || len(bag) != 8 {
		t.Fatalf("payload path %q, %d members", bag[4].Path, len(bag))
	}
	// A bag that is not a part of several has no group fields.
	solo, _ := BagMembers(pm, BagOptions{Time: testTime})
	if strings.Contains(string(readAll(t, readerOf(t, solo[1]))), "Bag-") || solo[0].Path != "bagit.txt" {
		t.Fatal("solo bag has group fields or a root")
	}
	for _, bad := range []BagOptions{{Time: testTime, Count: 3, Index: 4}, {Time: testTime, GroupID: "a\nb", Count: 1, Index: 1}} {
		if _, err := BagMembers(pm, bad); err == nil {
			t.Fatalf("%+v accepted", bad)
		}
	}
}

func readerOf(t *testing.T, m Member) *bytes.Reader {
	t.Helper()
	b := new(bytes.Buffer)
	rc, err := m.Open(context.Background(), 0, m.Size)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(b, rc); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(b.Bytes())
}

// TestPlainLayout guards the plain manifest: sha256sum's format, first in the
// archive, with the escape sha256sum uses for a backslash or a newline.
func TestPlainLayout(t *testing.T) {
	files := payloadFiles(2, 10)
	files[1].path = "a\\b.dcm"
	pm := withSHA(files)
	out, err := PlainLayout(pm, "set")
	if err != nil {
		t.Fatal(err)
	}
	got := string(readAll(t, readerOf(t, out[0])))
	want := fmt.Sprintf("%x  s00/IM-0000.dcm\n\\%x  a\\\\b.dcm\n", pm[0].SHA256, pm[1].SHA256)
	if out[0].Path != "set/manifest-sha256.txt" || got != want || out[1].Path != "set/s00/IM-0000.dcm" {
		t.Fatalf("manifest %q at %q, want %q", got, out[0].Path, want)
	}
}

// TestSplitParts guards the part cut: every part's archive, as built with the
// real part numbers, is within the bound; the parts cover the payload in
// order; the cut is the greedy one (the next member would not fit); and a
// member larger than the bound is a part of its own.
func TestSplitParts(t *testing.T) {
	files := payloadFiles(40, 3000)
	files[17].size = 100000 // larger than the bound alone
	pm := withSHA(files)
	const bound = 30000
	for _, f := range []Format{Tar, Zip} {
		for name, wrap := range map[string]func(string) Wrap{
			"plain": func(string) Wrap { return nil },
			"bag": func(string) Wrap {
				return func(part []Member, i, n int) ([]Member, error) {
					return BagMembers(part, BagOptions{Root: "b", Time: testTime, GroupID: "g", Index: i, Count: n})
				}
			},
		} {
			w := wrap("")
			parts, err := SplitParts(f, pm, testTime, bound, w)
			if err != nil {
				t.Fatal(err)
			}
			var flat []Member
			build := func(part []Member, i int) int64 {
				ms := part
				if w != nil {
					ms, err = w(part, i, len(parts))
					if err != nil {
						t.Fatal(err)
					}
				}
				return newContainer(t, f, ms).Size()
			}
			for i, p := range parts {
				flat = append(flat, p...)
				size := build(p, i+1)
				if len(p) > 1 && size > bound {
					t.Fatalf("%v %s part %d: %d bytes over the bound", f, name, i+1, size)
				}
				if len(p) == 1 && p[0].Size == 100000 && size <= bound {
					t.Fatal("the oversize member's part is within the bound?")
				}
				if i+1 < len(parts) {
					next := append(append([]Member{}, p...), parts[i+1][0])
					if build(next, i+1) <= bound {
						t.Fatalf("%v %s part %d is not greedy", f, name, i+1)
					}
				}
			}
			if len(flat) != len(pm) {
				t.Fatalf("%d members in parts, %d in payload", len(flat), len(pm))
			}
			for i := range flat {
				if flat[i].Path != pm[i].Path {
					t.Fatalf("order differs at %d", i)
				}
			}
			alone := 0
			for _, p := range parts {
				if len(p) == 1 && p[0].Size == 100000 {
					alone++
				}
			}
			if alone != 1 || len(parts) < 3 {
				t.Fatalf("%v %s: %d parts, oversize alone %d", f, name, len(parts), alone)
			}
		}
	}
	if _, err := SplitParts(Tar, pm, testTime, 0, nil); err == nil {
		t.Fatal("zero bound accepted")
	}
	if p, err := SplitParts(Tar, nil, testTime, 10, nil); err != nil || len(p) != 0 {
		t.Fatalf("empty payload: %v %v", p, err)
	}
}

// TestBagTarListsInOrder guards the archive order of a bag: tag files first,
// then the payload, and the whole reads back through archive/tar.
func TestBagTarListsInOrder(t *testing.T) {
	files := payloadFiles(3, 600)
	bag, err := BagMembers(withSHA(files), BagOptions{Root: "bag", Time: testTime})
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(newContainer(t, Tar, bag).NewReader(context.Background()))
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
	got := strings.Join(names, " ")
	want := "bag/bagit.txt bag/bag-info.txt bag/manifest-sha256.txt bag/tagmanifest-sha256.txt bag/data/s00/IM-0000.dcm bag/data/s00/IM-0001.dcm bag/data/s00/IM-0002.dcm"
	if got != want {
		t.Fatalf("order %q", got)
	}
}
