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
// package of several parts, or one cut by a byte bound, names each part's
// folder after the package and the part, and each bag carries the package's
// id as its group with its place in it (RFC 8493 2.2.2), so the parts of one
// package extract side by side and a reader tells a bag that is one of
// several from a whole one; a package of one part that was not cut has
// neither.
func (s Shape) Wrap() pack.Wrap { return s.WrapWith(nil) }

// partRoot returns the folder of part index of count.
func (s Shape) partRoot(index, count int) (string, bool) {
	if s.PartBytes > 0 || count > 1 {
		return fmt.Sprintf("%s-part-%d", s.ID, index), true
	}
	return s.ID, false
}

// WrapWith is Wrap with extra files in every part: the files the archive
// writes itself (the DICOMDIR, the table of instances, the list of what was
// left out). A bag carries them as tag files, listed in its tag manifest, so
// its payload stays the instances; every other layout archives them at the
// folder's top and lists them in its manifest. With the media layout each
// part is so a whole DICOM file-set under its own folder, with its own
// DICOMDIR (PS3.10 8.1).
func (s Shape) WrapWith(extras []pack.Member) pack.Wrap {
	return func(part []pack.Member, index, count int) ([]pack.Member, error) {
		root, several := s.partRoot(index, count)
		o := pack.BagOptions{Root: root, Time: s.FixedTime}
		if several {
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

// PartReserve is the room every part keeps for the files the archive writes
// itself (the DICOMDIR, the table of instances, the list of what was left
// out), which are made only once the part is cut: Files of them, whose
// content is at most Fixed bytes plus PerMember bytes for each member of the
// part. Cut keeps each part's archive within PartBytes with that room
// counted, so the files added later do not carry a part past its bound. The
// zero value keeps no room.
type PartReserve struct {
	Files            int
	Fixed, PerMember int64
}

// room returns the stand-ins of the files a part of n members carries: as
// many as r.Files, named as long as the longest such file, the first as
// large as their content may be with the padding each adds.
func (s Shape) room(r PartReserve, n int) []pack.Member {
	if r.Files <= 0 {
		return nil
	}
	name := ""
	for _, f := range []string{tenant.PackageFileDICOMDIR, tenant.PackageFileMetadataCSV, tenant.PackageFileMetadataJSONL, tenant.PackageFileLeftOut, tenant.PackageFileDataset} {
		if len(f) > len(name) {
			name = f
		}
	}
	out := make([]pack.Member, r.Files)
	for i := range out {
		// Distinct names, as long as the longest real one: a bag refuses
		// two tag files of one name only by its own names, but a stand-in
		// must measure as the real file it stands for.
		out[i] = pack.Member{Path: fmt.Sprintf("%0*d", len(name), i), HasCRC32: true}
	}
	out[0].Size = r.Fixed + r.PerMember*int64(n) + int64(r.Files)*pack.PaddingBytes(s.packFormat())
	return out
}

// Cut returns the payload members cut into parts, in order: one part when
// PartBytes is zero and the members are at most MaxPartMembers. A part never
// holds more than MaxPartMembers members, whatever PartBytes is.
func (s Shape) Cut(payload []pack.Member) ([][]pack.Member, error) {
	return s.CutReserving(payload, PartReserve{})
}

// CutReserving is Cut with room kept in every part for the files the archive
// writes itself. A part cut by bytes is filled while the sum of what each
// member adds to its archive (pack.EntryBytes, its manifest line and its
// share of the room) stays within the bound: one pass over the members, then
// one layout of each part to confirm it, never a layout of every candidate.
// A part whose layout passes the bound anyway (a sum that was not an upper
// bound) is cut again by laying out candidates, which is slow and exact.
func (s Shape) CutReserving(payload []pack.Member, r PartReserve) ([][]pack.Member, error) {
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
	if len(payload) == 0 {
		return nil, nil
	}
	parts, err := s.cutBySum(payload, r)
	if err != nil {
		return nil, err
	}
	for i, part := range parts {
		if len(part) < 2 {
			continue
		}
		c, err := s.Container(part, i+1, len(parts), s.room(r, len(part)))
		if err != nil {
			return nil, err
		}
		if c.Size() > s.PartBytes {
			return pack.SplitPartsMax(s.packFormat(), payload, s.FixedTime, s.PartBytes, MaxPartMembers,
				func(part []pack.Member, index, count int) ([]pack.Member, error) {
					return s.WrapWith(s.room(r, len(part)))(part, index, count)
				})
		}
	}
	return parts, nil
}

// cutBySum cuts payload by adding up an upper bound of what each member adds
// to its part's archive, starting from an upper bound of what a part holds
// besides its members.
func (s Shape) cutBySum(payload []pack.Member, r PartReserve) ([][]pack.Member, error) {
	format := s.packFormat()
	// The widest numbering: a part's folder and bag-info hold its place and
	// the count, which are never longer than this.
	upper := len(payload)
	empty, err := s.Container(nil, upper, upper, s.room(r, 0))
	if err != nil {
		return nil, err
	}
	layoutFiles := 1 // the plain manifest
	if s.Layout == tenant.PackageBagIt {
		layoutFiles = 4 // bagit.txt, bag-info.txt and the two manifests
	}
	// What grows with the members besides their own entries: each generated
	// file's padding, the digits of Payload-Oxum (at most 19 for the bytes
	// and 7 for the count) and the end records a large ZIP adds.
	base := empty.Size() + int64(layoutFiles+r.Files)*pack.PaddingBytes(format) + 32 + pack.EndBytes(format)
	root, _ := s.partRoot(upper, upper)
	prefix := root + "/"
	if s.Layout == tenant.PackageBagIt {
		prefix += "data/"
	}
	cost := func(m pack.Member, sum int64) (int64, error) {
		// An entry may start past 4 GiB, and need ZIP64 extras, only when
		// what comes before it may reach there.
		n, err := pack.EntryBytes(format, prefix+m.Path, m.Size, sum >= 1<<32-1, s.FixedTime)
		if err != nil {
			return 0, err
		}
		if s.Layout == tenant.PackageBagIt {
			n += pack.BagManifestLine(m.Path)
		} else {
			n += pack.PlainManifestLine(m.Path)
		}
		return n + r.PerMember, nil
	}
	var parts [][]pack.Member
	start, sum := 0, base
	for i, m := range payload {
		c, err := cost(m, sum)
		if err != nil {
			return nil, err
		}
		if n := i - start; n > 0 && (sum+c > s.PartBytes || n >= MaxPartMembers) {
			parts = append(parts, payload[start:i:i])
			start, sum = i, base
			if c, err = cost(m, sum); err != nil {
				return nil, err
			}
		}
		sum += c
	}
	return append(parts, payload[start:len(payload):len(payload)]), nil
}

// ETag returns the package's entity tag: a hash of everything that fixes its
// bytes (the shape, the path-safety version, the container encoding, the
// fixed time and each member's path, size and SHA-256 in order), so two
// builds of one package, however far apart or after a restart, carry one
// tag, and a package whose bytes could differ carries another. A client that
// resumes a download with curl -C - or wget -c does not compare bytes, so the
// tag must change whenever the bytes could (RFC 9110 13.1.5).
func (s Shape) ETag(members []tenant.PackageMember, parts int, files []tenant.PackageFile) string {
	h := sha256.New()
	// v3: a package of several parts names each part's folder and bag, cut
	// by bytes or not.
	fmt.Fprintf(h, "nopacs-package-v3\n%s\n%s\n%s\n%s\n%d\n%d\n%d\n%d\n%d\n%d\n", s.ID, s.Format, s.Layout, s.Metadata, s.PartBytes, s.FixedTime.Unix(),
		s.safePathVersion(), pack.EncodingVersion, parts, len(members))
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
// UID; absent is unknown). The rows are numbered into parts by CutReserving
// over the same members, with room kept for the files the archive writes
// itself.
func (s Shape) Rows(items []Item, t Template, crcs map[string]tenant.CRC32, room PartReserve) ([]tenant.PackageMember, [][]pack.Member, error) {
	var paths []string
	// The paths follow the rules the package names, so the stored version and
	// the stored paths always agree.
	rules := pack.PathRules(s.safePathVersion())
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
			p, err := t.PathUnder(rules, it.Values())
			if err != nil {
				return nil, nil, err
			}
			paths[i] = p
		}
		var reserved []string
		if s.Layout != tenant.PackageBagIt {
			// The manifest and the files the archive writes itself sit at the
			// folder's top, where a member's own path could land.
			reserved = []string{pack.PlainManifest, tenant.PackageFileLeftOut, tenant.PackageFileMetadataCSV, tenant.PackageFileMetadataJSONL, tenant.PackageFileDataset}
		}
		paths = rules.UniqueAvoiding(reserved, paths)
	}
	payload := make([]pack.Member, len(items))
	for i, it := range items {
		crc := crcs[it.Instance.SOPInstanceUID]
		payload[i] = pack.Member{Path: paths[i], Size: it.Instance.Length, SHA256: it.Instance.ArchivedSHA256, CRC32: crc.Sum, HasCRC32: crc.Known}
	}
	parts, err := s.CutReserving(payload, room)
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
