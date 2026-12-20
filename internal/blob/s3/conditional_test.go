// SPDX-License-Identifier: Apache-2.0

package s3

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestConditionalPutRefusedOnAServerThatIgnoresConditions guards the check
// before the first conditional write: a server that keeps every object
// whatever If-Match and If-None-Match say (the fake ignores both, as an S3
// server that predates them does) is refused as Unavailable with
// blob.ErrConditionalUnsupported, and the object the caller meant to write
// is not there, since a write that cannot be held to its condition is never
// made. The probe object is gone too.
func TestConditionalPutRefusedOnAServerThatIgnoresConditions(t *testing.T) {
	f := newFakeS3(t)
	s := openFake(t, f, nil)
	_, err := s.PutIf(context.Background(), "owner", bytes.NewReader([]byte("claim")), blob.NoVersion)
	if fault.KindOf(err) != fault.Unavailable || !errors.Is(err, blob.ErrConditionalUnsupported) {
		t.Fatalf("PutIf on a server that ignores conditions = %v, want Unavailable with blob.ErrConditionalUnsupported", err)
	}
	if _, err := s.Stat(context.Background(), "owner"); fault.KindOf(err) != fault.NotFound {
		t.Fatalf("the refused PutIf left an object: Stat = %v", err)
	}
	// The verdict is kept: the second call is refused without another probe.
	before := f.count("PUT", "")
	if _, err := s.PutIf(context.Background(), "owner", bytes.NewReader([]byte("claim")), blob.NoVersion); !errors.Is(err, blob.ErrConditionalUnsupported) {
		t.Fatalf("the second PutIf = %v, want the same refusal", err)
	}
	if after := f.count("PUT", ""); after != before {
		t.Fatalf("the second PutIf sent %d more PUT requests, want none", after-before)
	}
	if _, _, objects := f.state(); objects != 0 {
		t.Fatalf("the fake holds %d objects after the probe, want none", objects)
	}
}

// conflictOnConditionalPuts makes the fake answer every PUT that carries a
// condition with a 409 of the code given.
func conflictOnConditionalPuts(f *fakeS3, code string) {
	f.setHook(func(w http.ResponseWriter, r *http.Request, _ int) bool {
		if r.Method == http.MethodPut && (r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Match") != "") {
			xmlError(w, http.StatusConflict, code, "conflict")
			return true
		}
		return false
	})
}

// TestAnAbortedOperationIsNotALostRace guards the mapping of a 409: only the
// code ConditionalRequestConflict says the condition was refused; another
// 409 (OperationAborted) is the storage not answering, so a write is not
// reported as lost to another writer, and the probe keeps no verdict from it
// but tries again at the next call.
func TestAnAbortedOperationIsNotALostRace(t *testing.T) {
	f := newFakeS3(t)
	s := openFake(t, f, nil)
	conflictOnConditionalPuts(f, "OperationAborted")
	_, err := s.PutIf(context.Background(), "owner", bytes.NewReader([]byte("claim")), blob.NoVersion)
	if fault.KindOf(err) != fault.Unavailable || errors.Is(err, blob.ErrVersionChanged) || errors.Is(err, blob.ErrConditionalUnsupported) {
		t.Fatalf("PutIf met by OperationAborted = %v, want Unavailable, neither a lost race nor unsupported", err)
	}
	f.setHook(nil)
	// The probe is made again, and now sees a server that keeps what it
	// should refuse.
	_, err = s.PutIf(context.Background(), "owner", bytes.NewReader([]byte("claim")), blob.NoVersion)
	if !errors.Is(err, blob.ErrConditionalUnsupported) {
		t.Fatalf("PutIf after the failure = %v, want the probe made again and its clear verdict", err)
	}
}

// TestAConditionalConflictIsALostRace guards that a 409 with the code
// ConditionalRequestConflict, and an OperationAborted on an enforcing
// server's real write, are told apart: the first is a lost race, the second
// is not.
func TestAConditionalConflictIsALostRace(t *testing.T) {
	f := newFakeS3(t)
	s := openFake(t, f, nil)
	s.cond.decided = true // As if the probe saw a server that enforces.
	conflictOnConditionalPuts(f, "ConditionalRequestConflict")
	if _, err := s.PutIf(context.Background(), "owner", bytes.NewReader([]byte("x")), blob.NoVersion); !errors.Is(err, blob.ErrVersionChanged) {
		t.Fatalf("PutIf met by ConditionalRequestConflict = %v, want a lost race", err)
	}
	conflictOnConditionalPuts(f, "OperationAborted")
	if _, err := s.PutIf(context.Background(), "owner", bytes.NewReader([]byte("x")), blob.NoVersion); errors.Is(err, blob.ErrVersionChanged) ||
		fault.KindOf(err) != fault.Unavailable {
		t.Fatalf("PutIf met by OperationAborted = %v, want Unavailable and no lost race", err)
	}
}
