// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"archive/tar"
	"bytes"
	"fmt"
)

// tarBlock is the unit of a tar archive (POSIX.1-2001 pax, ustar format).
const tarBlock = 512

// layoutTar places each member as header, content, padding to a block, and
// ends with the two zero blocks that close an archive.
func (c *Container) layoutTar() error {
	for i, m := range c.members {
		h, err := c.tarHeader(i)
		if err != nil {
			return err
		}
		c.add(segHeader, i, int64(len(h)))
		c.add(segData, i, m.Size)
		c.add(segZeros, i, (tarBlock-m.Size%tarBlock)%tarBlock)
	}
	c.add(segZeros, -1, 2*tarBlock)
	return nil
}

// tarHeader returns the bytes before member i's content: its header block,
// preceded by a pax extended header when the name is not ASCII or does not
// fit ustar's name and prefix fields, or the size exceeds 8 GiB minus one
// (POSIX pax: path and size records; ustar holds 11 octal digits of size).
// Go's writer chooses the format and makes the bytes, so they are the
// standard ones: the header is written into a buffer and the content, which
// the writer would pad and check, is left out.
func (c *Container) tarHeader(i int) ([]byte, error) {
	m := c.members[i]
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	err := tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg,
		Name:     m.Path,
		Size:     m.Size,
		Mode:     0o644,
		ModTime:  c.mtime,
	})
	if err != nil {
		return nil, fmt.Errorf("pack: tar header for %q: %w", m.Path, err)
	}
	return buf.Bytes(), nil
}
