// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// checkRejections runs every case of TestRejectionNotesWithHighdicom on one
// rig; grep says the tenant's database is in the data directory, where its
// files are searched for the original UIDs.
func checkRejections(t *testing.T, r *rejRig, grep bool) {
	n := 0
	send := func(port int, files ...string) {
		t.Helper()
		n += len(files)
		r.archived(port, n, files...)
	}
	// Studies: A (two series of two), B to E and H (one series of two),
	// K (one series through each of other and plain), F (two series of
	// one, through the receiver that de-identifies).
	a, b, c, d, e, h := r.study("a", 2, 2), r.study("b", 1, 2), r.study("c", 1, 2), r.study("d", 1, 2), r.study("e", 1, 2), r.study("h", 1, 2)
	k, f := r.study("k", 2, 1), r.study("f", 2, 1)
	send(r.plain, concat(a.paths(), b.paths(), c.paths(), d.paths(), e.paths(), h.paths(), k.paths(1))...)
	send(r.other, k.paths(0)...)
	send(r.deid, f.paths()...)

	// 1. Each title from a listed caller. 113001 names series 1 whole and
	// one instance of series 2: one delete per instance (that of the last
	// instance series 1 shows is a delete of the series); the note itself
	// stays, as evidence.
	noteA := r.note("113001", a.paths(0, 1, 2)...)
	send(r.plain, noteA.Path)
	rejA := r.rejectionOf(noteA.Sop, done)
	if rejA.State != "REJECTION_STATE_APPLIED" || rejA.count("APPLIED") != 3 || len(rejA.CorrectionIDs) != 3 {
		t.Fatalf("113001: %+v; want applied, 3 targets applied by 3 corrections\n%s", rejA, r.child.logText())
	}
	r.waitVisible("113001", a.Study, []string{a.Files[3].Sop, noteA.Sop})
	if got := r.findCount(a.Study); got != 2 {
		t.Errorf("113001: findscu counts %d instances in the study, want 2", got)
	}
	for _, s := range []struct {
		code string
		st   rejStudy
	}{{"113037", c}, {"113038", d}} {
		nt := r.note(s.code, s.st.paths()...)
		send(r.plain, nt.Path)
		if j := r.rejectionOf(nt.Sop, done); j.count("APPLIED") != 2 {
			t.Errorf("%s: %+v; want 2 targets applied", s.code, j)
		}
		r.waitVisible(s.code, s.st.Study, []string{nt.Sop})
	}
	// 113039 deletes the note with its instances.
	noteB := r.note("113039", b.paths()...)
	send(r.plain, noteB.Path)
	rejB := r.rejectionOf(noteB.Sop, done)
	r.waitVisible("113039", b.Study, nil)
	if got := r.findCount(b.Study); got > 0 {
		t.Errorf("113039: findscu counts %d instances of a study wholly deleted", got)
	}

	// 5. A re-send of an instance a quality note hid is quarantined
	// was_rejected, its bytes not kept.
	before := len(r.quarantined())
	r.store(r.plain, "STORESCU", a.Files[0].Path)
	waitWithin(t, "the re-sent instance to be held", time.Minute, func() bool {
		q := r.quarantined()
		return len(q) == before+1 && slices.Contains(q, "QUARANTINE_REASON_WAS_REJECTED")
	})
	// After a 113039 purge the instance is archived again. The delete of
	// the series' last instance (a delete of the series) is purged before
	// those of the instances beside it, which are refused until then and
	// asked again.
	if len(rejB.CorrectionIDs) != 3 {
		t.Errorf("113039: %+v; want a delete per instance and one of the note", rejB)
	}
	waitWithin(t, "the retention deletes to be purged", 2*time.Minute, func() bool {
		all := true
		for _, id := range rejB.CorrectionIDs {
			if bytes.Contains(post(t, r.hc, "/nopacs.v1.CorrectionService/GetCorrection", `{"tenant":"`+r.tenant+`","id":"`+id+`"}`), []byte("CORRECTION_STATE_PURGED")) {
				continue
			}
			all = false
			postOnce(t, r.hc, "/nopacs.v1.CorrectionService/PurgeCorrection", `{"tenant":"`+r.tenant+`","id":"`+id+`"}`)
		}
		return all
	})
	send(r.plain, b.Files[0].Path)
	r.waitVisible("a re-send after the 113039 purge", b.Study, []string{b.Files[0].Sop})

	// 6. Undo by command shows every instance again; undo after a purge is
	// refused.
	post(t, r.hc, "/nopacs.v1.RejectionService/UndoRejection", `{"tenant":"`+r.tenant+`","id":"`+rejA.ID+`","reason":"the modality rejected the wrong series"}`)
	r.waitVisible("undo by command", a.Study, append(a.sops(), noteA.Sop))
	if status, out := postOnce(t, r.hc, "/nopacs.v1.RejectionService/UndoRejection", `{"tenant":"`+r.tenant+`","id":"`+rejB.ID+`","reason":"too late"}`); status == http.StatusOK {
		t.Errorf("undo after a purge was answered %d: %s", status, out)
	}
	// Undo by a 131360 note.
	noteE := r.note("113001", e.paths()...)
	send(r.plain, noteE.Path)
	rejE := r.rejectionOf(noteE.Sop, done)
	r.waitVisible("113001 before its withdrawal", e.Study, []string{noteE.Sop})
	withdrawE := r.note("131360", e.paths()...)
	send(r.plain, withdrawE.Path)
	r.rejectionOf(withdrawE.Sop, done)
	r.waitVisible("131360", e.Study, append(e.sops(), noteE.Sop, withdrawE.Sop))
	if j := r.rejectionOf(noteE.Sop, done); j.State != "REJECTION_STATE_UNDONE" || j.ID != rejE.ID {
		t.Errorf("the withdrawn rejection: %+v, want undone", j)
	}

	// 7. A held study: the rejection records held and hides nothing.
	post(t, r.hc, "/nopacs.v1.RetentionService/PlaceHold", `{"tenant":"`+r.tenant+`","target":{"patientLabel":"`+r.studies()[h.Study]+`"},"reason":"a hold for the check"}`)
	noteH := r.note("113001", h.paths()...)
	send(r.plain, noteH.Path)
	if j := r.rejectionOf(noteH.Sop, done); j.count("HELD") != 2 || j.count("APPLIED") != 0 {
		t.Errorf("a held study: %+v; want 2 held, none applied", j)
	}
	r.waitVisible("a held study", h.Study, append(h.sops(), noteH.Sop))

	// 8. A reference to another study and one to an instance that arrived
	// through another receiver are refused per target.
	noteK := r.note("113001", k.Files[0].Path, "+"+a.Files[3].Path)
	send(r.plain, noteK.Path)
	if j := r.rejectionOf(noteK.Sop, done); j.count("OTHER_RECEIVER") != 1 || j.count("OTHER_STUDY") != 1 || j.count("APPLIED") != 0 {
		t.Errorf("another study and receiver: %+v; want one other_receiver, one other_study", j)
	}
	r.waitVisible("another study and receiver", k.Study, append(k.sops(), noteK.Sop))

	// 9. Two quality notes, each naming part of one series, both apply:
	// the second hides the rest of the series beside the first's delete.
	s := r.study("s", 1, 3)
	send(r.plain, s.paths()...)
	noteS1 := r.note("113001", s.paths(0)...)
	send(r.plain, noteS1.Path)
	noteS2 := r.note("113001", s.paths(1, 2)...)
	send(r.plain, noteS2.Path)
	for _, x := range []struct {
		nt   rejNote
		want int
	}{{noteS1, 1}, {noteS2, 2}} {
		if j := r.rejectionOf(x.nt.Sop, done); j.State != "REJECTION_STATE_APPLIED" || j.count("APPLIED") != x.want {
			t.Errorf("two notes of one series: %+v; want applied with %d targets applied", j, x.want)
		}
	}
	r.waitVisible("two notes of one series", s.Study, []string{noteS1.Sop, noteS2.Sop})

	// 10. A withdrawal of part of a series a note hid whole.
	var pw rejStudy
	pw, n = checkPartialWithdrawal(t, r, n)

	// 4. A note before its images: those that arrive within the receiver's
	// before-storage window (20 s) are hidden as they arrive; those that
	// never come are not_found once it ends.
	g, p := r.study("g", 1, 2), r.study("p", 1, 1)
	noteG := r.note("113001", g.paths()...)
	send(r.plain, noteG.Path)
	send(r.plain, g.paths()...)
	r.waitVisible("images after their note", g.Study, []string{noteG.Sop})
	if j := r.rejectionOf(noteG.Sop, func(j rejection) bool { return j.count("APPLIED") == 2 }); j.State != "REJECTION_STATE_APPLIED" {
		t.Errorf("images after their note: %+v; want applied", j)
	}
	noteP := r.note("113001", p.paths()...)
	send(r.plain, noteP.Path)
	if j := r.rejectionOf(noteP.Sop, func(j rejection) bool { return j.count("NOT_FOUND") == 1 }); j.count("PENDING") != 0 {
		t.Errorf("an image that never came: %+v; want not_found", j)
	}

	// 2. From an unlisted caller, at a receiver with no policy, and of a
	// title not enabled: archived, nothing hidden, audited refused.
	stranger := r.note("113001", e.paths()...)
	n++
	r.store(r.plain, "STRANGER", stranger.Path)
	r.waitArchived(n)
	noPolicy := r.note("113001", k.paths(0)...)
	send(r.other, noPolicy.Path)
	for _, nt := range []rejNote{stranger, noPolicy} {
		if j := r.rejectionOf(nt.Sop, done); j.State != "REJECTION_STATE_IGNORED" || j.IgnoredReason == "" {
			t.Errorf("a note not allowed: %+v; want ignored with its reason", j)
		}
	}
	r.waitVisible("notes not allowed", e.Study, append(e.sops(), noteE.Sop, withdrawE.Sop, stranger.Sop))
	r.waitVisible("notes not allowed", k.Study, append(k.sops(), noteK.Sop, noPolicy.Sop))

	// 3 and 2. At the receiver that de-identifies: a title not enabled is
	// ignored; a quality note's original UIDs hide the archived ones.
	known := r.studies()
	worklist := r.note("113038", f.paths(0)...)
	send(r.deid, worklist.Path)
	if j := r.rejectionOf("", func(j rejection) bool { return done(j) && j.Title == "REJECTION_TITLE_INCORRECT_WORKLIST_ENTRY" }); j.State != "REJECTION_STATE_IGNORED" {
		t.Errorf("a title not enabled: %+v; want ignored", j)
	}
	noteF := r.note("113001", f.paths(0)...)
	send(r.deid, noteF.Path)
	j := r.rejectionOf("", func(j rejection) bool {
		return done(j) && j.Title == "REJECTION_TITLE_QUALITY" && j.NoteUID != noteE.Sop
	})
	if j.State != "REJECTION_STATE_APPLIED" || j.count("APPLIED") != 1 {
		t.Errorf("at the receiver that de-identifies: %+v; want 1 applied", j)
	}
	var mapped string
	for uid := range known {
		if uid != a.Study && uid != b.Study && uid != c.Study && uid != d.Study && uid != e.Study && uid != h.Study && uid != k.Study && uid != g.Study && uid != p.Study && uid != s.Study && uid != pw.Study {
			mapped = uid
		}
	}
	if mapped == "" || mapped == f.Study {
		t.Fatalf("the de-identified study was not found under a new UID: %v", known)
	}
	if got := r.visible(mapped); len(got) != 3 || slices.Contains(got, f.Files[0].Sop) {
		t.Errorf("at the receiver that de-identifies the study shows %v; want series 2 and the two notes, under new UIDs", got)
	}
	checkRejectionAudit(t, r)
	originals := concat([]string{f.Study, noteF.Sop, noteF.Series, worklist.Sop, worklist.Series}, f.sops(), []string{f.Files[0].Series, f.Files[1].Series})
	searchOriginals(t, r, originals, a.Files[3].Sop, grep)
}

// checkPartialWithdrawal guards a withdrawal (131360) of part of a series a
// quality note hid whole, one delete per instance, the last a delete of the
// series: the two instances it names are shown again and the third stays
// hidden, as DICOMweb search and retrieve and dcmtk findscu answer, its
// targets applied; the same withdrawal sent again changes nothing, its
// targets not_found. n is how many files the plain receiver archived
// before; it answers the study and how many after.
func checkPartialWithdrawal(t *testing.T, r *rejRig, n int) (rejStudy, int) {
	t.Helper()
	send := func(files ...string) {
		t.Helper()
		n += len(files)
		r.archived(r.plain, n, files...)
	}
	w := r.study("w", 1, 3)
	send(w.paths()...)
	hide := r.note("113001", w.paths()...)
	send(hide.Path)
	if j := r.rejectionOf(hide.Sop, done); j.State != "REJECTION_STATE_APPLIED" || j.count("APPLIED") != 3 {
		t.Errorf("a series hidden whole: %+v; want applied with 3 targets applied", j)
	}
	r.waitVisible("a series hidden whole", w.Study, []string{hide.Sop})
	part := r.note("131360", w.paths(0, 1)...)
	send(part.Path)
	if j := r.rejectionOf(part.Sop, done); j.count("APPLIED") != 2 || j.count("NOT_FOUND") != 0 {
		t.Errorf("a withdrawal of two instances of a series hidden whole: %+v; want both applied", j)
	}
	shown := []string{w.Files[0].Sop, w.Files[1].Sop, hide.Sop, part.Sop}
	r.waitVisible("a withdrawal of two instances of a series hidden whole", w.Study, shown)
	if got := r.findCount(w.Study); got != len(shown) {
		t.Errorf("after a withdrawal of two instances findscu counts %d instances in the study, want %d", got, len(shown))
	}
	again := r.note("131360", w.paths(0, 1)...)
	send(again.Path)
	if j := r.rejectionOf(again.Sop, done); j.count("NOT_FOUND") != 2 || j.count("APPLIED") != 0 {
		t.Errorf("the same withdrawal sent again: %+v; want both targets not_found", j)
	}
	r.waitVisible("the same withdrawal sent again", w.Study, append(shown, again.Sop))
	return w, n
}

// checkRejectionAudit guards the durable audit entry of each rejection:
// applied ones done, ignored ones refused with a reason, and no detail of
// any that reads as a UID.
func checkRejectionAudit(t *testing.T, r *rejRig) {
	t.Helper()
	var entries struct {
		Entries []struct {
			Method  string            `json:"method"`
			Outcome string            `json:"outcome"`
			Reason  string            `json:"reason"`
			Details map[string]string `json:"details"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(post(t, r.hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"tenant":"`+r.tenant+`"},"pageSize":1000}`), &entries); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, e := range entries.Entries {
		if e.Method != "dimse.Rejection" {
			continue
		}
		counts[e.Outcome]++
		for k, v := range e.Details {
			if strings.Count(v, ".") > 4 && !strings.Contains(v, ",") {
				t.Errorf("the entry of %s holds %s=%q, which reads as a UID", e.Method, k, v)
			}
		}
	}
	// Applied: A, C, D, B, E, H, K, F (8, H and K with nothing applied);
	// refused: the stranger's, the one with no policy, the title not
	// enabled.
	if counts["AUDIT_OUTCOME_REFUSED"] != 3 || counts["AUDIT_OUTCOME_DONE"] < 7 {
		t.Errorf("audit entries of rejections by outcome: %v; want 3 refused and the applied ones done", counts)
	}
}

// searchOriginals requires that no original UID the receiver that
// de-identifies was sent is in the server's log, its audit, its rejections,
// or (with grep) any file of the data directory and the storages, which
// holds the tenant's events and records; known is a
// UID archived as received, which the file search must find, so it read
// what it should.
func searchOriginals(t *testing.T, r *rejRig, originals []string, known string, grep bool) {
	t.Helper()
	surfaces := map[string][]byte{
		"the server's log": []byte(r.child.logText()),
		"the audit":        post(t, r.hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"tenant":"`+r.tenant+`"},"pageSize":1000}`),
		"the rejections":   post(t, r.hc, "/nopacs.v1.RejectionService/ListRejections", `{"tenant":"`+r.tenant+`","pageSize":1000}`),
	}
	for name, b := range surfaces {
		for _, u := range originals {
			if bytes.Contains(b, []byte(u)) {
				t.Errorf("%s holds the original UID %s", name, u)
			}
		}
	}
	if !grep {
		return
	}
	found := false
	for _, dir := range []string{r.dataDir, r.roots} {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error { // #nosec G703 -- the test's own data directory.
			if err != nil || d.IsDir() || d.Type()&fs.ModeSocket != 0 {
				return nil
			}
			b, err := os.ReadFile(p) // #nosec G304 G122 -- the test's own data directory.
			if err != nil {
				return nil
			}
			for _, u := range originals {
				if bytes.Contains(b, []byte(u)) {
					t.Errorf("%s holds the original UID %s", p, u)
				}
			}
			found = found || bytes.Contains(b, []byte(known))
			return nil
		})
	}
	if !found {
		t.Error("no file searched holds a UID archived as received: the search read nothing it should")
	}
}
