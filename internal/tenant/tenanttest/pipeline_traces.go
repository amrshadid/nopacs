// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// letGo returns which of the places the store's traces show were let go.
func (e *penv) letGo(paths ...string) map[string]bool {
	e.Helper()
	traces, err := e.p.IncomingTraces(e.ctx, paths)
	e.ok("IncomingTraces", err)
	out := map[string]bool{}
	for path, v := range tenant.JudgeIncoming(traces) {
		out[path] = v.LetGo
	}
	return out
}

// waits returns the release the file at path waits for the check of, and
// the receiver it runs by, empty for none.
func (e *penv) waits(path string) (id, via string) {
	e.Helper()
	traces, err := e.p.IncomingTraces(e.ctx, []string{path})
	e.ok("IncomingTraces", err)
	if r := tenant.JudgeIncoming(traces)[path].Release; r != nil {
		return r.RecordID, r.Via
	}
	return "", ""
}

// testIncomingTraces guards what a store answers of places in the incoming
// area no row keeps: a rejected record's place and a discarded reception's
// files are let go; a record's place once the reception its release joined
// ended, and a failed reception's once its retry ended, and not before; a
// record released into no reception, a failed reception still owed a
// decision, and a place the store never heard of are not. No path asks
// nothing, and more than the bound is refused. The latest decision at a
// place rules (tenant.JudgeIncoming), which needs each trace's times,
// record and receiver.
func testIncomingTraces(e *penv) {
	e.createReceiver("a", "store", 11112)
	want := func(what string, let map[string]bool) {
		e.Helper()
		var paths []string
		for p := range let {
			paths = append(paths, p)
		}
		got := e.letGo(paths...)
		for p, w := range let {
			if got[p] != w {
				e.Errorf("%s: the place %q let go = %v, want %v", what, p, got[p], w)
			}
		}
	}

	rejected, alone, joins := e.heldFile("a", 10, 1), e.heldFile("a", 11, 2), e.differentFile("a", "", 7)
	_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{rejected, alone, joins}, nil)
	e.ok("HoldFiles", err)
	want("held", map[string]bool{rejected.Incoming: false, alone.Incoming: false, joins.Incoming: false})
	_, err = e.p.RejectQuarantined(e.ctx, rejected.ID, "a stray file", at(4), e.audit(), nil)
	e.ok("RejectQuarantined", err)
	for _, q := range []tenant.QuarantinedFile{alone, joins} {
		_, err = e.p.ReleaseQuarantined(e.ctx, q.ID, tenant.ReleaseAsIs, "", "released-1", at(5), e.audit(), nil)
		e.ok("ReleaseQuarantined", err)
	}
	if id, via := e.waits(alone.Incoming); id != alone.ID || via != "a" {
		e.Errorf("the file released into no reception waits for the release of %q by the receiver %q, want %q by a", id, via, alone.ID)
	}
	if id, _ := e.waits(joins.Incoming); id != "" {
		e.Errorf("the file released into a reception waits for a release of %q", id)
	}
	want("decided", map[string]bool{rejected.Incoming: true, alone.Incoming: false, joins.Incoming: false, "a/00/none": false})
	r, _, err := e.p.Reception(e.ctx, "released-1")
	e.ok("Reception", err)
	e.stepTo(r, reception.Done, "store")
	want("the release's reception ended", map[string]bool{rejected.Incoming: true, alone.Incoming: false, joins.Incoming: true})

	retried, discarded := e.openReception("a", 2, at(10)), e.openReception("a", 3, at(10))
	rf, df := file(retried, 2, 20), file(discarded, 3, 30)
	_, err = e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{rf, df}, at(11), nil)
	e.ok("AddReceivedFiles", err)
	retried, discarded = e.failReception(e.stepTo(retried, reception.Identified, "store")), e.failReception(discarded)
	want("failed", map[string]bool{rf.Incoming: false, df.Incoming: false})
	_, err = e.p.DiscardReception(e.ctx, discarded.ID, "not wanted", at(20), e.audit(), nil)
	e.ok("DiscardReception", err)
	_, again, err := e.p.RetryReception(e.ctx, retried.ID, "retry-1", "", at(500), e.audit(), nil)
	e.ok("RetryReception", err)
	want("discarded, and retried", map[string]bool{rf.Incoming: false, df.Incoming: true})
	e.stepTo(again, reception.Done, "store")
	want("the retry ended", map[string]bool{rf.Incoming: true, df.Incoming: true})

	// A place keeps its traces through later decisions: the record released
	// into no reception is followed by one made of its check, then rejected.
	after := e.heldFile("a", 11, 2)
	after.ID, after.Incoming, after.ReleasedFrom = "after-1", alone.Incoming, alone.ID
	_, err = e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{after}, nil)
	e.ok("HoldFiles after the release", err)
	_, err = e.p.RejectQuarantined(e.ctx, after.ID, "a stray file", at(30), e.audit(), nil)
	e.ok("RejectQuarantined after the release", err)
	want("held again and rejected", map[string]bool{alone.Incoming: true})
	// A record of the discarded reception's file, released since: the
	// discard, older, no longer lets go of it.
	late := e.heldFile("a", 12, 3)
	late.Incoming = df.Incoming
	_, err = e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{late}, nil)
	e.ok("HoldFiles of the discarded file", err)
	_, err = e.p.ReleaseQuarantined(e.ctx, late.ID, tenant.ReleaseAsIs, "", "released-2", at(600), e.audit(), nil)
	e.ok("ReleaseQuarantined of the discarded file", err)
	want("released after the discard", map[string]bool{df.Incoming: false})
	if id, _ := e.waits(df.Incoming); id != late.ID {
		e.Errorf("the file released after the discard waits for %q, want %q", id, late.ID)
	}

	if got, err := e.p.IncomingTraces(e.ctx, nil); err != nil || len(got) != 0 {
		e.Errorf("IncomingTraces of no place = %v, %v; want none", got, err)
	}
	_, err = e.p.IncomingTraces(e.ctx, make([]string, tenant.MaxIncomingTraces+1))
	e.wantKind("IncomingTraces of too many places", err, fault.Invalid)
}

// testIncomingTraceOrder guards that a store orders the traces of a place
// by its own writes, not by the times they carry: a record written after a
// release into no reception, dated an hour before it as a clock set back
// would, follows it, so the file no longer waits for the release; and a
// record written before a release, dated an hour after it as a clock set
// ahead would, does not, so the file still waits.
func testIncomingTraceOrder(e *penv) {
	e.createReceiver("a", "store", 11112)
	const hour = 3600
	released := e.heldFile("a", 13, 40)
	_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{released}, nil)
	e.ok("HoldFiles", err)
	_, err = e.p.ReleaseQuarantined(e.ctx, released.ID, tenant.ReleaseAsIs, "", "ordered-1", at(100), e.audit(), nil)
	e.ok("ReleaseQuarantined", err)
	behind := e.heldFile("a", 13, 41)
	behind.Incoming, behind.Quarantined = released.Incoming, at(100-hour)
	_, err = e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{behind}, nil)
	e.ok("HoldFiles after the release", err)
	_, err = e.p.RejectQuarantined(e.ctx, behind.ID, "a stray file", at(100-hour), e.audit(), nil)
	e.ok("RejectQuarantined after the release", err)
	if id, _ := e.waits(released.Incoming); id != "" {
		e.Errorf("a record written after the release, dated before it, left the file waiting for %q, want for none", id)
	}
	if got := e.letGo(released.Incoming); !got[released.Incoming] {
		e.Errorf("a record rejected after the release, dated before it, did not let the place %q go", released.Incoming)
	}

	ahead := e.heldFile("a", 14, 42)
	ahead.Quarantined = at(200 + hour)
	_, err = e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{ahead}, nil)
	e.ok("HoldFiles before the release", err)
	_, err = e.p.RejectQuarantined(e.ctx, ahead.ID, "a stray file", at(200+hour), e.audit(), nil)
	e.ok("RejectQuarantined before the release", err)
	later := e.heldFile("a", 14, 43)
	later.Incoming, later.Quarantined = ahead.Incoming, at(150)
	_, err = e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{later}, nil)
	e.ok("HoldFiles of the file released", err)
	_, err = e.p.ReleaseQuarantined(e.ctx, later.ID, tenant.ReleaseAsIs, "", "ordered-2", at(200), e.audit(), nil)
	e.ok("ReleaseQuarantined", err)
	if id, _ := e.waits(ahead.Incoming); id != later.ID {
		e.Errorf("a record written before the release, dated after it, left the file waiting for %q, want for %q", id, later.ID)
	}
}

// testReceivedPlaces guards where a store says the row of a received file
// points: at the first copy's place for a second copy of the same UID and
// checksum in the same reception, and nowhere for another file, checksum or
// reception. It asks nothing for no file and refuses more than a batch.
func testReceivedPlaces(e *penv) {
	e.createReceiver("a", "store", 11112)
	r, other := e.openReception("a", 2, at(10)), e.openReception("a", 3, at(10))
	first, alone := file(r, 2, 20), file(other, 3, 30)
	_, err := e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{first, alone}, at(11), nil)
	e.ok("AddReceivedFiles", err)
	again, changed, elsewhere := first, first, first
	again.Incoming = file(r, 2, 21).Incoming
	changed.SHA256 = file(r, 2, 22).SHA256
	elsewhere.ReceptionID = other.ID
	added, err := e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{again}, at(12), nil)
	e.ok("AddReceivedFiles of a second copy", err)
	if added != 0 || again.Incoming == first.Incoming {
		e.Fatalf("the second copy at %q added %d rows, want none, at another place", again.Incoming, added)
	}
	got, err := e.p.ReceivedPlaces(e.ctx, []tenant.ReceivedFile{again, changed, alone, elsewhere, first})
	e.ok("ReceivedPlaces", err)
	if want := []string{first.Incoming, "", alone.Incoming, "", first.Incoming}; !slices.Equal(got, want) {
		e.Errorf("ReceivedPlaces = %q, want %q", got, want)
	}
	if got, err := e.p.ReceivedPlaces(e.ctx, nil); err != nil || len(got) != 0 {
		e.Errorf("ReceivedPlaces of no file = %v, %v; want none", got, err)
	}
	_, err = e.p.ReceivedPlaces(e.ctx, make([]tenant.ReceivedFile, tenant.MaxReceivedBatch+1))
	e.wantKind("ReceivedPlaces of too many files", err, fault.Invalid)
}
