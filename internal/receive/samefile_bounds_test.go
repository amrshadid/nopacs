// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// compare runs sameInstance with a as the file sent and b as the archived
// object of checksum sum.
func compare(ctx context.Context, a, b []byte, sum tenant.SHA256, decodeLimit int64) (bool, error) {
	return sameInstance(ctx, bytes.NewReader(a), int64(len(a)), bytes.NewReader(b), int64(len(b)), sum, header.MaxHeader, decodeLimit)
}

// TestSameInstanceNeedsTheArchivedChecksum guards against a file dropped
// as a duplicate of bytes the archive did not keep: an object whose bytes
// are not the checksum the catalog archived is never the instance, within
// one transfer syntax or across two.
func TestSameInstanceNeedsTheArchivedChecksum(t *testing.T) {
	mr, rle := corpus(t, "MR_small.dcm"), corpus(t, "MR_small_RLE.dcm")
	other := tenant.SHA256(sha256.Sum256([]byte("another object")))
	for _, c := range []struct {
		name  string
		a, b  []byte
		sum   tenant.SHA256
		want  bool
		limit int64
	}{
		{"the same syntax, the archived checksum", withFileMeta(t, mr, "OTHER"), mr, tenant.SHA256(sha256.Sum256(mr)), true, 1 << 30},
		{"the same syntax, another checksum", withFileMeta(t, mr, "OTHER"), mr, other, false, 1 << 30},
		{"another syntax, the archived checksum", rle, mr, tenant.SHA256(sha256.Sum256(mr)), true, 1 << 30},
		{"another syntax, another checksum", rle, mr, other, false, 1 << 30},
	} {
		got, err := compare(context.Background(), c.a, c.b, c.sum, c.limit)
		if err != nil || got != c.want {
			t.Errorf("%s: the same instance is %v (%v), want %v", c.name, got, err, c.want)
		}
	}
}

// TestCrossSyntaxCompareIsBounded guards the memory the comparison across
// transfer syntaxes takes: each file it reads whole is at most 256 MiB,
// whatever deid.pixel-limit allows; it waits for the process's one slot,
// so two never run at once, and gives up when its context ends; the
// comparison within one syntax, which streams, takes no slot; and with no
// decode bound (the request path) a copy in another syntax is not the
// same.
func TestCrossSyntaxCompareIsBounded(t *testing.T) {
	if got := crossSyntaxLimit(1 << 30); got != 256<<20 {
		t.Errorf("under a pixel limit of 1 GiB a file of %d bytes is read whole, want at most 256 MiB", got)
	}
	if got := crossSyntaxLimit(1 << 20); got != 1<<20 {
		t.Errorf("under a pixel limit of 1 MiB the bound is %d, want the pixel limit", got)
	}
	mr, rle := corpus(t, "MR_small.dcm"), corpus(t, "MR_small_RLE.dcm")
	sum := tenant.SHA256(sha256.Sum256(mr))
	if same, err := compare(context.Background(), rle, mr, sum, 0); same || err != nil {
		t.Errorf("with no decode bound another syntax is the same: %v (%v)", same, err)
	}
	crossSyntaxSlot <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	same, err := compare(ctx, rle, mr, sum, 1<<30)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("with the slot taken, the comparison across syntaxes answered %v (%v), want it to wait until its context ended", same, err)
	}
	if same, err := compare(context.Background(), withFileMeta(t, mr, "OTHER"), mr, sum, 1<<30); !same || err != nil {
		t.Errorf("with the slot taken, the comparison within one syntax answered %v (%v), want the same at once", same, err)
	}
	<-crossSyntaxSlot
	if same, err := compare(context.Background(), rle, mr, sum, 1<<30); !same || err != nil {
		t.Errorf("with the slot free: %v (%v), want the same", same, err)
	}
}

// flipLast returns b with its last byte changed: in MR_small, a sample of
// its Pixel Data, the last element.
func flipLast(b []byte) []byte {
	out := bytes.Clone(b)
	out[len(out)-1] ^= 0xFF
	return out
}

// TestArchivedObjectChangedUnseenIsNoDuplicate guards the comparison
// against an object changed on the storage since it was archived: a copy
// equal to the changed bytes is held as a different file, not dropped as a
// duplicate of what the archive no longer has.
func TestArchivedObjectChangedUnseenIsNoDuplicate(t *testing.T) {
	e := newEnv(t, envOptions{})
	mr := corpus(t, "MR_small.dcm")
	e.sendBytes(mr, Received)
	e.settle(1)
	_, _, uid := fileUIDs(t, mr)
	list, err := e.storage.List(e.ctx, blob.ListOptions{Prefix: "data/"})
	if err != nil {
		t.Fatal(err)
	}
	var key string
	for _, k := range list.Keys {
		if strings.HasSuffix(k, uid+".dcm") {
			key = k
		}
	}
	if key == "" {
		t.Fatalf("no object of %s among %v", uid, list.Keys)
	}
	rc, err := e.storage.Read(e.ctx, key, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.storage.Put(e.ctx, key, bytes.NewReader(flipLast(stored))); err != nil {
		t.Fatal(err)
	}
	e.sendBytes(withFileMeta(t, flipLast(mr), "OTHER"), Received)
	e.settle(2)
	held := e.held()
	if len(held) != 1 || held[0].Reason != tenant.QuarantineDifferentFile {
		t.Fatalf("held %+v, want the copy of the changed object held as a different file", held)
	}
}

// TestRefusedCopyIsHeldForItsOwnReason guards the reason a copy sent again
// is held for at a receiver that de-identifies: one the check after
// refuses is held as residual_value, what is wrong with it, not as a
// different file.
func TestRefusedCopyIsHeldForItsOwnReason(t *testing.T) {
	checker := &recordingCheck{}
	e := newEnv(t, envOptions{deid: &deidOptions{check: checker}})
	mr := corpus(t, "MR_small.dcm")
	e.sendBytes(mr, Received)
	e.settle(1)
	checker.setFind(func(string) *check.Residual {
		return &check.Residual{First: check.Finding{Path: "00100010", Kind: check.KindName}, Total: 1}
	})
	e.sendBytes(withFileMeta(t, mr, "OTHER"), Received)
	e.settle(2)
	held := e.held()
	if len(held) != 1 || held[0].Reason != tenant.QuarantineResidualValue {
		t.Fatalf("held %+v, want the copy the check after refuses held as residual_value", held)
	}
}

// TestCopiesInOneReceptionAreJudgedAgainstTheArchive guards copies of an
// archived instance that arrive together, in one reception, each judged
// against the instance archived, whatever else the reception holds under
// the UID: the same bytes; the copy dcmtk's storescu sends of the instance
// stored in implicit VR, converted to the explicit VR the original was
// archived in, its private elements written as UN (the same transfer
// syntax, other bytes); and the same instance in implicit VR, are counted
// duplicate; a copy with another sample alone is held as a different
// file.
func TestCopiesInOneReceptionAreJudgedAgainstTheArchive(t *testing.T) {
	e := newEnv(t, envOptions{})
	ct := corpus(t, "CT_small.dcm")
	e.sendBytes(ct, Received)
	e.settle(1)
	changed := withPixel(t, ct, explicitLittle)
	for _, b := range [][]byte{ct, corpus(t, "CT_small_explicit_un.dcm"), corpus(t, "CT_small_implicit.dcm"), changed} {
		e.sendBytes(b, Received)
	}
	rs := e.settle(2)
	var dup int64
	for _, r := range rs {
		dup += r.Counts.FilesDuplicate
	}
	held := e.held()
	if dup != 3 || len(held) != 1 || held[0].Reason != tenant.QuarantineDifferentFile || held[0].SHA256 != tenant.SHA256(sha256.Sum256(changed)) {
		var reasons []string
		for _, q := range held {
			reasons = append(reasons, string(q.Reason)+" "+q.SHA256.String()[:12])
		}
		t.Fatalf("%d receptions, %d files counted duplicate, held %v; want 3 duplicates and the changed copy alone held as a different file", len(rs), dup, reasons)
	}
}
