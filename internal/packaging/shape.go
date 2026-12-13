// SPDX-License-Identifier: Apache-2.0

package packaging

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"time"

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
// archive. A package cut into parts names each part's folder after the
// package and the part, and each bag carries the package's id as its group
// (RFC 8493 2.2.2); a package of one part has neither.
func (s Shape) Wrap() pack.Wrap {
	return func(part []pack.Member, index, count int) ([]pack.Member, error) {
		root := s.ID
		o := pack.BagOptions{Root: root, Time: s.FixedTime}
		if s.PartBytes > 0 {
			root = fmt.Sprintf("%s-part-%d", s.ID, index)
			o = pack.BagOptions{Root: root, Time: s.FixedTime, GroupID: s.ID, Index: index, Count: count}
		}
		if s.Layout == tenant.PackageBagIt {
			return pack.BagMembers(part, o)
		}
		return pack.PlainLayout(part, root)
	}
}

// Container lays out one part, numbered from 1 of count, from its payload.
func (s Shape) Container(payload []pack.Member, index, count int) (*pack.Container, error) {
	ms, err := s.Wrap()(payload, index, count)
	if err != nil {
		return nil, err
	}
	return pack.NewContainer(s.packFormat(), ms, s.FixedTime)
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
func (s Shape) ETag(members []tenant.PackageMember, parts int) string {
	h := sha256.New()
	fmt.Fprintf(h, "nopacs-package-v1\n%s\n%s\n%s\n%d\n%d\n%d\n%d\n%d\n", s.ID, s.Format, s.Layout, s.PartBytes, s.FixedTime.Unix(), s.safePathVersion(), parts, len(members))
	for _, m := range members {
		fmt.Fprintf(h, "%d %d %s %d %x\n", m.Ord, m.Part, m.Path, m.Size, m.SHA256)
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
	paths := make([]string, len(items))
	for i, it := range items {
		p, err := t.Path(it.Values())
		if err != nil {
			return nil, nil, err
		}
		paths[i] = p
	}
	var reserved []string
	if s.Layout != tenant.PackageBagIt {
		reserved = []string{pack.PlainManifest}
	}
	paths = pack.UniquePathsAvoiding(reserved, paths)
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
