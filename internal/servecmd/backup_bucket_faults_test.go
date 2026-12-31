// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// cutBody answers the read of an object of held bytes with half of them and
// then ends the connection.
func cutBody(w http.ResponseWriter, held []byte) {
	w.Header().Set("ETag", `"x"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(held)))
	_, _ = w.Write(held[:len(held)/2]) // #nosec G705 -- a test server answering the bytes it was given.
	_ = http.NewResponseController(w).Flush()
	panic(http.ErrAbortHandler)
}

// stored answers a put of body as kept.
func stored(w http.ResponseWriter, body []byte) {
	sum := sha256.Sum256(body)
	w.Header().Set("ETag", `"x"`)
	w.Header().Set("x-amz-checksum-sha256", base64.StdEncoding.EncodeToString(sum[:]))
}

// isRead reports whether r reads an object of a backup.
func isRead(r *http.Request, key string) bool {
	return r.Method == http.MethodGet && strings.HasSuffix(key, ".backup")
}

// TestRefusedRemovalEndsThePass guards a bucket whose credentials may not
// delete: the old backups past backup.keep are not each read back whole after
// every backup, only the one the pass tries, and the log says it once.
func TestRefusedRemovalEndsThePass(t *testing.T) {
	b := newBucketBench(t)
	b.set("backup.keep", "1")
	s := b.start()
	reads := map[string]int{}
	b.s3.set(func() {
		b.s3.hook = func(_ http.ResponseWriter, r *http.Request, key string, _ []byte) bool {
			if isRead(r, key) {
				reads[key]++
			}
			return false
		}
		b.s3.refuse = func(r *http.Request, _ string) bool { return r.Method == http.MethodDelete }
	})
	b.look(s)
	b.day(s, 1)
	b.day(s, 1)
	b.s3.set(func() { clear(reads) })
	b.log.Reset()
	b.day(s, 1)
	b.wantStates("deletes refused", "whole whole whole whole")
	b.s3.set(func() {
		// The new one's read back, and the one old backup tried.
		if len(reads) != 2 {
			t.Errorf("the objects read are %v, want the new one and one old one", reads)
		}
	})
	if n := strings.Count(b.log.String(), "an old backup could not be removed"); n != 1 {
		t.Errorf("the refusal is told %d times, want once:\n%s", n, b.log)
	}
}

// TestStopDuringTheReadBack guards a server stopped while an uploaded backup
// is read back: the object is removed all the same and the run recorded
// interrupted; and when the bucket refuses that, the reason and the log name
// the object, which no later backup removes.
func TestStopDuringTheReadBack(t *testing.T) {
	for _, refused := range []bool{false, true} {
		b := newBucketBench(t)
		s := b.start()
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		b.s3.set(func() {
			b.s3.hook = func(_ http.ResponseWriter, r *http.Request, key string, _ []byte) bool {
				if isRead(r, key) {
					stop()
				}
				return false
			}
			b.s3.refuse = func(r *http.Request, _ string) bool { return refused && r.Method == http.MethodDelete }
		})
		_ = s.look(ctx)
		b.wantStates("a stop", "interrupted")
		run := b.runs()[0]
		left := strings.Contains(run.Reason, "the object "+run.File+" could not be removed") && strings.Contains(run.Reason, "remove it by hand")
		if left != refused || strings.Contains(b.log.String(), "the object "+run.File) != refused {
			t.Errorf("a delete refused %v: the reason is %q, the log:\n%s", refused, run.Reason, b.log)
		}
		if refused {
			b.wantObjects("a stop, the delete refused", run.File)
		} else {
			b.wantObjects("a stop")
		}
		b.wantNoSecret()
	}
}

// TestReadBackIsTriedAgain guards an upload whose read back the bucket cuts:
// it is read again, twice at most, and recorded whole when that gives it
// back; else it fails for what the bucket did, a connection cut or a status,
// told without the bucket's address or key id, and the object is removed.
func TestReadBackIsTriedAgain(t *testing.T) {
	for _, c := range []struct {
		name  string
		fails int
		busy  bool
		state string
		why   string
	}{
		{"cut twice", 2, false, "whole", ""},
		{"cut each time", 1000, false, "failed", "connection to the storage was cut"},
		{"busy each time", 1000, true, "failed", "HTTP status 503"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newBucketBench(t)
			s := b.start()
			n := 0
			b.s3.set(func() {
				b.s3.hook = func(w http.ResponseWriter, r *http.Request, key string, _ []byte) bool {
					if !isRead(r, key) {
						return false
					}
					if n++; n > c.fails {
						return false
					}
					if c.busy {
						w.WriteHeader(http.StatusServiceUnavailable)
						return true
					}
					cutBody(w, b.s3.objects[key])
					return true
				}
			})
			b.look(s)
			b.wantStates(c.name, c.state)
			run := b.runs()[0]
			if !strings.Contains(run.Reason, c.why) || strings.Contains(run.Reason, "http://") || strings.Contains(run.Reason, b.bucket.AccessKeyID) {
				t.Errorf("the reason is %q, want %q in it", run.Reason, c.why)
			}
			if c.state == "whole" {
				b.wantObjects(c.name, run.File)
				return
			}
			if !c.busy && n != backupReadBacks {
				t.Errorf("read back %d times, want %d", n, backupReadBacks)
			}
			b.wantObjects(c.name)
			b.wantNoSecret()
		})
	}
}

// TestAnotherBackupReadBackIsRefused guards the comparison of what the bucket
// gives back with what was uploaded: an older backup of this installation,
// whole and opening with its key, is not this one, and nothing is recorded
// whole for it.
func TestAnotherBackupReadBackIsRefused(t *testing.T) {
	b := newBucketBench(t)
	s := b.start()
	b.look(s)
	first := b.runs()[0].File
	b.s3.set(func() {
		b.s3.hook = func(w http.ResponseWriter, r *http.Request, key string, body []byte) bool {
			if r.Method != http.MethodPut {
				return false
			}
			b.s3.objects[key] = b.s3.objects[b.bucket.Prefix+first]
			stored(w, body)
			return true
		}
	})
	b.day(s, 1)
	b.wantStates("another backup given back", "whole failed")
	if r := b.runs()[1].Reason; !strings.Contains(r, "is not what was uploaded") {
		t.Errorf("the reason is %q", r)
	}
	b.wantObjects("another backup given back", first)
}

// TestTakenNameIsNotReplaced guards what lies under a backup's name in the
// bucket already: it is neither replaced nor removed, whether it was there
// before, in a store that does not know a conditional put, or came while the
// backup was made; and an object that is this very backup, whose first put
// was kept and its answer lost, is no other's.
func TestTakenNameIsNotReplaced(t *testing.T) {
	theirs := []byte("a person's")
	run := func(name, state string, prepare func(b *bucketBench, key string)) {
		t.Run(name, func(t *testing.T) {
			b := newBucketBench(t)
			s := b.start()
			file := s.names().file(b.now)
			b.s3.set(func() { prepare(b, b.bucket.Prefix+file) })
			b.look(s)
			b.wantStates(name, state)
			b.wantObjects(name, file)
			if state == "whole" {
				return
			}
			b.s3.set(func() {
				if got := b.s3.objects[b.bucket.Prefix+file]; !bytes.Equal(got, theirs) {
					t.Errorf("the object there now holds %d bytes, want it as it was", len(got))
				}
			})
			if r := b.runs()[0].Reason; !strings.Contains(r, "under the backup's name") {
				t.Errorf("the reason is %q", r)
			}
		})
	}
	run("there before", "failed", func(b *bucketBench, key string) {
		b.s3.unconditional = true
		b.s3.objects[key] = theirs
	})
	run("come since", "failed", func(b *bucketBench, _ string) {
		b.s3.hook = func(_ http.ResponseWriter, r *http.Request, key string, _ []byte) bool {
			if r.Method == http.MethodPut {
				b.s3.objects[key] = theirs
			}
			return false
		}
	})
	run("its own", "whole", func(b *bucketBench, _ string) {
		b.s3.hook = func(_ http.ResponseWriter, r *http.Request, key string, body []byte) bool {
			if r.Method == http.MethodPut {
				b.s3.objects[key] = body
			}
			return false
		}
	})
}

// TestRunOfAnotherBucketIsNotJudged guards a run a stop left running when the
// bucket was changed since: that the new one holds nothing under the name says
// nothing of it, so it waits and is recorded as not known, never as a backup
// that was not whole.
func TestRunOfAnotherBucketIsNotJudged(t *testing.T) {
	b := newBucketBench(t)
	s := b.start()
	s.master = &failingEnd{Store: b.store}
	b.look(s)
	moved := b.bucket
	moved.Prefix = "elsewhere/"
	e := master.AuditEntry{ID: b.id(), Time: b.now, Method: "test", LocalUser: "501", Outcome: master.OutcomeDone}
	if err := b.store.SetBackupBucket(context.Background(), moved, e, master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	s = b.start()
	b.look(s)
	b.wantStates("the bucket changed since", "running")
	b.now = b.now.Add(backupGrace)
	b.look(s)
	if r := b.runs()[0]; r.State != master.BackupInterrupted || !strings.Contains(r.Reason, "is not the one set now") {
		t.Errorf("after the wait the run is %+v", r)
	}
}

// TestStagedFileOfACrashIsRemoved guards the room of the data directory's
// disk: what a crash left of a backup for a bucket is removed when the server
// starts again though no bucket is set any more, and before a backup whose
// bucket cannot be opened.
func TestStagedFileOfACrashIsRemoved(t *testing.T) {
	b := newBucketBench(t)
	s := b.start()
	if err := os.Mkdir(b.staging, 0o700); err != nil {
		t.Fatal(err)
	}
	leave := func() {
		t.Helper()
		if err := os.WriteFile(filepath.Join(b.staging, s.names().partial(s.names().file(b.now))), []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gone := func(what string) {
		t.Helper()
		if left, err := os.ReadDir(b.staging); err != nil || len(left) != 0 {
			t.Errorf("%s: the staging directory holds %v, %v", what, left, err)
		}
	}
	s.settled.Store(true)
	leave()
	b.set("storage.s3-endpoints", "https://elsewhere.example")
	b.look(s)
	gone("a bucket that cannot be opened")

	leave()
	e := master.AuditEntry{ID: b.id(), Time: b.now, Method: "test", LocalUser: "501", Outcome: master.OutcomeDone}
	if err := b.store.DeleteBackupBucket(context.Background(), e, master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	b.set("backup.interval", "0")
	b.look(b.start())
	gone("no bucket set any more")
}

// unclosed is a store that stays open when it is closed.
type unclosed struct{ blob.Store }

func (unclosed) Close() error { return nil }

// TestLargePartsReachTheClient guards the parts of a backup too large for the
// client's own: the size computed for it is the one its store is opened with,
// and that reaches the client, which refuses one below the smallest it takes.
func TestLargePartsReachTheClient(t *testing.T) {
	b := newBucketBench(t)
	s := b.start()
	at, err := s.backupPlace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	opened, err := s.open(context.Background(), at)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.close()
	target := opened.(*bucketTarget)
	if _, err := target.reopen(context.Background(), 1); err == nil {
		t.Error("the client takes parts of 1 byte, so it was not given their size")
	}
	var sizes []int64
	target.reopen = func(_ context.Context, size int64) (blob.Store, error) {
		sizes = append(sizes, size)
		return unclosed{target.Store}, nil
	}
	if err := target.stage.WriteFile("small", []byte("small"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Refused for its size, once the store was asked for.
	if err := target.upload(context.Background(), "small", "small", provenBackup{size: uploadParts*8<<20 + 1}); fault.KindOf(err) != fault.DataLoss {
		t.Errorf("an upload of another size: %v", err)
	}
	if !slices.Equal(sizes, []int64{9 << 20}) {
		t.Errorf("the store was opened for parts of %v bytes, want 9 MiB", sizes)
	}
}
