// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestAcceptTellsAFileTheTenantHoldsOtherwise guards the answer a source
// that asks for it (Arrival.ReportConflict, a STOW-RS part) is given for a
// file whose SOP Instance UID the catalog already holds: a different file is
// reported as such, the very same file again is not, and a source that did
// not ask is told nothing. The same instance in another lossless transfer
// syntax is reported as a different file, since the request path never
// decodes, yet the archive step counts it a duplicate and holds nothing of
// it. The different file is held in quarantine all the same.
func TestAcceptTellsAFileTheTenantHoldsOtherwise(t *testing.T) {
	e := newEnv(t, envOptions{})
	e.send("MR_small.dcm")
	e.settle(1)
	e.clock.Advance(time.Minute)
	caller := tenant.Caller{CallingAETitle: "SCANNER", Address: "192.0.2.7:40000"}
	accept := func(name string, ask bool) Outcome {
		t.Helper()
		out := e.p.Accept(e.ctx, Arrival{Receiver: "dimse", Body: bytes.NewReader(corpus(t, name)), Caller: caller, ReportConflict: ask})
		if out.Status != Received {
			t.Fatalf("%s: outcome %v (%s), want received", name, out.Status, out.Reason)
		}
		return out
	}
	if got := accept("MR_small_changed.dcm", true).Conflict; got != ConflictDifferentFile {
		t.Errorf("a different file under a held UID: conflict %q, want %q", got, ConflictDifferentFile)
	}
	if got := accept("MR_small.dcm", true).Conflict; got != ConflictNone {
		t.Errorf("the very same file again: conflict %q, want none", got)
	}
	if got := accept("MR_small_RLE.dcm", true).Conflict; got != ConflictDifferentFile {
		t.Errorf("the same instance in another lossless transfer syntax, on the request path: conflict %q, want %q", got, ConflictDifferentFile)
	}
	if got := accept("MR_small_changed.dcm", false).Conflict; got != ConflictNone {
		t.Errorf("a source that did not ask: conflict %q, want none", got)
	}
	e.waitFor("the different file to be held", time.Second, func() bool { return len(e.held()) >= 1 })
	for _, q := range e.held() {
		if q.Reason != tenant.QuarantineDifferentFile {
			t.Errorf("held for %s, want different_file", q.Reason)
		}
	}
	if n := len(e.held()); n != 1 {
		t.Errorf("%d files held, want the different file once (its copy sent again is one file)", n)
	}
}

// duplicateCounter is a tenant database that answers every duplicate query
// as a different file and counts the queries.
type duplicateCounter struct {
	tenant.Pipeline
	calls int
}

// CheckDuplicates counts the call and answers a different file for each query.
func (d *duplicateCounter) CheckDuplicates(_ context.Context, qs []tenant.DuplicateQuery) ([]tenant.Duplicate, error) {
	d.calls++
	out := make([]tenant.Duplicate, len(qs))
	for i := range out {
		out[i].Kind = tenant.DifferentFile
	}
	return out, nil
}

// CatalogLabels answers no study, so a different file's content is never
// compared (sameAsCatalog) and the answer stays a different file.
func (d *duplicateCounter) CatalogLabels(context.Context, string, []string) (tenant.CatalogLabels, error) {
	return tenant.CatalogLabels{}, nil
}

// TestConflictOfAsksNothingForADeidentifiedFile guards the catalog's
// secrecy at a receiver that de-identifies: its sender, told that a UID is
// already held, would learn which UIDs the archive holds, so the catalog is
// not even asked. A file received as it came is asked about, which shows the
// counter would see a lookup.
func TestConflictOfAsksNothingForADeidentifiedFile(t *testing.T) {
	e := newEnv(t, envOptions{manual: true})
	counter := &duplicateCounter{}
	e.p.store = counter
	for _, c := range []struct {
		name     string
		deid     bool
		calls    int
		conflict Conflict
	}{
		{"as received", false, 1, ConflictDifferentFile},
		{"de-identified", true, 0, ConflictNone},
	} {
		counter.calls = 0
		got := e.p.conflictOf(e.ctx, decision{received: &tenant.ReceivedFile{SOPInstanceUID: "2.25.1", Deidentified: c.deid}})
		if got != c.conflict || counter.calls != c.calls {
			t.Errorf("%s: conflict %q after %d lookups, want %q after %d", c.name, got, counter.calls, c.conflict, c.calls)
		}
	}
}
