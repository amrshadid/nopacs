// SPDX-License-Identifier: Apache-2.0

package packaging_test

import (
	"context"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/pack"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// fixedTime is the time the parts' tests lay their archives out at.
var fixedTime = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

// content reads a member whose bytes are held in memory.
func content(t *testing.T, m pack.Member) string {
	t.Helper()
	rc, err := m.Open(context.Background(), 0, m.Size)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestEveryPartOfSeveralHasItsOwnFolderAndBag guards a package cut into
// parts by the member bound alone (no byte bound, as a package prepared in
// another transfer syntax always is): each part sits under a folder of its
// own, so the parts extract side by side, each bag names the package as its
// group and its place in it (RFC 8493 2.2.2), and each part of a file-set
// carries its own DICOMDIR under its folder; a package of one part keeps the
// package's id as its folder and says nothing of a group.
func TestEveryPartOfSeveralHasItsOwnFolderAndBag(t *testing.T) {
	t.Parallel()
	payload := make([]pack.Member, packaging.MaxPartMembers+1)
	for i := range payload {
		payload[i] = pack.Member{Path: "f" + strconv.Itoa(i) + ".dcm", Size: 1}
	}
	for _, layout := range []tenant.PackageLayout{tenant.PackagePlain, tenant.PackageBagIt, tenant.PackageMedia} {
		s := packaging.Shape{ID: "pkgid", Format: tenant.PackageTar, Layout: layout, FixedTime: fixedTime}
		parts, err := s.Cut(payload)
		if err != nil {
			t.Fatal(err)
		}
		if len(parts) != 2 {
			t.Fatalf("%s: %d parts, want 2", layout, len(parts))
		}
		var extras []pack.Member
		if layout == tenant.PackageMedia {
			extras = []pack.Member{pack.BytesMember(tenant.PackageFileDICOMDIR, []byte("index"))}
		}
		for i, part := range parts {
			ms, err := s.WrapWith(extras)(part, i+1, len(parts))
			if err != nil {
				t.Fatal(err)
			}
			root := "pkgid-part-" + strconv.Itoa(i+1) + "/"
			byPath := map[string]pack.Member{}
			for _, m := range ms {
				if !strings.HasPrefix(m.Path, root) {
					t.Fatalf("%s part %d: %q is not under %q", layout, i+1, m.Path, root)
				}
				byPath[m.Path] = m
			}
			switch layout {
			case tenant.PackageBagIt:
				info := content(t, byPath[root+"bag-info.txt"])
				want := "Bag-Group-Identifier: pkgid\nBag-Count: " + strconv.Itoa(i+1) + " of 2\n"
				if !strings.HasPrefix(info, want) {
					t.Errorf("part %d's bag-info.txt is %q, want it to start %q", i+1, info, want)
				}
			case tenant.PackageMedia:
				if _, ok := byPath[root+tenant.PackageFileDICOMDIR]; !ok {
					t.Errorf("part %d of a file-set has no DICOMDIR of its own", i+1)
				}
			}
		}
		// One part, not cut: the package's own folder and no group.
		one, err := s.Wrap()(payload[:2], 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range one {
			if !strings.HasPrefix(m.Path, "pkgid/") {
				t.Errorf("%s, one part: %q is not under the package's folder", layout, m.Path)
			}
			if strings.HasSuffix(m.Path, "bag-info.txt") && strings.Contains(content(t, m), "Bag-Count") {
				t.Errorf("a whole bag says it is one of several: %q", content(t, m))
			}
		}
	}
}

// sizedPayload returns n members of sizes and paths that vary, some paths
// past what a ustar header holds, so a tar needs pax blocks for them.
func sizedPayload(n int) []pack.Member {
	out := make([]pack.Member, n)
	for i := range out {
		p := "pat/stu/ser-" + strconv.Itoa(i%7) + "/" + strconv.Itoa(i) + ".dcm"
		if i%5 == 0 {
			p = strings.Repeat("long-folder-name/", 8) + p
		}
		out[i] = pack.Member{Path: p, Size: int64(40_000 + (i*7919)%300_000), SHA256: [32]byte{byte(i)}, CRC32: uint32(i), HasCRC32: true}
	}
	return out
}

// TestCutByBytesKeepsEveryPartWithinTheBound guards the cut that adds up
// what each member adds instead of laying out every candidate: for every
// format and layout, with room kept for the files the archive writes itself,
// every part of more than one member lays out within the bound with those
// files at their largest, no member is lost or moved, and a member larger
// than the bound is a part of its own.
func TestCutByBytesKeepsEveryPartWithinTheBound(t *testing.T) {
	t.Parallel()
	payload := sizedPayload(1500)
	payload = append(payload, pack.Member{Path: "huge.dcm", Size: 3 * packaging.MinPartBytes})
	room := packaging.PartReserve{Files: 2, Fixed: 5000, PerMember: 700}
	for _, format := range []tenant.PackageFormat{tenant.PackageTar, tenant.PackageZip} {
		for _, layout := range []tenant.PackageLayout{tenant.PackagePlain, tenant.PackageBagIt, tenant.PackageMedia} {
			s := packaging.Shape{ID: "pkgid", Format: format, Layout: layout, PartBytes: packaging.MinPartBytes, FixedTime: fixedTime}
			parts, err := s.CutReserving(payload, room)
			if err != nil {
				t.Fatal(err)
			}
			if len(parts) < 3 {
				t.Fatalf("%s %s: %d parts", format, layout, len(parts))
			}
			next := 0
			for i, part := range parts {
				for _, m := range part {
					if m.Path != payload[next].Path {
						t.Fatalf("%s %s: member %d is %q, want %q", format, layout, next, m.Path, payload[next].Path)
					}
					next++
				}
				if len(part) < 2 {
					continue
				}
				// The files at the largest the room allows, as the real
				// ones are at most.
				files := []pack.Member{
					pack.BytesMember(tenant.PackageFileMetadataJSONL, make([]byte, room.Fixed+room.PerMember*int64(len(part)))),
					pack.BytesMember(tenant.PackageFileLeftOut, []byte("x")),
				}
				c, err := s.Container(part, i+1, len(parts), files)
				if err != nil {
					t.Fatal(err)
				}
				if c.Size() > s.PartBytes {
					t.Errorf("%s %s: part %d of %d members lays out in %d bytes, past the bound %d", format, layout, i+1, len(part), c.Size(), s.PartBytes)
				}
			}
			if next != len(payload) {
				t.Errorf("%s %s: the parts hold %d members, want %d", format, layout, next, len(payload))
			}
			if last := parts[len(parts)-1]; len(last) != 1 || last[0].Path != "huge.dcm" {
				t.Errorf("%s %s: the member past the bound is not a part of its own", format, layout)
			}
		}
	}
}

// TestPartsWithTheirFilesStayWithinTheBound guards the bound with the files
// each part carries: cut with the room a package's shape asks for, and cut
// again with more while a part's files carry it past the bound (as a package
// is planned), every part served is within part_bytes with its table of
// instances, however much larger that table is than the first guess.
func TestPartsWithTheirFilesStayWithinTheBound(t *testing.T) {
	t.Parallel()
	payload := sizedPayload(1200)
	s := packaging.Shape{ID: "pkgid", Format: tenant.PackageTar, Layout: tenant.PackagePlain, Metadata: tenant.PackageMetaJSONL,
		PartBytes: packaging.MinPartBytes, FixedTime: fixedTime}
	left := []tenant.PackageLeftOut{{Ref: "pat/stu/ser", Reason: "1 instance(s): left out"}}
	// The table's rows here are three times the first guess.
	filesOf := func(parts [][]pack.Member) []tenant.PackageFile {
		var out []tenant.PackageFile
		for i, part := range parts {
			out = append(out,
				tenant.PackageFile{Part: i, Name: tenant.PackageFileMetadataJSONL, Content: []byte(strings.Repeat("r", 3000*len(part)))},
				tenant.PackageFile{Part: i, Name: tenant.PackageFileLeftOut, Content: packaging.LeftOutText(left)})
		}
		return out
	}
	room := packaging.RoomFor(s, left)
	var parts [][]pack.Member
	var files []tenant.PackageFile
	for attempt := 1; ; attempt++ {
		var err error
		if parts, err = s.CutReserving(payload, room); err != nil {
			t.Fatal(err)
		}
		files = filesOf(parts)
		more, over, err := packaging.RoomNeeded(s, parts, files, room)
		if err != nil {
			t.Fatal(err)
		}
		if !over {
			break
		}
		if attempt == packaging.MaxCuts {
			t.Fatalf("the parts' files still pass the bound after %d cuts", attempt)
		}
		room = more
	}
	for i, part := range parts {
		c, err := s.Container(part, i+1, len(parts), packaging.ExtraMembers(files, i))
		if err != nil {
			t.Fatal(err)
		}
		if len(part) > 1 && c.Size() > s.PartBytes {
			t.Errorf("part %d of %d members is %d bytes with its files, past the bound %d", i+1, len(part), c.Size(), s.PartBytes)
		}
	}
}
