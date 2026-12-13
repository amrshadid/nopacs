// SPDX-License-Identifier: Apache-2.0

package pack

import "time"

// EncodingVersion identifies the bytes NewContainer writes around the members
// it is given: the tar and ZIP headers, the padding and the end records. A
// package's entity tag names it, so a change of any of those bytes for the
// same members, however small, gives every package another tag and a client
// resuming a download never joins bytes of two encodings (RFC 9110 8.8.1).
// Any change to what layoutTar, layoutZip or their headers write needs a new
// value here.
const EncodingVersion = 1

// What ustar's header holds without a pax block (POSIX.1-2001 ustar: a name
// of 100 bytes, a size of 11 octal digits).
const (
	tarUstarNameLen = 100
	tarUstarMaxSize = 1<<33 - 1
)

// EntryBytes returns the most bytes an entry of path and size takes in an
// archive of format f, so a part can be cut by adding them up instead of
// laying out every candidate: for a tar its header (with the pax block a long
// name or a large size needs), its content and its padding to a block; for a
// ZIP its local header, its content and its central directory entry, with the
// ZIP64 extras the size needs, and those an offset at or past 4 GiB needs
// when far is set (the caller cannot know the offset before the layout, and
// says whether it may be that far). The sum over a part's entries, with
// EndBytes, is never below the archive's Size.
func EntryBytes(f Format, path string, size int64, far bool, modTime time.Time) (int64, error) {
	if err := (Member{Path: path, Size: size}).validate(); err != nil {
		return 0, err
	}
	switch f {
	case Zip:
		m := Member{Path: path, Size: size}
		c := &Container{members: []Member{m}, localOff: []int64{0}}
		if far {
			c.localOff[0] = zipMax32
		}
		return c.zipLocalLen(m) + size + c.zipCentralLen(0), nil
	default:
		h, err := tarHeaderLen(path, size, modTime)
		if err != nil {
			return 0, err
		}
		return h + size + (tarBlock-size%tarBlock)%tarBlock, nil
	}
}

// EndBytes returns the most bytes the end of an archive of format f takes
// beside its entries: the tar's two zero blocks, or the ZIP's end record with
// the ZIP64 end record and locator, which a large archive adds.
func EndBytes(f Format) int64 {
	if f == Zip {
		return zipEndLen + zip64EndLen + zip64LocLen
	}
	return 2 * tarBlock
}

// PaddingBytes returns the most padding one entry adds after its content:
// a tar pads each to a block; a ZIP pads nothing.
func PaddingBytes(f Format) int64 {
	if f == Zip {
		return 0
	}
	return tarBlock - 1
}

// tarHeaderLen returns the length of the bytes before a member's content, as
// tarHeader writes them: one block when the name is ASCII and fits ustar's
// name field and the size fits its size field, which is every path SafePath
// makes under a short root; the writer's own answer otherwise.
func tarHeaderLen(path string, size int64, modTime time.Time) (int64, error) {
	if len(path) <= tarUstarNameLen && size <= tarUstarMaxSize && ascii(path) {
		return tarBlock, nil
	}
	c := &Container{members: []Member{{Path: path, Size: size}}, mtime: time.Unix(modTime.UTC().Unix(), 0).UTC()}
	h, err := c.tarHeader(0)
	if err != nil {
		return 0, err
	}
	return int64(len(h)), nil
}

// ascii reports whether s holds only ASCII characters other than NUL.
func ascii(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == 0 || s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// PlainManifestLine returns the bytes a member of path adds to a plain
// archive's manifest (PlainLayout).
func PlainManifestLine(path string) int64 {
	return int64(len(sumEscapePrefix(path)) + 64 + 2 + len(sumEscape(path)) + 1)
}

// BagManifestLine returns the bytes a payload member of path adds to a bag's
// manifest (BagMembers).
func BagManifestLine(path string) int64 {
	return int64(64 + 2 + len(bagPath("data/"+path)) + 1)
}
