// SPDX-License-Identifier: Apache-2.0

// Package storedheader reads the data set of an archived instance from its
// own file on a storage: what a series' metadata file would hold of the
// instance had its data set not been too long for a line
// (sidecar.MaxDataset), as an enhanced multi-frame image's or a key object
// of thousands of references' is. A reader of the metadata file that meets
// such a line reads the data set here; read as "holds no attribute", the
// line would drop the instance's series from searches its values match.
//
// # What this package must never do
//
// It must never hold more of a header than the bound it is given, never read
// pixel data, never ask a storage to bring back an object it holds in a cold
// tier, and never put a value of a file in an error's text.
package storedheader

import (
	"context"
	"errors"
	"io"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/blob/readat"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
)

// Store is what a read of a header asks of a storage (blob.Store).
type Store interface {
	// Read returns length bytes of the object at key from offset.
	Read(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error)
	// Stat returns what is known of the object at key.
	Stat(ctx context.Context, key string) (blob.Info, error)
}

// ErrNotArchived is a file that is not the one archived: its size is not the
// one recorded, or its data set cannot be written as the archive wrote it.
var ErrNotArchived = errors.New("storedheader: the instance's file is not what was archived")

// Dataset reads the header of the file at key, size bytes long as archived,
// within bound bytes (header.MaxHeader when bound is not positive), and
// returns its data set in the DICOM JSON Model (PS3.18 Annex F) as a line of
// the metadata file keeps it, without bulk data. A header past the bound is
// a *header.TooLargeError, never a data set cut; a file that is not the one
// archived is ErrNotArchived or a *header.NotDICOMError; any other error is
// the storage's. The bytes are read by range and so not
// checked against the file's checksum, as every read of a header alone.
func Dataset(ctx context.Context, st Store, key string, size, bound int64) ([]byte, error) {
	info, err := st.Stat(ctx, key)
	if err != nil {
		return nil, err
	}
	if info.Size != size {
		return nil, ErrNotArchived
	}
	h, err := header.ReadWithin(readat.New(ctx, st, key, size), size, bound)
	if err != nil {
		return nil, err
	}
	js, err := h.DICOMJSON()
	if err != nil {
		return nil, errors.Join(ErrNotArchived, err)
	}
	return js, nil
}

// Unreadable reports whether err, of Dataset, says the file gives no header
// however often it is asked: it is missing, damaged, its header is past the
// bound, or its storage holds it in a tier it cannot read at once, which no
// read of a header brings back. A pass over many series goes on past such a
// file; any other error is a storage that does not answer now, which a later
// attempt may find answering. A read a storage cuts short is one of those:
// the drivers answer it as unavailable.
func Unreadable(err error) bool {
	var tooLarge *header.TooLargeError
	var notDICOM *header.NotDICOMError
	return errors.As(err, &tooLarge) || errors.As(err, &notDICOM) || errors.Is(err, ErrNotArchived) ||
		errors.Is(err, blob.ErrNotOnline) || fault.KindOf(err) == fault.NotFound
}
