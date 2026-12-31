// SPDX-License-Identifier: Apache-2.0

package s3

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/blob/blobtest"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestPutNewNeverReplaces guards the put of an object only when its key holds
// nothing, in one request and in parts: the request that shows the object
// carries the condition, a server that refuses by it is a Conflict and leaves
// no upload, one that does not implement it is asked again without it, and a
// plain Put never carries it.
func TestPutNewNeverReplaces(t *testing.T) {
	for name, size := range map[string]int{"one request": 100, "parts": MinPartSize + 1} {
		t.Run(name, func(t *testing.T) {
			f := newFakeS3(t)
			f.composite.Store(1)
			s := openFake(t, f, func(c *Config) { c.PartSize = MinPartSize })
			data := blobtest.PatternBytes(1, size)
			status, carried := 0, 0
			f.setHook(func(w http.ResponseWriter, r *http.Request, _ int) bool {
				if r.Header.Get("If-None-Match") != "*" {
					return false
				}
				carried++
				switch status {
				case http.StatusPreconditionFailed:
					xmlError(w, status, "PreconditionFailed", "x")
				case http.StatusNotImplemented:
					xmlError(w, status, "NotImplemented", "x")
				default:
					return false
				}
				return true
			})
			ctx := context.Background()
			if _, err := s.Put(ctx, "plain", bytes.NewReader(data)); err != nil || carried != 0 {
				t.Errorf("a plain put: %v, %d requests with the condition", err, carried)
			}
			if w, err := s.PutNew(ctx, "new", bytes.NewReader(data)); err != nil || carried != 1 || w.Size != int64(size) {
				t.Errorf("a new key: %+v, %v, %d requests with the condition, want 1", w, err, carried)
			}
			status = http.StatusPreconditionFailed
			if _, err := s.PutNew(ctx, "taken", bytes.NewReader(data)); !errors.Is(err, blob.ErrKeyTaken) || fault.KindOf(err) != fault.Conflict {
				t.Errorf("a key taken: %v", err)
			}
			status = http.StatusNotImplemented
			if _, err := s.PutNew(ctx, "old-server", bytes.NewReader(data)); err != nil {
				t.Errorf("a server without the condition: %v", err)
			}
			if _, unfinished, objects := f.state(); unfinished != 0 || objects != 3 {
				t.Errorf("%d uploads unfinished and %d objects, want 0 and 3", unfinished, objects)
			}
		})
	}
}
