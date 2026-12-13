// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"encoding/binary"
	"fmt"
	"time"
)

// Sizes of the fixed parts of a ZIP (PKWARE APPNOTE 4.3.7, 4.3.12, 4.3.14,
// 4.3.15, 4.3.16).
const (
	zipLocalLen    = 30
	zipCentralLen  = 46
	zipEndLen      = 22
	zip64EndLen    = 56
	zip64LocLen    = 20
	zip64CentralEx = 28 // id and size (4) plus three 8-byte fields
	zip64LocalEx   = 20 // id and size (4) plus two 8-byte fields

	zipMax32  = 1<<32 - 1 // a 32-bit field holding this says "see the ZIP64 extra" (APPNOTE 4.5.3)
	zipMax16  = 1<<16 - 1
	zipUTF8   = 0x800 // general purpose bit 11: names are UTF-8 (APPNOTE 4.4.4)
	zipV20    = 20
	zipV45    = 45
	zipUnix   = 3 // "version made by" host: Unix, so the mode in the external attributes is read
	zipExtra1 = 0x0001
)

// layoutZip places each member as local header and content, then one central
// directory entry per member, then the ZIP64 end records when needed and the
// end record. The layout equals what archive/zip's CreateRaw writes for the
// same headers (stored, bit 3 clear, CRC and sizes in the local header), with
// the one difference described at zipLocal.
func (c *Container) layoutZip() error {
	for _, m := range c.members {
		if !m.HasCRC32 {
			return fmt.Errorf("pack: zip member %q has no CRC-32", m.Path)
		}
		if len(m.Path) > zipMax16 {
			return fmt.Errorf("pack: zip member name of %d bytes is too long", len(m.Path))
		}
	}
	c.localOff = make([]int64, len(c.members))
	for i, m := range c.members {
		c.localOff[i] = c.size
		c.add(segHeader, i, c.zipLocalLen(m))
		c.add(segData, i, m.Size)
	}
	c.cdStart = c.size
	for i := range c.members {
		c.add(segCentral, i, c.zipCentralLen(i))
	}
	c.cdSize = c.size - c.cdStart
	c.zip64End = len(c.members) >= zipMax16 || c.cdSize >= zipMax32 || c.cdStart >= zipMax32
	tail := int64(zipEndLen)
	if c.zip64End {
		tail += zip64EndLen + zip64LocLen
	}
	c.add(segTail, -1, tail)
	return nil
}

func (c *Container) zipLocalLen(m Member) int64 {
	n := int64(zipLocalLen + len(m.Path))
	if m.Size >= zipMax32 {
		n += zip64LocalEx
	}
	return n
}

// zipEntry64 says whether entry i needs the ZIP64 extra in its central entry:
// a size or the local header's offset does not fit 32 bits (APPNOTE 4.5.3).
func (c *Container) zipEntry64(i int) bool {
	return c.members[i].Size >= zipMax32 || c.localOff[i] >= zipMax32
}

func (c *Container) zipCentralLen(i int) int64 {
	n := int64(zipCentralLen + len(c.members[i].Path))
	if c.zipEntry64(i) {
		n += zip64CentralEx
	}
	return n
}

// dosTime returns the MS-DOS date and time fields of t (APPNOTE 4.4.6), in
// UTC, to two seconds.
func dosTime(t time.Time) (date, tm uint16) {
	t = t.UTC()
	date = u16(t.Year()-1980)<<9 | u16(int(t.Month()))<<5 | u16(t.Day())
	tm = u16(t.Hour())<<11 | u16(t.Minute())<<5 | u16(t.Second()/2)
	return date, tm
}

// zipVersion is the version needed to extract: 4.5 when the entry uses ZIP64
// extensions (APPNOTE 4.4.3), else 2.0 (stored, no features).
func zipVersion(zip64 bool) uint16 {
	if zip64 {
		return zipV45
	}
	return zipV20
}

// zipLocal returns the local file header of member i (APPNOTE 4.3.7).
//
// For a member of 4 GiB or more the 32-bit size fields hold 0xFFFFFFFF and
// the header carries a ZIP64 extra with both sizes, as APPNOTE 4.5.3 requires
// of a local header ("MUST include both"). archive/zip's CreateRaw writes the
// 0xFFFFFFFF but no extra there, which a reader that walks the file from the
// front cannot resolve; readers that start from the central directory, as
// unzip, Python's zipfile and Go's reader do, accept either. The extra costs
// 20 bytes and is part of Size.
func (c *Container) zipLocal(i int) []byte {
	m := c.members[i]
	z := m.Size >= zipMax32
	b := make([]byte, c.zipLocalLen(m))
	date, tm := dosTime(c.mtime)
	le := binary.LittleEndian
	le.PutUint32(b[0:], 0x04034b50)
	le.PutUint16(b[4:], zipVersion(z))
	le.PutUint16(b[6:], zipUTF8)
	le.PutUint16(b[8:], 0) // method 0: stored
	le.PutUint16(b[10:], tm)
	le.PutUint16(b[12:], date)
	le.PutUint32(b[14:], m.CRC32)
	size32 := u32(m.Size)
	extra := 0
	if z {
		size32 = zipMax32
		extra = zip64LocalEx
	}
	le.PutUint32(b[18:], size32) // compressed
	le.PutUint32(b[22:], size32) // uncompressed
	le.PutUint16(b[26:], u16(len(m.Path)))
	le.PutUint16(b[28:], u16(extra))
	n := copy(b[zipLocalLen:], m.Path)
	if z {
		e := b[zipLocalLen+n:]
		le.PutUint16(e[0:], zipExtra1)
		le.PutUint16(e[2:], 16)
		le.PutUint64(e[4:], u64(m.Size)) // uncompressed first (APPNOTE 4.5.3)
		le.PutUint64(e[12:], u64(m.Size))
	}
	return b
}

// zipCentral returns central directory entry i (APPNOTE 4.3.12). The external
// attributes carry mode 0100644 for a Unix host so an extractor that honors
// modes creates 0644 files.
func (c *Container) zipCentral(i int) []byte {
	m := c.members[i]
	z := c.zipEntry64(i)
	b := make([]byte, c.zipCentralLen(i))
	date, tm := dosTime(c.mtime)
	le := binary.LittleEndian
	le.PutUint32(b[0:], 0x02014b50)
	le.PutUint16(b[4:], zipUnix<<8|zipVersion(z))
	le.PutUint16(b[6:], zipVersion(z))
	le.PutUint16(b[8:], zipUTF8)
	le.PutUint16(b[10:], 0)
	le.PutUint16(b[12:], tm)
	le.PutUint16(b[14:], date)
	le.PutUint32(b[16:], m.CRC32)
	size32 := u32(m.Size)
	extra := 0
	if z {
		size32 = zipMax32
		extra = zip64CentralEx
	}
	le.PutUint32(b[20:], size32)
	le.PutUint32(b[24:], size32)
	le.PutUint16(b[28:], u16(len(m.Path)))
	le.PutUint16(b[30:], u16(extra))
	// 32: comment length 0; 34: disk 0; 36: internal attributes 0
	le.PutUint32(b[38:], 0o100644<<16)
	off := c.localOff[i]
	if off > zipMax32 {
		le.PutUint32(b[42:], zipMax32)
	} else {
		le.PutUint32(b[42:], u32(off))
	}
	n := copy(b[zipCentralLen:], m.Path)
	if z {
		e := b[zipCentralLen+n:]
		le.PutUint16(e[0:], zipExtra1)
		le.PutUint16(e[2:], 24)
		le.PutUint64(e[4:], u64(m.Size))
		le.PutUint64(e[12:], u64(m.Size))
		le.PutUint64(e[20:], u64(off))
	}
	return b
}

// zipTail returns the ZIP64 end of central directory record and locator when
// the entry count, the directory's size or its offset overflow the end
// record's fields (APPNOTE 4.3.14, 4.3.15), then the end record (4.3.16),
// whose overflowing fields hold all ones.
func (c *Container) zipTail() []byte {
	le := binary.LittleEndian
	records, size, off := int64(len(c.members)), c.cdSize, c.cdStart
	var b []byte
	if c.zip64End {
		b = make([]byte, zip64EndLen+zip64LocLen)
		le.PutUint32(b[0:], 0x06064b50)
		le.PutUint64(b[4:], zip64EndLen-12)
		le.PutUint16(b[12:], zipV45)
		le.PutUint16(b[14:], zipV45)
		// 16, 20: disk numbers 0
		le.PutUint64(b[24:], u64(records))
		le.PutUint64(b[32:], u64(records))
		le.PutUint64(b[40:], u64(size))
		le.PutUint64(b[48:], u64(off))
		le.PutUint32(b[56:], 0x07064b50)
		// 60: disk with the ZIP64 end record 0
		le.PutUint64(b[64:], u64(c.cdStart+c.cdSize))
		le.PutUint32(b[72:], 1)
		records, size, off = zipMax16, zipMax32, zipMax32
	}
	e := make([]byte, zipEndLen)
	le.PutUint32(e[0:], 0x06054b50)
	le.PutUint16(e[8:], u16(int(records)))
	le.PutUint16(e[10:], u16(int(records)))
	le.PutUint32(e[12:], u32(size))
	le.PutUint32(e[16:], u32(off))
	return append(b, e...)
}

// The three conversions below are of values the layout has already bounded:
// a name is at most 65535 bytes (checked when the layout is made), an extra
// field is at most 28, and sizes and offsets are non-negative.

func u16(n int) uint16 { return uint16(n) } //nolint:gosec // G115: bounded by the layout's checks.

func u32(n int64) uint32 { return uint32(n) } //nolint:gosec // G115: used only below 2^32 or after a clamp.

func u64(n int64) uint64 { return uint64(n) } //nolint:gosec // G115: sizes and offsets are non-negative.
