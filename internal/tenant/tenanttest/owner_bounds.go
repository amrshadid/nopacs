// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	"sync"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// The race of a bound per owner: how many creates meet at once, the bound
// they meet, and how often it is tried, each time by another owner, since
// creates that happen to follow each other prove nothing. The bound is 1, so
// any two that meet pass it: a driver that runs as many transactions at once
// as the bound is would hide the race.
const (
	raceCreates = 24
	raceBound   = 1
	raceRounds  = 4
)

// raceToTheBound runs raceCreates creates of one owner at once, raceRounds
// times, each with an audit entry of its own, and fails unless each round
// stored exactly raceBound and refused every other as a Precondition failure
// with no audit entry. n numbers the create among all of them.
func (e *cenv) raceToTheBound(what string, create func(owner string, n int, audit master.AuditEntry) error) {
	e.Helper()
	for round := range raceRounds {
		owner := fmt.Sprintf("Racer%07d", round)
		audits, errs := make([]master.AuditEntry, raceCreates), make([]error, raceCreates)
		for i := range audits {
			audits[i] = e.audit()
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range raceCreates {
			wg.Go(func() {
				<-start
				errs[i] = create(owner, round*raceCreates+i, audits[i])
			})
		}
		close(start)
		wg.Wait()
		written, stored := e.auditIDs(), 0
		for i, err := range errs {
			if err == nil {
				stored++
			} else {
				e.wantKind(what+" past the bound", err, fault.Precondition)
			}
			if written[audits[i].ID] != (err == nil) {
				e.Errorf("%s %d answered %v, and its audit entry is written: %v", what, i, err, written[audits[i].ID])
			}
		}
		if stored != raceBound {
			e.Errorf("%d creates of a %s at once stored %d, want the bound, %d", raceCreates, what, stored, raceBound)
		}
	}
}

// testOwnerBoundsHoldAtOnce guards the bounds per key of open study links and
// of live download packages against creates that arrive together: each counts
// what the one before it stored, so the bound is never passed, however the
// creates meet.
func testOwnerBoundsHoldAtOnce(e *cenv) {
	a, _ := e.setupTwo()
	se, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1")
	e.ok("CatalogStudy", err)
	e.raceToTheBound("study link", func(owner string, n int, audit master.AuditEntry) error {
		l := newStudyLink(fmt.Sprintf("race-%d", n), 100+n, se)
		l.OwnerKey, l.MaxPerOwner = owner, raceBound
		_, err := e.p.CreateStudyLink(e.ctx, l, at(50), audit)
		return err
	})
	members := e.membersOf(a.files...)
	e.raceToTheBound("download package", func(owner string, n int, audit master.AuditEntry) error {
		p := newPackage(fmt.Sprintf("race-%d", n), 100+n)
		p.OwnerKey, p.MaxPerOwner = owner, raceBound
		_, err := e.p.CreatePackage(e.ctx, p, members, nil, at(50), audit)
		return err
	})
}
