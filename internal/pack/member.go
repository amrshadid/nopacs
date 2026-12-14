// SPDX-License-Identifier: Apache-2.0

// Package pack builds a download package: a frozen, ordered set of files
// served as one tar or ZIP whose every byte is fixed before any byte is read.
// The size is an exact function of the names and sizes, so a Content-Length
// can be sent at once; the bytes are the same on every run, so an HTTP Range
// request resumes an interrupted download; and the reader is an
// io.ReadSeeker over a virtual archive, so net/http.ServeContent can serve it
// with member bytes fetched from a storage only for the range asked.
//
// Nothing here compresses: DICOM pixel data barely shrinks and compression
// would make offsets depend on the content.
package pack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"hash/crc32"
	"io"
)

// Member is one file of the archive.
type Member struct {
	// Path is the path inside the archive, already made safe (SafePath),
	// with "/" separators, no leading "/" and no trailing "/".
	Path string
	// Size is the content length in bytes.
	Size int64
	// SHA256 is the digest of the content; the bag and plain manifests list it.
	SHA256 [sha256.Size]byte
	// CRC32 is the IEEE CRC-32 of the content, meaningful only when HasCRC32.
	CRC32 uint32
	// HasCRC32 says CRC32 is known. A ZIP stores it in the local header
	// (APPNOTE 4.4.7), so a ZIP cannot be built without it.
	HasCRC32 bool
	// Open returns the bytes [offset, offset+length) of the content. The
	// returned reader may deliver fewer bytes only by failing.
	Open func(ctx context.Context, offset, length int64) (io.ReadCloser, error)

	// held is the bytes of content the member keeps in memory: its whole
	// size for one BytesMember made, zero for one read from elsewhere.
	held int64
}

// BytesMember makes a Member whose content is held in memory, with its
// SHA-256 and CRC-32 computed. The bag and manifest files are made this way,
// so their sizes are known before anything is served.
func BytesMember(path string, content []byte) Member {
	return Member{
		Path:     path,
		Size:     int64(len(content)),
		SHA256:   sha256.Sum256(content),
		CRC32:    crc32.ChecksumIEEE(content),
		HasCRC32: true,
		held:     int64(len(content)),
		Open: func(_ context.Context, offset, length int64) (io.ReadCloser, error) {
			if offset < 0 || length < 0 || offset+length > int64(len(content)) {
				return nil, fmt.Errorf("pack: range %d+%d outside %d bytes of %s", offset, length, len(content), path)
			}
			return io.NopCloser(bytes.NewReader(content[offset : offset+length])), nil
		},
	}
}

// validate checks what both containers need of a member.
func (m Member) validate() error {
	switch {
	case m.Path == "":
		return fmt.Errorf("pack: member with an empty path")
	case m.Path[0] == '/' || m.Path[len(m.Path)-1] == '/':
		return fmt.Errorf("pack: member path %q starts or ends with a slash", m.Path)
	case m.Size < 0:
		return fmt.Errorf("pack: member %q has a negative size", m.Path)
	}
	return nil
}
