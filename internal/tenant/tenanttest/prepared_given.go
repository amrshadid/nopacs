// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// give gives the study of the UID of n the labels as an upload does to a
// receiver that de-identifies, at the second given, for 100000 seconds, and
// returns the id a record it makes would have and the id of its audit entry.
func (e *penv) give(p tenant.Pipeline, patient, study string, n, seconds int) (string, string, error) {
	s := newPreparedStudy(patient, study, n, seconds)
	s.Source, s.Expires = tenant.PreparedByUpload, at(seconds+100000)
	a := e.audit()
	a.Object = s.ID
	return s.ID, a.ID, p.GiveStudyLabels(e.ctx, s, true, mintedAs(1), a, nil)
}

// entryOf returns the audit entry of the id, and false when there is none.
func (e *penv) entryOf(id string) (master.AuditEntry, bool) {
	e.Helper()
	all := e.allAudit(master.AuditFilter{})
	i := slices.IndexFunc(all, func(a master.AuditEntry) bool { return a.ID == id })
	if i < 0 {
		return master.AuditEntry{}, false
	}
	return all[i], true
}

// wantOtherLabels fails unless err is the Conflict of a study that has other
// labels, naming none of them.
func (e *penv) wantOtherLabels(what string, err error) {
	e.Helper()
	e.wantKind(what, err, fault.Conflict)
	if err == nil {
		return
	}
	if m := fault.Message(err); strings.Contains(m, "pat-") || strings.Contains(m, "stu-") || strings.Contains(m, "2.25.") {
		e.Errorf("%s: the refusal names a label or a UID: %q", what, m)
	}
}

// testPreparedGiven guards the labels an upload gives with its files, while
// they wait: the first upload stores a study made by an upload, with its audit
// entry; the same labels again change and record nothing; the patient's label
// alone is the same when the patient is; other labels for the study, and its
// labels for another study, are a Conflict that changes nothing; and labels
// given again near their end wait as long as new ones, their patient too.
func testPreparedGiven(e *penv) {
	id, entry, err := e.give(e.p, "pat-01", "stu-1", 1, 10)
	e.ok("the first upload", err)
	s := e.wantStudyState("after the first upload", id, tenant.PreparedWaiting)
	if s.PatientLabel != "pat-01" || s.Label != "stu-1" || !s.UIDGiven || s.Source != tenant.PreparedByUpload {
		e.Errorf("the upload stored %+v", s)
	}
	if a, ok := e.entryOf(entry); !ok || a.Object != id || a.Details[tenant.DetailPreparedSource] != "upload" || a.Details[tenant.DetailPreparedUIDGiven] != "true" {
		e.Errorf("the upload's entry is %+v, %v", a, ok)
	}
	for _, study := range []string{"stu-1", ""} {
		_, again, err := e.give(e.p, "pat-01", study, 1, 20)
		e.ok("the upload again with the study label "+study, err)
		if _, ok := e.entryOf(again); ok {
			e.Errorf("an upload that changed nothing left an entry")
		}
	}
	for what, l := range map[string][2]string{
		"another study label": {"pat-01", "stu-2"}, "another patient label": {"pat-02", "stu-1"}, "another patient alone": {"pat-02", ""},
		"the patient in another case": {"PAT-01", "stu-1"}, "the study in another case": {"pat-01", "STU-1"},
	} {
		_, _, err := e.give(e.p, l[0], l[1], 1, 30)
		e.wantOtherLabels("the same study with "+what, err)
	}
	_, _, err = e.give(e.p, "pat-01", "stu-1", 2, 31)
	e.wantOtherLabels("another study with the labels", err)
	if now := e.wantStudyState("after the refusals", id, tenant.PreparedWaiting); now != s {
		e.Errorf("the refusals changed the study to %+v, want %+v", now, s)
	}

	// Past its expiry and not yet removed, its files would be matched to
	// nothing: the upload gives it its time anew.
	_, late, err := e.give(e.p, "pat-01", "stu-1", 1, 100020)
	e.ok("the upload after the expiry", err)
	kept := e.wantStudyState("after the late upload", id, tenant.PreparedWaiting)
	if !kept.Expires.Equal(at(200020)) || !slices.Equal(e.matches(joinDigest(2), 100030), []string{id}) {
		e.Errorf("the study waits until %v, want %v, and is found", kept.Expires, at(200020))
	}
	if p, err := e.p.PreparedPatient(e.ctx, s.PatientID); err != nil || !p.Expires.Equal(at(200020)) {
		e.Errorf("its patient waits until %v (%v), want as long", p.Expires, err)
	}
	if a, ok := e.entryOf(late); !ok || a.Object != id {
		e.Errorf("the longer wait's entry is %+v, %v; want one of the study's id", a, ok)
	}
	if names, _ := e.preparedEvents(); !slices.Equal(names, []string{"study_prepared " + id, "prepared_changed " + id}) {
		e.Errorf("the events are %v", names)
	}
}

// testPreparedGivenToMinted guards labels an upload gives that wait for a UID
// the server made: the study takes the upload's UID, once, with an entry of
// its own id; the labels in another case, or of a study whose UID a caller
// gave, are a Conflict; and with the patient's label alone nothing is bound.
func testPreparedGivenToMinted(e *penv) {
	minted := newPreparedStudy("pat-01", "stu-1", 1, 10)
	minted.UIDGiven = false
	s := e.prepare(minted)
	e.prepare(newPreparedStudy("pat-01", "stu-2", 2, 11))
	_, _, err := e.give(e.p, "pat-01", "STU-1", 3, 20)
	e.wantKind("the labels in another case", err, fault.Conflict)
	_, _, err = e.give(e.p, "pat-01", "stu-2", 3, 20)
	e.wantKind("the labels of a study with a UID given", err, fault.Conflict)
	alone, _, err := e.give(e.p, "pat-01", "", 4, 21)
	e.ok("the patient alone", err)
	if got := e.wantStudyState("of the patient alone", alone, tenant.PreparedWaiting); got.Label != "" || got.PatientID != s.PatientID {
		e.Errorf("the patient's label alone stored %+v", got)
	}
	_, entry, err := e.give(e.p, "pat-01", "stu-1", 3, 22)
	e.ok("the labels of the minted study", err)
	if got := e.wantStudyState("after the upload", s.ID, tenant.PreparedWaiting); !got.UIDGiven {
		e.Errorf("the minted study was not given the UID: %+v", got)
	}
	if !slices.Equal(e.matches(joinDigest(6), 30), []string{s.ID}) || len(e.matches(joinDigest(2), 30)) != 0 {
		e.Error("the study is not found by the upload's UID, or still by the one made for it")
	}
	if a, ok := e.entryOf(entry); !ok || a.Object != s.ID {
		e.Errorf("the entry is %+v, %v; want one of the study's id", a, ok)
	}
	_, _, err = e.give(e.p, "pat-01", "stu-1", 5, 23)
	e.wantKind("a second UID for the labels", err, fault.Conflict)
}

// testPreparedMintedArriving guards files sent with the UID the server made for
// a study: while a reception not ended brings that UID, in either form it could
// be archived under, or was given the study's id, neither a bind nor an
// upload's labels give the study another UID, which would leave those files to
// the naming rule's labels; the study stays as it was. So it is once that
// reception ended with files that can still be archived: held in quarantine,
// until each is rejected, or in a reception that failed, until it is discarded.
func testPreparedMintedArriving(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	made := func(study string, n int) tenant.PreparedStudy {
		s := newPreparedStudy("pat-01", study, n, 10)
		s.UIDGiven = false
		return e.prepare(s)
	}
	remapped, asReceived, named := made("stu-1", 1), made("stu-2", 2), made("stu-3", 3)
	e.openReception("recv-a", 1, at(11))
	_, archivedAs := preparedUID(2).ArchivedForms()
	_, _, err := e.p.OpenReception(e.ctx, "recv-a", archivedAs, e.id("rc"), at(11))
	e.ok("OpenReception as received", err)
	// The reception given the id is of another UID here, so that its id alone
	// is what refuses.
	_, err = e.arrive(8, "pat-01", "stu-3", tenant.PreparedIDs{Patient: named.PatientID, Study: named.ID})
	e.ok("the reception given the study's id", err)
	for i, c := range []struct {
		what  string
		study tenant.PreparedStudy
	}{{"the made UID arriving remapped", remapped}, {"the made UID arriving as received", asReceived}, {"a reception given the study's id", named}} {
		_, err := e.p.BindPreparedStudy(e.ctx, c.study.ID, preparedUID(20+i), mintedAs(i+1), at(50), e.audit(), nil)
		e.wantPrecondition(c.what+", a bind", err)
		s := newPreparedStudy("pat-01", c.study.Label, 20+i, 50)
		s.Source = tenant.PreparedByUpload
		e.wantPrecondition(c.what+", an upload's labels", e.p.GiveStudyLabels(e.ctx, s, true, mintedAs(i+1), e.audit(), nil))
		if got := e.wantStudyState(c.what, c.study.ID, tenant.PreparedWaiting); got != c.study {
			e.Errorf("%s: the study is %+v, want it as it was, %+v", c.what, got, c.study)
		}
	}
	e.mintedEnded(made)
}

// mintedEnded is testPreparedMintedArriving for receptions that ended: refused
// with what to do about their files, then, those let go, given another UID.
func (e *penv) mintedEnded(made func(string, int) tenant.PreparedStudy) {
	e.Helper()
	for i, form := range []string{"remapped", "as received"} {
		n := 50 + 2*i
		uidForm := func(n int) string {
			a, b := preparedUID(n).ArchivedForms()
			return []string{a, b}[i]
		}
		end := func(n int, event reception.Event) tenant.Reception {
			r, _, err := e.p.OpenReception(e.ctx, "recv-a", uidForm(n), e.id("rc"), at(60))
			e.ok("OpenReception", err)
			step := tenant.ReceptionStep{ID: r.ID, From: r.State, Event: event, At: at(61)}
			if event == reception.Fail {
				step.Failure = "storage unreachable"
			}
			r, err = e.p.StepReception(e.ctx, step, nil)
			e.ok("StepReception "+string(event), err)
			return r
		}
		// refusedThen asks for another UID while the files are there, and
		// again once letGo let them go.
		refusedThen := func(what string, n int, says string, files func(), letGo func()) {
			s := made(fmt.Sprintf("stu-%d", n), n)
			files()
			_, err := e.p.BindPreparedStudy(e.ctx, s.ID, preparedUID(20+n), mintedAs(n), at(70), e.audit(), nil)
			e.wantPrecondition(what+", a bind", err)
			up := newPreparedStudy("pat-01", s.Label, 20+n, 70)
			up.Source = tenant.PreparedByUpload
			given := e.p.GiveStudyLabels(e.ctx, up, true, mintedAs(n), e.audit(), nil)
			e.wantPrecondition(what+", an upload's labels", given)
			if err != nil && !strings.Contains(fault.Message(err), says) || given != nil && !strings.Contains(fault.Message(given), says) {
				e.Errorf("%s: refused with %v and %v, want what to do: %q", what, err, given, says)
			}
			letGo()
			e.ok(what+", let go, a bind", second(e.p.BindPreparedStudy(e.ctx, s.ID, preparedUID(20+n), mintedAs(n), at(80), e.audit(), nil)))
		}
		var held tenant.QuarantinedFile
		refusedThen("a file held, "+form, n, "release them to a receiver that accepts given labels, or reject them", func() {
			held = e.differentFile("recv-a", end(n, reception.Quarantine).ID, 100+n)
			held.StudyUID = uidForm(n)
			gone := tenant.QuarantinedFile{ID: e.id("q"), Reason: tenant.QuarantineTooLarge, Receiver: "recv-a", Size: 9000, StudyUID: uidForm(n), Quarantined: at(62)}
			_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{held, gone}, nil)
			e.ok("HoldFiles", err)
		}, func() {
			// The record left holds no bytes, so nothing of it can be archived.
			_, err := e.p.RejectQuarantined(e.ctx, held.ID, "not wanted", at(75), e.audit(), nil)
			e.ok("RejectQuarantined", err)
		})
		var failed tenant.Reception
		refusedThen("a reception that failed, "+form, n+1, "retry or discard", func() { failed = end(n+1, reception.Fail) }, func() {
			_, err := e.p.DiscardReception(e.ctx, failed.ID, "not wanted", at(75), e.audit(), nil)
			e.ok("DiscardReception", err)
		})
	}
}

// second returns the error of a call whose answer a test does not read.
func second[T any](_ T, err error) error { return err }

// testPreparedBoundWhileNamed guards files matched by the UID made for a study
// that was given another before their identify step: the step is refused, to be
// run again, so one record never names two studies; and with what the record
// says now it is taken.
func testPreparedBoundWhileNamed(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	n := newPreparedStudy("pat-01", "stu-1", 1, 10)
	n.UIDGiven = false
	s := e.prepare(n)
	matched := tenant.PreparedIDs{Patient: s.PatientID, Study: s.ID}
	e.ok("the bind", second(e.p.BindPreparedStudy(e.ctx, s.ID, preparedUID(2), mintedAs(1), at(11), e.audit(), nil)))
	r := e.stepTo(e.openReception("recv-a", 1, at(12)), reception.Complete, "store")
	step := tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Identify, At: at(400),
		PatientLabel: "pat-01", StudyLabel: "stu-1", Storage: "store", Prepared: matched, PreparedUIDGiven: s.UIDGiven}
	_, err := e.p.StepReception(e.ctx, step, nil)
	e.wantPrecondition("the step of files matched before the bind", err)
	if got, _, err := e.p.Reception(e.ctx, r.ID); err != nil || got.State != reception.Complete || got.Prepared != (tenant.PreparedIDs{}) {
		e.Errorf("the refused step left the reception %s with %+v (%v)", got.State, got.Prepared, err)
	}
	_, err = e.arrive(2, "pat-01", "stu-1", matched)
	e.ok("the step of files of the UID given", err)
}

// testPreparedOfOneMaker guards the bound of the studies one maker prepares:
// those waiting that any of its keys made are counted, and nobody else's; past
// it a new one is a precondition failure, while the labels of one that waits
// are still taken.
func testPreparedOfOneMaker(e *penv) {
	const first, next = "k00000000071", "k00000000072"
	give := func(key, study string, n int, keys ...string) error {
		s := newPreparedStudy("pat-01", study, n, 10)
		s.Source, s.KeyID, s.MakerKeys, s.MaxOfMaker = tenant.PreparedByUpload, key, keys, 2
		return e.p.GiveStudyLabels(e.ctx, s, true, mintedAs(90), e.audit(), nil)
	}
	e.prepare(newPreparedStudy("pat-01", "stu-9", 9, 10))
	e.ok("the first", give(first, "stu-1", 1, first))
	e.ok("the second, by the key it was rotated to", give(next, "stu-2", 2, next, first))
	e.wantPrecondition("a third", give(next, "stu-3", 3, next, first))
	e.ok("the second again", give(next, "stu-2", 2, next, first))
	e.ok("another maker's", give("k00000000073", "stu-3", 3, "k00000000073"))
}

// testPreparedGivenArchived guards labels an upload gives a study the catalog
// has: the ones it has are taken and store nothing, so files sent again or
// late join it; others are a Conflict, whether the study was archived under
// them or under labels the naming rule made; so are the labels of an archived
// study given to another, and a study archived in the form of another kind of
// receiver; and a study whose files are arriving unlabeled is refused.
func testPreparedGivenArchived(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	id, _, err := e.give(e.p, "pat-01", "stu-1", 1, 10)
	e.ok("the first upload", err)
	s := e.wantStudyState("before its files", id, tenant.PreparedWaiting)
	e.archiveAs(1, "pat-01", "stu-1", tenant.CatalogIDs{Patient: s.PatientID, Study: s.ID, Series: tenant.NewSeriesID()})
	e.wantStudyState("with its files", id, tenant.PreparedFilled)
	studies, patients := e.countPrepared()
	for _, study := range []string{"stu-1", ""} {
		_, entry, err := e.give(e.p, "pat-01", study, 1, 2000)
		e.ok("the upload again once archived, study label "+study, err)
		if _, ok := e.entryOf(entry); ok {
			e.Error("labels an archived study has left an entry")
		}
	}
	_, _, err = e.give(e.p, "pat-01", "stu-9", 1, 2001)
	e.wantOtherLabels("the archived study with another label", err)
	_, _, err = e.give(e.p, "pat-09", "", 1, 2001)
	e.wantOtherLabels("the archived study with another patient", err)
	_, _, err = e.give(e.p, "pat-01", "stu-1", 2, 2002)
	e.wantOtherLabels("another study with the archived one's labels", err)
	plain := newPreparedStudy("pat-01", "stu-1", 1, 2003)
	plain.Source = tenant.PreparedByUpload
	e.wantOtherLabels("the study at a receiver that archives as received", e.p.GiveStudyLabels(e.ctx, plain, false, mintedAs(1), e.audit(), nil))
	if a, b := e.countPrepared(); a != studies || b != patients {
		e.Errorf("the uploads left %d studies and %d patients, want %d and %d", a, b, studies, patients)
	}
	e.openReception("recv-a", 3, at(2004))
	_, _, err = e.give(e.p, "pat-03", "stu-3", 3, 2005)
	e.wantPrecondition("a study whose files are arriving without labels", err)
}

// testPreparedGivenAtOnce guards two uploads of one study at the same time,
// through two instances of the store: the same labels are taken by each and
// make one record; different ones are taken by one upload alone.
func testPreparedGivenAtOnce(e *penv, other tenant.Pipeline) {
	stores := []tenant.Pipeline{e.p, other}
	same := e.atOnce(4, stores, func(p tenant.Pipeline, _ int) error {
		_, _, err := e.give(p, "pat-01", "stu-1", 1, 10)
		return err
	})
	e.wantTaken("the same labels", same, 4, fault.Conflict)
	if n, _ := e.countPrepared(); n != 1 {
		e.Errorf("the same labels at once made %d studies, want 1", n)
	}
	differ := e.atOnce(4, stores, func(p tenant.Pipeline, i int) error {
		_, _, err := e.give(p, "pat-02", "stu-"+strconv.Itoa(i), 2, 11)
		return err
	})
	e.wantTaken("different labels", differ, 1, fault.Conflict)
}
