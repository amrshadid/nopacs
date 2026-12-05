// SPDX-License-Identifier: Apache-2.0

package send

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// replicaStorages answers every read from a replica named "copy" with the
// bytes it holds, and records what the sender asked of it.
type replicaStorages struct {
	body     []byte
	openErr  error
	asked    []checkedread.Object
	mismatch []checkedread.Opened
}

// Open answers the replica's bytes, or openErr.
func (s *replicaStorages) Open(_ context.Context, obj checkedread.Object, _, _ int64) (checkedread.Opened, error) {
	s.asked = append(s.asked, obj)
	if s.openErr != nil {
		return checkedread.Opened{}, s.openErr
	}
	return checkedread.Opened{Body: io.NopCloser(bytes.NewReader(s.body)), Storage: "copy", Replica: true}, nil
}

// Mismatch records the read found wrong.
func (s *replicaStorages) Mismatch(_ context.Context, o checkedread.Opened, _ error) error {
	s.mismatch = append(s.mismatch, o)
	return nil
}

// Close closes nothing.
func (*replicaStorages) Close() {}

// TestStreamReadsThroughTheOneOpener guards a sender's read of an instance:
// it is opened through the storages' opener with the series' labels (so a
// read that turns to a replica can find the series), a replica's bytes that
// are not the catalog's fail the stream as a mismatch and are reported to
// Mismatch once, and an object no storage holds is errMissing.
func TestStreamReadsThroughTheOneOpener(t *testing.T) {
	good := bytes.Repeat([]byte("instance bytes "), 4000)
	in := tenant.SeriesInstance{SOPInstanceUID: "1.2.3.4", Storage: "main", Key: "data/a/b/c/1.2.3.4.dcm", Length: int64(len(good)),
		Size: int64(len(good)), ArchivedSHA256: tenant.SHA256(sha256.Sum256(good))}
	path := label.Path{Patient: "pat-01", Study: "stu-01", Series: "t1w"}
	bufs := [2][]byte{make([]byte, 4096), make([]byte, 4096)}
	log := slog.New(slog.DiscardHandler)

	bad := bytes.Clone(good)
	bad[len(bad)-1] ^= 0x01
	st := &replicaStorages{body: bad}
	s, err := openStream(context.Background(), st, path, in, bufs, log)
	if err != nil {
		t.Fatal(err)
	}
	_, rerr := io.ReadAll(s)
	_ = s.Close()
	if !errors.Is(rerr, checkedread.ErrChecksum) || !s.damaged() {
		t.Errorf("a replica's wrong bytes: %v, damaged %v; want a checksum mismatch", rerr, s.damaged())
	}
	if len(st.asked) != 1 || st.asked[0].Path != path || st.asked[0].Key != in.Key || st.asked[0].Storage != "main" {
		t.Errorf("the opener was asked %+v, want the instance with its series' labels", st.asked)
	}
	if len(st.mismatch) != 1 || !st.mismatch[0].Replica {
		t.Errorf("the mismatch was reported %+v, want once for the replica", st.mismatch)
	}

	gone := &replicaStorages{openErr: fault.New(fault.NotFound, "no such object")}
	if _, err := openStream(context.Background(), gone, path, in, bufs, log); !errors.Is(err, errMissing) {
		t.Errorf("an object no storage holds: %v, want errMissing", err)
	}
}

// slowMismatch is replicaStorages whose Mismatch waits until release is
// closed, as a record that takes its time does.
type slowMismatch struct {
	replicaStorages
	release chan struct{}
}

// Mismatch waits for release.
func (s *slowMismatch) Mismatch(ctx context.Context, o checkedread.Opened, err error) error {
	<-s.release
	return s.replicaStorages.Mismatch(ctx, o, err)
}

// TestStreamFailsBeforeTheRecord guards the peer of a sender that found an
// instance's bytes wrong: the stream's reader has the mismatch at once,
// while the record of it is still under way, so a peer is not kept waiting
// (and timing out, which would count the damage as the link's failure).
func TestStreamFailsBeforeTheRecord(t *testing.T) {
	good := bytes.Repeat([]byte("instance bytes "), 4000)
	in := tenant.SeriesInstance{SOPInstanceUID: "1.2.3.4", Storage: "main", Key: "data/a/b/c/1.2.3.4.dcm", Length: int64(len(good)),
		Size: int64(len(good)), ArchivedSHA256: tenant.SHA256(sha256.Sum256(good))}
	bad := bytes.Clone(good)
	bad[0] ^= 0x01
	st := &slowMismatch{replicaStorages: replicaStorages{body: bad}, release: make(chan struct{})}
	s, err := openStream(context.Background(), st, label.Path{Patient: "pat-01", Study: "stu-01", Series: "t1w"}, in,
		[2][]byte{make([]byte, 4096), make([]byte, 4096)}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(s)
		read <- err
	}()
	select {
	case rerr := <-read:
		if !errors.Is(rerr, checkedread.ErrChecksum) {
			t.Errorf("the reader's error: %v, want a checksum mismatch", rerr)
		}
	case <-time.After(5 * time.Second):
		t.Error("the reader waited for the record of the damage")
	}
	close(st.release)
	_ = s.Close()
	if len(st.mismatch) != 1 {
		t.Errorf("the mismatch was reported %d times, want once", len(st.mismatch))
	}
}
