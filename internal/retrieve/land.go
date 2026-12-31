// SPDX-License-Identifier: Apache-2.0

package retrieve

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync/atomic"

	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/remote"
)

// The prefix of a file a C-GET or WADO-RS hands back that is read to learn
// its study before it is kept: 64 KiB, which holds the placing UIDs of
// nearly every file, then up to 1 MiB when it does not (as a STOW-RS
// part's, receive/stow).
const (
	firstPrefix = 64 << 10
	maxPrefix   = 1 << 20
)

// landChecked hands a file a C-GET or WADO-RS brought to the job's receiver
// only when its first bytes say it is of the study asked: a node that
// answers a retrieve of one study with another's files would otherwise put
// into the tenant a study nobody asked for, counted as this one's. Such a
// file, and one whose study cannot be read from its first maxPrefix bytes,
// is refused before a byte of it is kept and counted in foreign. A file
// kept is placed by what its first bytes say, which the pipeline holds
// against its whole header (receive.Arrival.StudyUID).
func landChecked(ctx context.Context, accept func(context.Context, receive.Arrival) receive.Outcome, receiver, studyUID string, maxFile int64,
	a remote.Arrival, foreign *atomic.Int64) bool {
	prefix, whole, err := readPrefix(a.Body, maxFile)
	if err != nil {
		return false
	}
	id, idErr := header.Identify(prefix, whole)
	if idErr != nil || id.StudyUID != studyUID {
		foreign.Add(1)
		_, _ = io.Copy(io.Discard, a.Body)
		return false
	}
	out := accept(ctx, receive.Arrival{Receiver: receiver, SOPClassUID: id.SOPClassUID, SOPInstanceUID: id.SOPInstanceUID,
		TransferSyntaxUID: id.TransferSyntaxUID, StudyUID: id.StudyUID, SeriesUID: id.SeriesUID,
		Pulled: true, Body: io.MultiReader(bytes.NewReader(prefix), a.Body)})
	// A file a discard rule dropped was taken all the same: a failure told
	// to the node would have it counted as one that did not come.
	return out.Status == receive.Received || out.Status == receive.Dropped
}

// readPrefix reads the first bytes of a file: firstPrefix, then up to
// maxPrefix when those do not give its identity, never more than one byte
// past the receiver's largest file. whole says the file ended within them.
func readPrefix(r io.Reader, maxFile int64) ([]byte, bool, error) {
	limit := int64(maxPrefix)
	if maxFile > 0 {
		limit = min(limit, maxFile+1)
	}
	buf := make([]byte, min(int64(firstPrefix), limit))
	n, err := io.ReadFull(r, buf)
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return buf[:n], true, nil
	case err != nil:
		return nil, false, err
	}
	if id, err := header.Identify(buf, false); err == nil && id.Complete || int64(n) >= limit {
		return buf, false, nil
	}
	more := make([]byte, limit-int64(n))
	m, err := io.ReadFull(r, more)
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return append(buf, more[:m]...), true, nil
	case err != nil:
		return nil, false, err
	}
	return append(buf, more...), false, nil
}
