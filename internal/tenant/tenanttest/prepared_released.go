// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testPreparedMintedReleased guards a file released from quarantine into no
// reception, which its receiver's rules have yet to check again: while it is
// on its way its study is given no other UID, by a bind or by an upload's
// labels, in either form the UID could be archived under. The study takes one
// once a reception of it that took the file ended, once the file was held
// again and rejected, once the check is long overdue, as for a file the disk
// lost, and when the release reads as far ahead, the clock having been set back.
func testPreparedMintedReleased(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	const released = 10000
	n := 0
	for form, name := range []string{"remapped", "as received"} {
		// after asks for another UID right after the release, then again at the
		// seconds given once then has run.
		after := func(what string, seconds int, then func(studyUID, file string)) {
			e.Helper()
			n++
			what += ", " + name
			m := newPreparedStudy("pat-01", fmt.Sprintf("stu-%d", n), n, 10)
			m.UIDGiven = false
			s := e.prepare(m)
			a, b := preparedUID(n).ArchivedForms()
			uid := []string{a, b}[form]
			// With no SOP Instance UID it joins no reception when released.
			q := tenant.QuarantinedFile{ID: e.id("q"), Reason: tenant.QuarantineBadUID, Receiver: "recv-a", Size: 300, SHA256: sum(700 + n),
				StudyUID: uid, ContentKept: true, Quarantined: at(20)}
			q.Incoming = "quarantine/" + q.ID
			_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil)
			e.ok("HoldFiles", err)
			out, err := e.p.ReleaseQuarantined(e.ctx, q.ID, tenant.ReleaseAsIs, "", e.id("rc"), at(released), e.audit(), nil)
			if e.ok("ReleaseQuarantined", err); out.ReleaseReception != "" {
				e.Fatal("the release joined a reception; the check would prove nothing")
			}
			_, err = e.p.BindPreparedStudy(e.ctx, s.ID, preparedUID(100+n), mintedAs(n), at(released+1), e.audit(), nil)
			e.wantPrecondition(what+", a bind", err)
			if err != nil && !strings.Contains(fault.Message(err), "try again shortly") {
				e.Errorf("%s: refused with %q, want to try again shortly", what, fault.Message(err))
			}
			up := newPreparedStudy("pat-01", s.Label, 100+n, released+1)
			up.Source = tenant.PreparedByUpload
			e.wantPrecondition(what+", an upload's labels", e.p.GiveStudyLabels(e.ctx, up, true, mintedAs(n), e.audit(), nil))
			if got := e.wantStudyState(what, s.ID, tenant.PreparedWaiting); got != s {
				e.Errorf("%s: the study is %+v, want it as it was, %+v", what, got, s)
			}
			then(uid, q.ID)
			e.ok(what+", a bind after", second(e.p.BindPreparedStudy(e.ctx, s.ID, preparedUID(100+n), mintedAs(n), at(seconds), e.audit(), nil)))
		}
		after("taken by a reception that ended", released+30, func(uid, _ string) {
			r, _, err := e.p.OpenReception(e.ctx, "recv-a", uid, e.id("rc"), at(released+5))
			e.ok("OpenReception", err)
			_, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quarantine, At: at(released + 6)}, nil)
			e.ok("StepReception quarantine", err)
		})
		after("held again and rejected", released+30, func(uid, file string) {
			q := tenant.QuarantinedFile{ID: e.id("q"), Reason: tenant.QuarantineBadUID, Receiver: "recv-a", Size: 300, SHA256: sum(800 + n),
				StudyUID: uid, ContentKept: true, Quarantined: at(released + 5), ReleasedFrom: file}
			q.Incoming = "quarantine/" + q.ID
			_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil)
			e.ok("HoldFiles again", err)
			_, err = e.p.RejectQuarantined(e.ctx, q.ID, "not wanted", at(released+6), e.audit(), nil)
			e.ok("RejectQuarantined", err)
		})
		after("never checked", released+int(tenant.MaxReleasedWait/time.Second), func(string, string) {})
		after("the clock set back since", released-int(tenant.MaxReleasedWait/time.Second), func(string, string) {})
	}
}
