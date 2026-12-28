// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
)

// The central directory of a zip is checked here before archive/zip reads it,
// since zip.NewReader builds all of it in memory first. Only what bounds that
// memory is read (APPNOTE.TXT 4.3.12, central directory header; 4.3.14,
// zip64 end of central directory record; 4.3.15, its locator; 4.3.16, end of
// central directory record). The count the end record states is not enough:
// archive/zip reads headers while their signature matches and compares the
// count in its low 16 bits only, so the headers themselves are walked.
const (
	zipDirEndLen     = 22
	zipDirHeaderLen  = 46
	zip64LocatorLen  = 20
	zip64DirEndLen   = 56
	zipDirEndSig     = 0x06054b50
	zipDirHeaderSig  = 0x02014b50
	zip64LocatorSig  = 0x07064b50
	zip64DirEndSig   = 0x06064b50
	zipDirSearchNear = 1 << 10
	zipDirSearchFar  = 65 << 10
)

// zipBound is a zip whose central directory passes a bound.
type zipBound struct{ why string }

// Error says which bound.
func (e *zipBound) Error() string { return e.why }

// checkZipDirectory refuses, with a *zipBound, a zip of size bytes whose
// central directory holds more entries, more bytes of names or more bytes in
// all than l allows. A file it cannot make out is left to zip.NewReader,
// which refuses it.
func checkZipDirectory(r io.ReaderAt, size int64, l archiveLimits) error {
	var buf []byte
	var end int64
	at := -1
	for _, n := range []int64{zipDirSearchNear, zipDirSearchFar} {
		n = min(n, size)
		buf = make([]byte, n)
		if _, err := r.ReadAt(buf, size-n); err != nil && err != io.EOF { //nolint:errorlint // ReadAt's end is io.EOF itself.
			return err
		}
		if at = findZipDirEnd(buf); at >= 0 {
			end = size - n + int64(at)
			break
		}
	}
	if at < 0 {
		return nil
	}
	rec := buf[at:]
	le := binary.LittleEndian
	entries, dirSize, dirOffset := uint64(le.Uint16(rec[10:])), uint64(le.Uint32(rec[12:])), uint64(le.Uint32(rec[16:]))
	// The zip64 record is looked for on the values archive/zip looks for it
	// on, so that the two start at the same place.
	if (entries == 0xffff || dirSize == 0xffff || dirOffset == 0xffffffff) && end >= zip64LocatorLen {
		var loc [zip64LocatorLen]byte
		if _, err := r.ReadAt(loc[:], end-zip64LocatorLen); err != nil {
			return err
		}
		p := int64(le.Uint64(loc[8:])) // #nosec G115 -- a value past int64 is below zero and refused next.
		if le.Uint32(loc[:]) == zip64LocatorSig && le.Uint32(loc[4:]) == 0 && le.Uint32(loc[16:]) == 1 && p >= 0 {
			var rec64 [zip64DirEndLen]byte
			if _, err := r.ReadAt(rec64[:], p); err != nil {
				return err
			}
			if le.Uint32(rec64[:]) == zip64DirEndSig {
				end = p
				entries, dirSize, dirOffset = le.Uint64(rec64[32:]), le.Uint64(rec64[40:]), le.Uint64(rec64[48:])
			}
		}
	}
	switch {
	case entries > uint64(l.entries): // #nosec G115 -- a bound is positive.
		return &zipBound{fmt.Sprintf("it holds more than %d entries", l.entries)}
	case dirSize > uint64(l.directory): // #nosec G115 -- a bound is positive.
		return &zipBound{fmt.Sprintf("its central directory is larger than %d bytes", l.directory)}
	}
	// The directory is where its offset says, or that far before the end
	// record when bytes were put before the zip.
	starts := []int64{end - int64(dirSize), int64(dirOffset)} // #nosec G115 -- dirSize is under its bound; an offset past int64 is below zero and passed over.
	for _, start := range starts {
		if start < 0 || start >= size {
			continue
		}
		if err := walkZipDirectory(io.NewSectionReader(r, start, size-start), l); err != nil {
			return err
		}
	}
	return nil
}

// walkZipDirectory counts the headers from the start of r, holding none, and
// stops past a bound or where they end.
func walkZipDirectory(r io.Reader, l archiveLimits) error {
	b := bufio.NewReader(r)
	entries, names, all := 0, 0, int64(0)
	var h [zipDirHeaderLen]byte
	for {
		if _, err := io.ReadFull(b, h[:]); err != nil || binary.LittleEndian.Uint32(h[:]) != zipDirHeaderSig {
			return nil //nolint:nilerr // where the headers end; zip.NewReader judges it.
		}
		name := int(binary.LittleEndian.Uint16(h[28:]))
		rest := name + int(binary.LittleEndian.Uint16(h[30:])) + int(binary.LittleEndian.Uint16(h[32:]))
		entries, names, all = entries+1, names+name, all+int64(zipDirHeaderLen+rest)
		switch {
		case entries > l.entries:
			return &zipBound{fmt.Sprintf("it holds more than %d entries", l.entries)}
		case names > l.names:
			return &zipBound{fmt.Sprintf("its entry names take more than %d bytes", l.names)}
		case all > l.directory:
			return &zipBound{fmt.Sprintf("its central directory is larger than %d bytes", l.directory)}
		}
		if _, err := b.Discard(rest); err != nil {
			return nil //nolint:nilerr // cut short; zip.NewReader judges it.
		}
	}
}

// findZipDirEnd is the place in b of the last end of central directory record
// whose comment fits, or -1.
func findZipDirEnd(b []byte) int {
	for i := len(b) - zipDirEndLen; i >= 0; i-- {
		if binary.LittleEndian.Uint32(b[i:]) != zipDirEndSig {
			continue
		}
		if int(binary.LittleEndian.Uint16(b[i+20:]))+zipDirEndLen+i > len(b) {
			return -1
		}
		return i
	}
	return -1
}
