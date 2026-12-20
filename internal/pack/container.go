// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"fmt"
	"time"
)

// Format names a container.
type Format int

const (
	// Tar is a POSIX pax (USTAR where the name and size fit) archive without
	// compression, ending in two zero blocks and no padding to a record.
	Tar Format = iota + 1
	// Zip is a ZIP archive of stored entries, ZIP64 where sizes, offsets or
	// the entry count need it.
	Zip
)

// String returns the format's name.
func (f Format) String() string {
	switch f {
	case Tar:
		return "tar"
	case Zip:
		return "zip"
	}
	return fmt.Sprintf("format(%d)", int(f))
}

// segKind is what one stretch of the virtual archive holds.
type segKind uint8

const (
	segHeader  segKind = iota // a tar header (with its pax block) or a ZIP local header
	segData                   // the bytes of one member
	segZeros                  // padding or the tar end blocks
	segCentral                // one ZIP central directory entry
	segTail                   // the ZIP64 end records and the end record
)

// segment is a stretch [off, off+n) of the archive. idx names the member.
type segment struct {
	off, n int64
	kind   segKind
	idx    int
}

// Container is the layout of one archive: where every header, member and
// trailer lies. It holds no member bytes and is safe for concurrent use; each
// reader is made by NewReader.
type Container struct {
	format  Format
	members []Member
	mtime   time.Time // truncated to the second; ZIP stores it at two seconds
	segs    []segment
	size    int64

	// ZIP only.
	localOff []int64 // offset of each entry's local header
	cdStart  int64
	cdSize   int64
	zip64End bool
}

// NewContainer lays out members, in the order given, as an archive of the
// given format. modTime is stored as every entry's modification time
// (truncated as the format stores it, in UTC) so the bytes do not depend on
// when the archive is built; it must fall in 1980 to 2107, the range a ZIP
// date holds. Files get mode 0644, owner 0, no owner names, and no directory
// entries are written: tar and ZIP extractors create the directories a path
// names.
func NewContainer(format Format, members []Member, modTime time.Time) (*Container, error) {
	t := modTime.UTC()
	if y := t.Year(); y < 1980 || y > 2107 {
		return nil, fmt.Errorf("pack: modification time %s is outside 1980 to 2107", t.Format(time.RFC3339))
	}
	c := &Container{format: format, members: members, mtime: time.Unix(t.Unix(), 0).UTC()}
	for _, m := range members {
		if err := m.validate(); err != nil {
			return nil, err
		}
	}
	var err error
	switch format {
	case Tar:
		err = c.layoutTar()
	case Zip:
		err = c.layoutZip()
	default:
		err = fmt.Errorf("pack: unknown format %d", int(format))
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

// Size is the exact length of the archive in bytes, known without reading a
// member.
func (c *Container) Size() int64 { return c.size }

// MemBytes estimates the memory the layout keeps while it is held: its
// segments, its members with their paths, the ZIP offsets, and the content
// of every member made by BytesMember (a bag's or a file-set's computed
// files), which the layout keeps alive. A cache of layouts bounds itself
// by this sum, since a part of many members, or one with a large computed
// file, costs far more than a small one.
func (c *Container) MemBytes() int64 {
	const (
		// The sizes of a segment and of a Member on a 64-bit build, rounded
		// up, and of the Container's own fields.
		segmentBytes   = 32
		memberBytes    = 96
		containerBytes = 160
		// What a member's Open closure and the values it holds take, at a
		// guess: a few pointers to the source that reads it.
		closureBytes = 64
	)
	n := int64(containerBytes) + int64(cap(c.segs))*segmentBytes + int64(cap(c.localOff))*8
	for _, m := range c.members {
		n += memberBytes + closureBytes + int64(len(m.Path)) + m.held
	}
	return n
}

// Format returns the container's format.
func (c *Container) Format() Format { return c.format }

// add appends a segment of n bytes at the current end.
func (c *Container) add(kind segKind, idx int, n int64) {
	if n == 0 {
		return
	}
	c.segs = append(c.segs, segment{off: c.size, n: n, kind: kind, idx: idx})
	c.size += n
}
