// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// dicomEntries are corpus files of two studies, the studies' files not side by
// side, and a text file.
func dicomEntries(t *testing.T) []entry {
	t.Helper()
	return []entry{
		{name: "a/one.dcm", body: corpusBytes(t, "ct2n-6293.dcm")},
		{name: "b/mr.dcm", body: corpusBytes(t, "MR_small.dcm")},
		{name: "a/two.dcm", body: corpusBytes(t, "ct2n-6924.dcm")},
		{name: "a/copy.dcm", body: corpusBytes(t, "ct2n-6924.dcm")},
		{name: "c/CT_small.dcm", body: corpusBytes(t, "CT_small.dcm")},
		{name: "notes.txt", body: []byte("not an image\n")},
	}
}

// planSummary writes what a plan holds without where it was found: studies,
// instances and sizes, and each file left out by its name under root. A
// folder's names are written with forward slashes, as an archive's entries
// are: on Windows a folder's path holds backslashes.
func planSummary(p *Plan, root string) string {
	var b strings.Builder
	name := func(path string) string {
		return strings.TrimLeft(filepath.ToSlash(strings.TrimPrefix(path, root)), "!/")
	}
	for _, s := range p.Studies {
		fmt.Fprintf(&b, "study %s %v series=%d bytes=%d:", s.UID, s.Modalities, s.Series, s.Bytes)
		for _, f := range s.Files {
			fmt.Fprintf(&b, " %s=%s/%d", name(f.Path), f.SOPInstanceUID, f.Size)
		}
		b.WriteString("\n")
	}
	var skips []string
	for _, k := range p.Skipped {
		skips = append(skips, fmt.Sprintf("%s:%s:%d:%s", name(k.Path), k.Reason, k.Size, name(k.Other)))
	}
	slices.Sort(skips)
	return b.String() + strings.Join(skips, "\n")
}

// TestArchiveUploadsWhatItsFolderUploads guards an archive read as a folder:
// a zip, a tar and a tar.gz of some files give the plan the folder of those
// files gives (but for which of two copies is kept, the first in the
// archive's order), and the service receives the same instances. A tar, whose
// studies' files are apart, is read from its start twice: once to scan and
// once to send.
func TestArchiveUploadsWhatItsFolderUploads(t *testing.T) {
	entries := dicomEntries(t)
	entries = slices.Delete(slices.Clone(entries), 3, 4) // The copy: see below.
	dir := t.TempDir()
	for _, e := range entries {
		writeFile(t, filepath.Join(dir, e.name), e.body)
	}
	want := planOf(t, dir)
	fake := newFakeSTOW(t)
	if _, err := Send(t.Context(), fake.store(t), want, SendOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		body []byte
	}{
		{"set.zip", zipBytes(t, entries)},
		{"set.tar", tarBytes(t, entries, false)},
		{"set.tar.gz", tarBytes(t, entries, true)},
		{"SET.TGZ", tarBytes(t, entries, true)},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := archiveFile(t, c.name, c.body)
			plan := planOf(t, p)
			if got, w := planSummary(plan, p), planSummary(want, dir); got != w {
				t.Errorf("plan\n%s\nwant\n%s", got, w)
			}
			to := newFakeSTOW(t)
			sent, err := Send(t.Context(), to.store(t), plan, SendOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for _, rs := range sent.Results {
				for _, r := range rs {
					if r.Outcome != Stored {
						t.Errorf("result %+v", r)
					}
				}
			}
			if got, w := sentTo(to), sentTo(fake); got != w {
				t.Errorf("the service received\n%s\nwant\n%s", got, w)
			}
			if n := passesOf(t, plan); n != 2 {
				t.Errorf("the archive was read %d times, want 2", n)
			}
		})
	}
}

// TestArchiveNamesACopyOfAnEntry guards two copies in one tar: the second is
// left out as repeated, named as the other's copy, with no further read of
// the archive to compare them.
func TestArchiveNamesACopyOfAnEntry(t *testing.T) {
	p := archiveFile(t, "set.tar.gz", tarBytes(t, dicomEntries(t), true))
	plan := planOf(t, p)
	var got string
	for _, k := range plan.Skipped {
		if k.Reason == SkipRepeated {
			got = k.Path + " of " + k.Other
		}
	}
	if want := p + "!a/copy.dcm of " + p + "!a/two.dcm"; got != want {
		t.Errorf("repeated %q, want %q", got, want)
	}
	if n := passesOf(t, plan); n != 1 {
		t.Errorf("the scan read the archive %d times", n)
	}
}

// TestArchiveSkipsWhatIsNotAFile guards the entries an upload leaves out,
// each with its reason: folders, links, devices, archives inside the archive
// (by name and by first bytes), a file that is not DICOM and an index; and
// guards that a name climbing out of a folder, or an absolute one, is only a
// label, with nothing written where it points.
func TestArchiveSkipsWhatIsNotAFile(t *testing.T) {
	ct := corpusBytes(t, "CT_small.dcm")
	mr := corpusBytes(t, "MR_small.dcm")
	inner := zipBytes(t, []entry{{name: "x.dcm", body: ct}})
	outside := filepath.Join(t.TempDir(), "escaped.dcm")
	entries := []entry{
		{name: "d", kind: tar.TypeDir},
		{name: "d/link", kind: tar.TypeSymlink, body: []byte("/etc/passwd")},
		{name: "../../evil.dcm", body: ct},
		{name: outside, body: mr},
		{name: "inner.zip", body: inner},
		{name: "hidden.bin", body: inner},
		{name: "deep.bin", body: tarBytes(t, []entry{{name: "x.dcm", body: ct}}, false)},
		{name: "small.gz", body: []byte{0x1f, 0x8b, 8, 0}},
		{name: "readme.txt", body: []byte(strings.Repeat("words ", 100))},
		{name: "empty.dcm"},
		{name: "DICOMDIR", body: corpusBytes(t, "ct2n-6293.dcm")},
	}
	common := map[string]SkipReason{
		"d": SkipDirectory, "d/link": SkipLink, "inner.zip": SkipNestedArchive, "hidden.bin": SkipNestedArchive,
		"deep.bin": SkipNestedArchive, "small.gz": SkipNestedArchive, "readme.txt": SkipNotDICOM,
		"empty.dcm": SkipEmpty, "DICOMDIR": SkipDICOMDIR,
	}
	tarOnly := []entry{
		{name: "hard", kind: tar.TypeLink, body: []byte("../../evil.dcm")},
		{name: "dev", kind: tar.TypeChar},
		{name: "fifo", kind: tar.TypeFifo},
	}
	for _, name := range []string{"set.zip", "set.tar"} {
		t.Run(name, func(t *testing.T) {
			want := map[string]SkipReason{}
			for k, v := range common {
				want[k] = v
			}
			var body []byte
			if name == "set.zip" {
				body = zipBytes(t, entries)
				want["d/"] = want["d"]
				delete(want, "d")
			} else {
				body = tarBytes(t, append(slices.Clone(entries), tarOnly...), false)
				want["hard"], want["dev"], want["fifo"] = SkipHardLink, SkipNotRegular, SkipNotRegular
			}
			p := archiveFile(t, name, body)
			plan := planOf(t, p)
			got := map[string]SkipReason{}
			for _, k := range plan.Skipped {
				got[strings.TrimPrefix(k.Path, p+"!")] = k.Reason
			}
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("skipped %v\nwant %v", got, want)
			}
			var files []string
			for _, s := range plan.Studies {
				for _, f := range s.Files {
					files = append(files, strings.TrimPrefix(f.Path, p+"!"))
				}
			}
			slices.Sort(files)
			if w := []string{"../../evil.dcm", outside}; fmt.Sprint(files) != fmt.Sprint(w) {
				t.Errorf("files %v, want %v", files, w)
			}
			fake := newFakeSTOW(t)
			if _, err := Send(t.Context(), fake.store(t), plan, SendOptions{}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(outside); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("something is at the path an entry names: %v", err)
			}
			if left, err := os.ReadDir(filepath.Dir(p)); err != nil || len(left) != 1 {
				t.Errorf("the archive's folder holds %v (%v)", left, err)
			}
		})
	}
}

// TestArchiveOfOneNameTwiceShowsBoth guards two entries of one name: each is
// listed apart, so what is said of one is never said of the other.
func TestArchiveOfOneNameTwiceShowsBoth(t *testing.T) {
	p := archiveFile(t, "set.tar", tarBytes(t, []entry{
		{name: "a.dcm", body: corpusBytes(t, "ct2n-6293.dcm")},
		{name: "a.dcm", body: corpusBytes(t, "ct2n-6924.dcm")},
	}, false))
	plan := planOf(t, p)
	if plan.Files() != 2 || plan.Studies[0].Files[0].Path == plan.Studies[0].Files[1].Path {
		t.Errorf("files %+v", plan.Studies)
	}
}

// TestArchiveRefused guards the bounds of a hostile or damaged archive: each
// ends the scan with an error that names the archive and, where one is at
// fault, the entry. Among them: an entry that decompresses past the size its
// header states (a zip bomb) or short of it, too many entries, one entry or
// all of them past their bounds, an encrypted entry, a tar cut short and a
// file that is not the archive its name says.
func TestArchiveRefused(t *testing.T) {
	ct := corpusBytes(t, "CT_small.dcm")
	bomb := append(slices.Clone(ct), make([]byte, 8<<20)...)
	three := []entry{{name: "1.dcm", body: ct}, {name: "2.dcm", body: ct}, {name: "3.dcm", body: ct}}
	whole := tarBytes(t, three, true)
	for name, c := range map[string]struct {
		file   string
		body   []byte
		limits archiveLimits
		want   []string
	}{
		"bomb":            {"b.zip", zipStating(t, "bomb.dcm", bomb, 1000, 0), archiveLimits{}, []string{`"bomb.dcm"`, "longer than it states"}},
		"bomb of no size": {"b.zip", zipStating(t, "bomb.dcm", bomb, 0, 0), archiveLimits{}, []string{`"bomb.dcm"`, "longer than it states"}},
		"short":           {"b.zip", zipStating(t, "short.dcm", ct, uint64(len(ct))+100, 0), archiveLimits{}, []string{`"short.dcm"`}},
		"encrypted":       {"e.zip", zipStating(t, "secret.dcm", ct, uint64(len(ct)), 1), archiveLimits{}, []string{`"secret.dcm"`, "encrypted"}},
		"entries zip":     {"n.zip", zipBytes(t, three), archiveLimits{entries: 2}, []string{"more than 2 entries"}},
		"entries tar":     {"n.tar", tarBytes(t, three, false), archiveLimits{entries: 2}, []string{`"3.dcm"`, "more than 2 entries"}},
		"one zip":         {"o.zip", zipBytes(t, three), archiveLimits{perEntry: 1000}, []string{`"1.dcm"`, "more than 1000 bytes"}},
		"one tar":         {"o.tar", tarBytes(t, three, false), archiveLimits{perEntry: 1000}, []string{`"1.dcm"`, "more than 1000 bytes"}},
		"all zip":         {"a.zip", zipBytes(t, three), archiveLimits{total: int64(2*len(ct) + 1)}, []string{`"3.dcm"`, "entries state more than"}},
		"all tar":         {"a.tar.gz", whole, archiveLimits{total: int64(2*len(ct) + 1)}, []string{`"3.dcm"`, "entries state more than"}},
		"names zip":       {"m.zip", zipBytes(t, three), archiveLimits{names: 10}, []string{"names take more than 10 bytes"}},
		"names tar":       {"m.tar", tarBytes(t, three, false), archiveLimits{names: 10}, []string{"names take more than 10 bytes"}},
		"directory":       {"d.zip", zipBytes(t, three), archiveLimits{directory: 100}, []string{"central directory is larger than 100 bytes"}},
		"long name":       {"l.tar", tarBytes(t, []entry{{name: strings.Repeat("x", 5000), body: ct}}, false), archiveLimits{}, []string{"name is longer"}},
		"cut":             {"c.tar.gz", whole[:len(whole)/2], archiveLimits{}, []string{"cannot be read"}},
		"not a zip":       {"z.zip", ct, archiveLimits{}, []string{"cannot be read"}},
		"not a gzip":      {"z.tgz", ct, archiveLimits{}, []string{"cannot be read"}},
	} {
		t.Run(name, func(t *testing.T) {
			p := archiveFile(t, c.file, c.body)
			o := ScanOptions{}
			o.test.limits = c.limits
			plan, err := Scan(t.Context(), []string{p}, o)
			if err == nil {
				t.Fatalf("accepted: %s", planSummary(plan, p))
			}
			if fault.KindOf(err) != fault.Invalid {
				t.Errorf("kind %v", fault.KindOf(err))
			}
			for _, w := range append(c.want, p) {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("the refusal lacks %q: %v", w, err)
				}
			}
		})
	}
}

// TestArchiveChangedSinceTheScanIsNotSent guards the send against an archive
// rewritten after the scan: none of its files is sent.
func TestArchiveChangedSinceTheScanIsNotSent(t *testing.T) {
	entries := dicomEntries(t)
	for _, name := range []string{"set.zip", "set.tar.gz"} {
		t.Run(name, func(t *testing.T) {
			body := zipBytes(t, entries)
			if name != "set.zip" {
				body = tarBytes(t, entries, true)
			}
			p := archiveFile(t, name, body)
			plan := planOf(t, p)
			writeFile(t, p, append(slices.Clone(body), 0))
			fake := newFakeSTOW(t)
			sent, err := Send(t.Context(), fake.store(t), plan, SendOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for _, rs := range sent.Results {
				for _, r := range rs {
					if r.Outcome != NotSent {
						t.Errorf("result %+v", r)
					}
				}
			}
			if got := sentTo(fake); got != "" {
				t.Errorf("sent %s", got)
			}
		})
	}
}

// TestArchiveTarIsReadAgainForARequestSentAgain guards the reads of a tar: a
// request sent again reads it from its start once more, and a request split
// for a 413 goes in the archive's order, so only the resend of the first half
// reads it again.
func TestArchiveTarIsReadAgainForARequestSentAgain(t *testing.T) {
	entries := []entry{
		{name: "1.dcm", body: corpusBytes(t, "ct2n-6293.dcm")},
		{name: "2.dcm", body: corpusBytes(t, "ct2n-6924.dcm")},
		{name: "3.dcm", body: corpusBytes(t, "ct5n-2062.dcm")},
	}
	for name, first := range map[string]step{
		"cut":       {parts: -1, err: errors.New("connection reset by peer")},
		"too large": {parts: -1, ans: Answer{Status: 413}},
	} {
		t.Run(name, func(t *testing.T) {
			p := archiveFile(t, "set.tar.gz", tarBytes(t, entries, true))
			plan := planOf(t, p)
			o := SendOptions{}
			o.test.wait = (&waits{}).wait
			sent, err := Send(t.Context(), &scriptedStore{steps: []step{first}}, plan, o)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range sent.Results[0] {
				if r.Outcome != Stored {
					t.Errorf("result %+v", r)
				}
			}
			if n := passesOf(t, plan); n != 3 {
				t.Errorf("read %d times, want 3: the scan, the send, the resend", n)
			}
		})
	}
}

// TestArchiveChangedInPlaceIsNotSent guards the send against an entry
// rewritten after the scan in an archive whose size and time of change are as
// the scan saw them: that file is not sent, the others are.
func TestArchiveChangedInPlaceIsNotSent(t *testing.T) {
	entries := []entry{
		{name: "1.dcm", body: corpusBytes(t, "ct2n-6293.dcm")},
		{name: "2.dcm", body: corpusBytes(t, "ct2n-6924.dcm")},
		{name: "3.dcm", body: corpusBytes(t, "ct5n-2062.dcm")},
	}
	// The last byte of the second file's pixels, flipped.
	changed := slices.Clone(entries)
	changed[1].body = slices.Clone(entries[1].body)
	changed[1].body[len(changed[1].body)-1] ^= 0xff
	for name, build := range map[string]func([]entry) []byte{
		"set.zip": func(e []entry) []byte { return storedZip(t, e) },
		"set.tar": func(e []entry) []byte { return tarBytes(t, e, false) },
	} {
		t.Run(name, func(t *testing.T) {
			p := archiveFile(t, name, build(entries))
			before, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			plan := planOf(t, p)
			body := build(changed)
			writeFile(t, p, body)
			if err := os.Chtimes(p, before.ModTime(), before.ModTime()); err != nil {
				t.Fatal(err)
			}
			if int64(len(body)) != before.Size() {
				t.Fatalf("the sizes differ: %d, %d", len(body), before.Size())
			}
			fake := newFakeSTOW(t)
			o := SendOptions{}
			o.test.wait = (&waits{}).wait
			sent, err := Send(t.Context(), fake.store(t), plan, o)
			if err != nil {
				t.Fatal(err)
			}
			want := name + "!1.dcm=stored " + name + "!2.dcm=not_sent " + name + "!3.dcm=stored"
			var got []string
			for j, f := range plan.Studies[0].Files {
				got = append(got, filepath.Base(f.Path)+"="+string(sent.Results[0][j].Outcome))
			}
			if g := strings.Join(got, " "); g != want {
				t.Errorf("outcomes %s, want %s", g, want)
			}
		})
	}
}

// TestArchiveOverlappingEntriesRefused guards against a zip whose central
// directory names one entry's data many times over: a body of empty deflate
// blocks decompresses to nothing, so no bound on decompressed bytes would
// stop the work.
func TestArchiveOverlappingEntriesRefused(t *testing.T) {
	p := archiveFile(t, "o.zip", overlappingZip(200, 1<<20))
	_, err := Scan(t.Context(), []string{p}, ScanOptions{})
	if err == nil || fault.KindOf(err) != fault.Invalid || !strings.Contains(err.Error(), "take more bytes than the archive holds") {
		t.Errorf("many records of one body: %v", err)
	}
	// Two records of a short body: their sizes add to less than the file,
	// so only where they lie tells.
	p = archiveFile(t, "two.zip", overlappingZip(2, 10))
	_, err = Scan(t.Context(), []string{p}, ScanOptions{})
	if err == nil || !strings.Contains(err.Error(), "overlaps that of the entry") {
		t.Errorf("two records of one body: %v", err)
	}
}

// TestZipDirectoryCountedBeforeItIsRead guards the check of a central
// directory ahead of archive/zip, which would hold all of it: an end record
// that understates the count in the low 16 bits archive/zip compares is
// still refused, by the headers themselves.
func TestZipDirectoryCountedBeforeItIsRead(t *testing.T) {
	b := zipBytes(t, []entry{{name: "1"}, {name: "2"}, {name: "3"}})
	end := len(b) - zipDirEndLen
	b[end+8], b[end+10] = 1, 1
	err := checkZipDirectory(bytes.NewReader(b), int64(len(b)), archiveLimits{entries: 2}.withDefaults())
	var bound *zipBound
	if !errors.As(err, &bound) || !strings.Contains(bound.why, "more than 2 entries") {
		t.Errorf("%v", err)
	}
}

// TestStreamAtHoldsTheStartAndTheTail guards the reader the header is read
// through: it reads forward and looks back within what it holds, never more,
// and says so when asked for bytes it let go.
func TestStreamAtHoldsTheStartAndTheTail(t *testing.T) {
	data := make([]byte, keptHead+4*keptTail)
	for i := range data {
		data[i] = byte(i % 251)
	}
	s := &streamAt{ctx: t.Context(), r: bytes.NewReader(data)}
	read := func(off, n int) error {
		p := make([]byte, n)
		if _, err := s.ReadAt(p, int64(off)); err != nil {
			return err
		}
		if !bytes.Equal(p, data[off:off+n]) {
			t.Errorf("at %d: other bytes", off)
		}
		return nil
	}
	for _, off := range []int{0, 1000, keptHead - 10, keptHead + 3*keptTail, keptHead + 3*keptTail - 100, 0} {
		if err := read(off, 64); err != nil {
			t.Errorf("at %d: %v", off, err)
		}
	}
	if err := read(keptHead+10, 64); !errors.Is(err, errDropped) {
		t.Errorf("bytes let go: %v", err)
	}
	if len(s.head) > keptHead+len(s.buf) || len(s.tail) > 2*keptTail+len(s.buf) {
		t.Errorf("holds %d and %d bytes", len(s.head), len(s.tail))
	}
	if err := read(len(data)-10, 64); !errors.Is(err, io.EOF) {
		t.Errorf("past the end: %v", err)
	}
}
