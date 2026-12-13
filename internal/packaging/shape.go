// SPDX-License-Identifier: Apache-2.0

package packaging

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/mediaset"
	"github.com/amrshadid/nopacs/internal/pack"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// MinPartBytes is the least a part's bound may be: below it a single large
// instance would be a part of its own anyway and the cut would only add
// archives.
const MinPartBytes = 64 << 20

// MaxPartMembers is the most members one part holds (tenant.MaxPartMembers,
// which the port enforces on the rows it stores).
const MaxPartMembers = tenant.MaxPartMembers

// Shape is what fixes a package's archive besides its members: with the
// members, the same Shape gives the same bytes on every build.
type Shape struct {
	// ID is the package's id, the folder name inside the archive.
	ID string
	// Format and Layout are the container and how the members sit in it.
	Format tenant.PackageFormat
	Layout tenant.PackageLayout
	// Metadata is the table of instances the archive carries beside the files.
	Metadata tenant.PackageMetadata
	// PartBytes is the bound of a part; zero for one part.
	PartBytes int64
	// FixedTime is the time every header carries.
	FixedTime time.Time
	// SafePathVersion is the version of the path-safety rules the member
	// paths were made with: the tag names it, so a package stored under an
	// older version keeps the tag it was made with after an upgrade. Zero is
	// the current version (pack.SafePathVersion).
	SafePathVersion int
}

// packFormat returns the container's format.
func (s Shape) packFormat() pack.Format {
	if s.Format == tenant.PackageZip {
		return pack.Zip
	}
	return pack.Tar
}

// Wrap returns what turns one part's payload into the members of its
// archive, as it is cut: the layout's own files, and none of the computed
// files (WrapWith), whose sizes follow from the part once it is cut. A
// package cut into parts names each part's folder after the package and the
// part, and each bag carries the package's id as its group (RFC 8493 2.2.2);
// a package of one part has neither.
func (s Shape) Wrap() pack.Wrap { return s.WrapWith(nil) }

// WrapWith is Wrap with extra files in every part: the files the archive
// writes itself (the DICOMDIR, the table of instances, the list of what was
// left out). A bag carries them as tag files, listed in its tag manifest, so
// its payload stays the instances; every other layout archives them at the
// folder's top and lists them in its manifest.
func (s Shape) WrapWith(extras []pack.Member) pack.Wrap {
	return func(part []pack.Member, index, count int) ([]pack.Member, error) {
		root := s.ID
		o := pack.BagOptions{Root: root, Time: s.FixedTime}
		if s.PartBytes > 0 {
			root = fmt.Sprintf("%s-part-%d", s.ID, index)
			o = pack.BagOptions{Root: root, Time: s.FixedTime, GroupID: s.ID, Index: index, Count: count}
		}
		if s.Layout == tenant.PackageBagIt {
			o.Tags = extras
			return pack.BagMembers(part, o)
		}
		payload := part
		if len(extras) > 0 {
			payload = append(append(make([]pack.Member, 0, len(extras)+len(part)), extras...), part...)
		}
		return pack.PlainLayout(payload, root)
	}
}

// Container lays out one part, numbered from 1 of count, from its payload and
// the files the archive writes itself.
func (s Shape) Container(payload []pack.Member, index, count int, extras []pack.Member) (*pack.Container, error) {
	ms, err := s.WrapWith(extras)(payload, index, count)
	if err != nil {
		return nil, err
	}
	return pack.NewContainer(s.packFormat(), ms, s.FixedTime)
}

// ExtraMembers returns the files the archive writes itself that belong to
// part (from 0), as members whose bytes are held in memory.
func ExtraMembers(files []tenant.PackageFile, part int) []pack.Member {
	var out []pack.Member
	for _, f := range files {
		if f.Part == part {
			out = append(out, pack.BytesMember(f.Name, f.Content))
		}
	}
	return out
}

// Cut returns the payload members cut into parts, in order: one part when
// PartBytes is zero and the members are at most MaxPartMembers. A part never
// holds more than MaxPartMembers members, whatever PartBytes is.
func (s Shape) Cut(payload []pack.Member) ([][]pack.Member, error) {
	if s.PartBytes <= 0 {
		if len(payload) <= MaxPartMembers {
			return [][]pack.Member{payload}, nil
		}
		var parts [][]pack.Member
		for rest := payload; len(rest) > 0; {
			k := min(len(rest), MaxPartMembers)
			parts = append(parts, rest[:k:k])
			rest = rest[k:]
		}
		return parts, nil
	}
	return pack.SplitPartsMax(s.packFormat(), payload, s.FixedTime, s.PartBytes, MaxPartMembers, s.Wrap())
}

// ETag returns the package's entity tag: a hash of everything that fixes its
// bytes (the shape, the path-safety version, the fixed time and each member's
// path, size and SHA-256 in order), so two builds of one package, however
// far apart or after a restart, carry one tag, and a package whose bytes
// could differ carries another. A client that resumes a download with curl
// -C - or wget -c does not compare bytes, so the tag must change whenever
// the bytes could (RFC 9110 13.1.5).
func (s Shape) ETag(members []tenant.PackageMember, parts int, files []tenant.PackageFile) string {
	h := sha256.New()
	fmt.Fprintf(h, "nopacs-package-v2\n%s\n%s\n%s\n%s\n%d\n%d\n%d\n%d\n%d\n", s.ID, s.Format, s.Layout, s.Metadata, s.PartBytes, s.FixedTime.Unix(), s.safePathVersion(), parts, len(members))
	for _, m := range members {
		fmt.Fprintf(h, "%d %d %s %d %x\n", m.Ord, m.Part, m.Path, m.Size, m.SHA256)
	}
	// The computed files are part of the bytes: a different DICOMDIR or table
	// is another entity (RFC 9110 8.8.1).
	for _, f := range files {
		fmt.Fprintf(h, "file %d %s %x\n", f.Part, f.Name, sha256.Sum256(f.Content))
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// PartTag returns the strong HTTP entity tag of part number n (from 1) of a
// package whose stored tag is etag: quoted (RFC 9110 8.8.3).
func PartTag(etag string, n int) string { return `"` + etag + "-" + strconv.Itoa(n) + `"` }

// Rows makes the rows a package stores from the items, in order: each
// path made from template and the whole set made unique, each size and
// SHA-256 as archived, and the CRC-32 as given by crcs (by SOP Instance
// UID; absent is unknown). The rows are numbered into parts by Cut over the
// same members.
func (s Shape) Rows(items []Item, t Template, crcs map[string]tenant.CRC32) ([]tenant.PackageMember, [][]pack.Member, error) {
	var paths []string
	if s.Layout == tenant.PackageMedia {
		// The File IDs are the paths (PS3.10 8.2, 8.5): numbered in archive
		// order, each from 1 under its parent.
		ids := mediaset.NewIDs()
		paths = make([]string, len(items))
		for i, it := range items {
			paths[i], _ = ids.Assign([4]string{it.Path.Patient, it.Path.Study, it.Path.Series, it.Instance.SOPInstanceUID})
		}
	} else {
		paths = make([]string, len(items))
		for i, it := range items {
			p, err := t.Path(it.Values())
			if err != nil {
				return nil, nil, err
			}
			paths[i] = p
		}
		var reserved []string
		if s.Layout != tenant.PackageBagIt {
			// The manifest and the files the archive writes itself sit at the
			// folder's top, where a member's own path could land.
			reserved = []string{pack.PlainManifest, tenant.PackageFileLeftOut, tenant.PackageFileMetadataCSV, tenant.PackageFileMetadataJSONL}
		}
		paths = pack.UniquePathsAvoiding(reserved, paths)
	}
	payload := make([]pack.Member, len(items))
	for i, it := range items {
		crc := crcs[it.Instance.SOPInstanceUID]
		payload[i] = pack.Member{Path: paths[i], Size: it.Instance.Length, SHA256: it.Instance.ArchivedSHA256, CRC32: crc.Sum, HasCRC32: crc.Known}
	}
	parts, err := s.Cut(payload)
	if err != nil {
		return nil, nil, err
	}
	rows := make([]tenant.PackageMember, 0, len(items))
	for pi, part := range parts {
		for range part {
			i := len(rows)
			rows = append(rows, tenant.PackageMember{Ord: i, Part: pi, SOPInstanceUID: items[i].Instance.SOPInstanceUID, Path: paths[i],
				Size: items[i].Instance.Length, SHA256: items[i].Instance.ArchivedSHA256, CRC32: crcs[items[i].Instance.SOPInstanceUID]})
		}
	}
	return rows, parts, nil
}

// safePathVersion returns the version the tag names.
func (s Shape) safePathVersion() int {
	if s.SafePathVersion > 0 {
		return s.SafePathVersion
	}
	return pack.SafePathVersion
}
