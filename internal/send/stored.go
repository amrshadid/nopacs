// SPDX-License-Identifier: Apache-2.0

package send

import (
	"context"
	"errors"
	"io"
	"log/slog"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Stored is one archived instance opened to be sent as it is stored: the
// data set that follows its file meta information (PS3.10 7.1), in the
// transfer syntax that information names, every byte checked against the
// catalog's length and SHA-256 as it is read (checkedread.CopyChecked), so
// a reader never takes the whole of a body that is not the archive's. It is
// what a sender's C-STORE passes on, for any other service that sends an
// archived instance unchanged, such as a C-MOVE or C-GET answered by a
// receiver. Close it once read.
type Stored struct {
	// SOPClassUID, SOPInstanceUID and TransferSyntaxUID are what its file
	// meta information and data set say, checked to agree.
	SOPClassUID, SOPInstanceUID, TransferSyntaxUID string
	r                                              io.Reader
	st                                             *stream
}

// Read reads the data set's checked bytes; a mismatch is an error before
// the last piece.
func (s *Stored) Read(b []byte) (int, error) { return s.r.Read(b) }

// Close stops the read, waits for it, and closes the storage's body.
func (s *Stored) Close() error { return s.st.Close() }

// Damaged reports, once the read has ended, whether its bytes were found
// not to be the archive's.
func (s *Stored) Damaged() bool { return s.st.damaged() }

// The failures OpenStored reports, which a caller records as the code of a
// failure it lists.
var (
	// ErrStoredMissing is an instance neither its storage nor a replica in
	// step holds, or one a scrub marked that no replica serves: data loss.
	ErrStoredMissing = errors.New("send: the instance's bytes are not on its storage, or not what was archived")
	// ErrStoredMeta is an instance whose file meta information cannot be
	// read, or names another instance than its data set.
	ErrStoredMeta = errors.New("send: the instance's file meta information cannot be read or disagrees with its data set")
)

// StoredFailure returns the code a failure of OpenStored is listed with:
// damaged in storage for a missing or damaged instance, meta unreadable for
// file meta information that cannot be used, and not online, the storage's
// own, for any other.
func StoredFailure(err error) tenant.JobFailureCode {
	switch {
	case errors.Is(err, ErrStoredMissing):
		return tenant.FailureDamagedInStorage
	case errors.Is(err, ErrStoredMeta):
		return tenant.FailureMetaUnreadable
	}
	return tenant.FailureNotOnline
}

// OpenStored opens the instance in of the series at path from st, from its
// storage or a replica in step (Storages.Open), and reads its file meta
// information, so the reader that comes back holds the data set alone. An
// instance no storage holds, or one a scrub marked, is ErrStoredMissing; a
// file whose meta information cannot be read, or whose data set names
// another instance, is ErrStoredMeta; any other error is the storage's.
// Bytes found wrong are recorded as damage (checkedread.Stores.Mismatch), a
// record that fails logged to log.
func OpenStored(ctx context.Context, st Storages, path label.Path, in tenant.SeriesInstance, log *slog.Logger) (*Stored, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s, err := openStream(ctx, st, path, in, [2][]byte{make([]byte, readBuffer), make([]byte, readBuffer)}, log)
	switch {
	case errors.Is(err, errMissing), errors.Is(err, checkedread.ErrMarked):
		return nil, ErrStoredMissing
	case err != nil:
		return nil, err
	}
	m, ds, err := dataSetOf(s, in.Length, make([]byte, metaPrefix))
	if err == nil && m.sopInstance != "" && m.sopInstance != in.SOPInstanceUID {
		err = errMetaDisagrees
	}
	if err != nil {
		if errors.Is(err, errNoMeta) || errors.Is(err, errMetaDisagrees) {
			// Read to the end, so damage that reached the meta group is
			// reported as damage rather than as a meta that cannot be read.
			_, _ = io.Copy(io.Discard, s)
		}
		_ = s.Close()
		switch {
		case s.damaged():
			return nil, ErrStoredMissing
		case errors.Is(err, errNoMeta), errors.Is(err, errMetaDisagrees):
			return nil, ErrStoredMeta
		case s.failed() != nil:
			return nil, s.failed()
		}
		return nil, err
	}
	sop := m.sopInstance
	if sop == "" {
		sop = in.SOPInstanceUID
	}
	return &Stored{SOPClassUID: m.sopClass, SOPInstanceUID: sop, TransferSyntaxUID: m.syntax, r: ds, st: s}, nil
}
