// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testScrubReadDamage guards RecordReadDamage, which records a damaged
// instance's object that a read found with no scrub unit: it makes the
// finding under the job "read" and marks the instance, as a scrub's finding
// does, and counts no job's tally; the same object found again by another
// read writes nothing (the finding keeps its time); a scrub's clear of the
// object ends it and the mark, after which a later read makes a finding of
// its own; a second read that began before that clear records nothing,
// since the bytes it read may be the ones mended since; a key the catalog
// does not hold for the instance, and a storage that does not hold the
// series, record nothing; and a finding of another kind, one with no found
// checksum, or one whose second read began after it was recorded, is
// refused.
func testScrubReadDamage(e *senv) {
	e.scrubSetup()
	e.createScrub("s1", "store", at(100))
	e.listScrub(at(100))
	w, series, ins := e.scrubSeries(at(110))
	path := series.Path
	before := e.tallies("s1")
	recSince := func(in tenant.SeriesInstance, storage, key string, since, now int) (tenant.ScrubFinding, bool, error) {
		f := finding("ignored", tenant.FindingDamaged, path, in)
		f.Storage, f.Key = storage, key
		r := tenant.ReadDamageRecord{Finding: f, Now: at(now)}
		if since > 0 {
			r.Since = at(since)
		}
		return e.p.RecordReadDamage(e.ctx, r)
	}
	rec := func(in tenant.SeriesInstance, storage, key string, now int) (tenant.ScrubFinding, bool, error) {
		return recSince(in, storage, key, 0, now)
	}
	got, made, err := rec(ins[0], "store", ins[0].Key, 120)
	e.ok("RecordReadDamage", err)
	if !made || got.Job != tenant.ReadFindingJob || got.LastJob != tenant.ReadFindingJob || !got.Holds() || got.Kind != tenant.FindingDamaged ||
		got.Key != ins[0].Key || got.SOPInstanceUID != ins[0].SOPInstanceUID || *got.FoundSize != ins[0].Size+1 || got.FoundSHA256 != sum(9999) ||
		!got.Found.Equal(at(120)) || got.ReplicaOf != "" {
		e.Errorf("a finding a read recorded reads %+v (made %v)", got, made)
	}
	if got := fmt.Sprint(e.marked(path, ins)); got != "[true false false]" {
		e.Errorf("the catalog reads the marks as %s, want the instance marked", got)
	}
	marks, err := e.p.DamagedInstances(e.ctx, []string{ins[0].SOPInstanceUID})
	e.ok("DamagedInstances", err)
	if marks[ins[0].SOPInstanceUID] != got.ID {
		e.Errorf("the instance is marked by %q, want the read's finding %q", marks[ins[0].SOPInstanceUID], got.ID)
	}
	if after := e.tallies("s1"); after != before {
		e.Errorf("the scrub's tallies changed from %s to %s by a read's finding", before, after)
	}
	again, made, err := rec(ins[0], "store", ins[0].Key, 130)
	e.ok("RecordReadDamage found again", err)
	if made || again.ID != got.ID || !again.LastSeen.Equal(got.LastSeen) || !again.Found.Equal(at(120)) {
		e.Errorf("the object found again reads %+v (made %v), want the same finding untouched", again, made)
	}
	open, _, err := e.p.ListScrubFindings(e.ctx, tenant.ScrubFindingFilter{}, firstPage(10))
	e.ok("ListScrubFindings", err)
	if len(open) != 1 {
		e.Errorf("%d findings hold after two reads of one object, want one", len(open))
	}
	for name, c := range map[string]struct {
		in           tenant.SeriesInstance
		storage, key string
	}{
		"a key the catalog does not hold for the instance": {ins[0], "store", ins[1].Key},
		"a storage that does not hold the series":          {ins[1], "cold", ins[1].Key},
		"a storage the tenant does not have":               {ins[1], "nowhere", ins[1].Key},
	} {
		f, made, err := rec(c.in, c.storage, c.key, 140)
		if e.ok("RecordReadDamage of "+name, err); made || f.ID != "" {
			e.Errorf("%s recorded %+v (made %v), want nothing", name, f, made)
		}
	}
	if got := fmt.Sprint(e.marked(path, ins)); got != "[true false false]" {
		e.Errorf("after refused records the marks read %s, want only the first instance", got)
	}
	n, err := e.p.ClearObjectFindings(e.ctx, w.Fence(), "store", ins[0].Key, []tenant.ScrubFindingKind{tenant.FindingDamaged}, at(150))
	if e.ok("ClearObjectFindings", err); n != 1 {
		e.Errorf("a scrub cleared %d findings of the object a read recorded, want 1", n)
	}
	if got := fmt.Sprint(e.marked(path, ins)); got != "[false false false]" {
		e.Errorf("after the clear the marks read %s", got)
	}
	late, made, err := recSince(ins[0], "store", ins[0].Key, 145, 155)
	if e.ok("RecordReadDamage of a second read begun before a clear", err); made || late.ID != "" ||
		fmt.Sprint(e.marked(path, ins)) != "[false false false]" {
		e.Errorf("a second read begun before the clear recorded %+v (made %v), want nothing and no mark", late, made)
	}
	next, made, err := recSince(ins[0], "store", ins[0].Key, 155, 160)
	e.ok("RecordReadDamage after a clear", err)
	if !made || next.ID == got.ID || !next.Holds() || fmt.Sprint(e.marked(path, ins)) != "[true false false]" {
		e.Errorf("the object found again after a clear reads %+v (made %v), want a finding of its own marking it", next, made)
	}
	bad := finding("x", tenant.FindingMissing, path, ins[1])
	_, _, err = e.p.RecordReadDamage(e.ctx, tenant.ReadDamageRecord{Finding: bad, Now: at(170)})
	e.wantKind("a read recording a missing object", err, fault.Invalid)
	bad = finding("x", tenant.FindingDamaged, path, ins[1])
	bad.FoundSHA256 = tenant.SHA256{}
	_, _, err = e.p.RecordReadDamage(e.ctx, tenant.ReadDamageRecord{Finding: bad, Now: at(170)})
	e.wantKind("a read recording damage with no found checksum", err, fault.Invalid)
	_, _, err = recSince(ins[1], "store", ins[1].Key, 180, 170)
	e.wantKind("a second read begun after its record", err, fault.Invalid)
}
