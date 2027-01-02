// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"time"

	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// fileStudy is the study of a landed file, in each form its rows could hold
// it: as received, and remapped at a receiver that de-identifies. Both are
// kept there, since a result joined to an archived study is filed under its
// UID as received, and whether a file joins may change from one check to the
// next. The zero value is a study that is not known.
type fileStudy struct {
	asReceived string
	// remapped is empty when it was not made: the study is known from a check
	// at a receiver that archives as received, or from the file's source only.
	remapped string
}

// headerStudy returns the study the header names, in every form place could
// give it at a receiver that de-identifies, with keys, or not. It is not known
// when its UID is one the receiver holds the file for (headerHold).
//
// It is known of a file held for anything else in its header too, also when its
// source told another study (toldOtherwise): no check of these bytes files them
// under the told one, the record names the header's, and a release files them
// there.
func headerStudy(h *header.Header, deidentifies bool, keys engine.Keys) fileStudy {
	study, _ := h.UID(header.StudyUID)
	if !uid.Valid(study) || deidentifies && underStandardRoot(study) {
		return fileStudy{}
	}
	s := fileStudy{asReceived: study}
	if deidentifies {
		s.remapped = remapPlacingUID(keys, study)
	}
	return s
}

// known reports whether anything is known of the study.
func (s fileStudy) known() bool { return s.asReceived != "" || s.remapped != "" }

// mayBe reports whether a file of s may be one of the reception of study, at a
// receiver that de-identifies now or not. Only a study certain to be another
// answers false: a reception that closes without one of its own files splits
// the study, and one that waits for another's closes late.
func (s fileStudy) mayBe(study string, deidentifies bool) bool {
	return !s.known() || study == s.asReceived || study == s.remapped || deidentifies && s.remapped == ""
}

// of reports whether the study is known to be that of uid, in either form.
func (s fileStudy) of(uid tenant.PreparedUID) bool {
	remapped, asReceived := uid.ArchivedForms()
	for _, u := range []string{s.asReceived, s.remapped} {
		if u != "" && (u == remapped || u == asReceived) {
			return true
		}
	}
	return false
}

// heldMark is a file on the retry list as the quiet step sees it: when it
// first failed, and what is known of its study.
type heldMark struct {
	since time.Time
	study fileStudy
}

// studyKnown returns what is known of the file's study: what a check read in
// its header, or before that what its source read of it. A file whose whole
// header says another study than its source did is held (toldOtherwise), so the
// told one is never that of another reception.
func (l landed) studyKnown() fileStudy {
	if l.study.known() {
		return l.study
	}
	return fileStudy{asReceived: l.told.StudyUID}
}

// later puts a landed file whose check could not decide on the retry list,
// checked again after the retry interval. No reception was chosen for it,
// so it is counted against its receiver: that receiver's receptions wait for
// it (awaiting), up to the retry grace, unless it is known to be of another
// study. since is when it first failed, zero for now.
func (b *batcher) later(l landed, since time.Time) {
	if since.IsZero() {
		since = b.p.now()
	}
	b.mu.Lock()
	b.seq++
	e := retryEntry{l: l, seq: b.seq, since: since, undecided: true}
	addMark(b.undecided, l.receiver, e.seq, heldMark{since: e.since, study: l.studyKnown()})
	b.retry = append(b.retry, e)
	b.mu.Unlock()
}

// laterAgain puts back on the retry list a file whose check failed again,
// under the seq and the first failure it had. An undecided one is counted by
// what is known of its study now: this check may have read the header an
// earlier one could not.
func (b *batcher) laterAgain(e retryEntry) {
	b.mu.Lock()
	if e.undecided {
		addMark(b.undecided, e.l.receiver, e.seq, heldMark{since: e.since, study: e.l.studyKnown()})
	}
	b.retry = append(b.retry, e)
	b.mu.Unlock()
}

// MintedFiles returns where files of the UID made for a prepared study are
// that the pipeline took and the database does not show yet: their senders were
// answered, and their rows or records are not written. A study given another
// UID meanwhile would leave them to the naming rule's labels.
//
// It reads memory only, which is enough since one server serves a tenant, and
// takes no lock held over a read or write of the database, so a transaction may
// call it. The caller looks in the database after it, never before: a file
// leaves the pipeline's lists only once its reception, its row or its record is
// committed, so one of the two looks sees it, but for two kinds of file that
// wait on the disk for the next start, which are in neither: one with no row
// that the disk could not give when the server started (unkept), and one to be
// held whose record's id another record has (writeHolds). Each is logged as an
// error, and its study may be given another UID meanwhile.
//
// A file whose study is not known may be of any. It is told for
// tenant.MaxReleasedWait at most, since one whose header can never be read
// would keep every prepared study from another UID for good.
func (p *Pipeline) MintedFiles(uid tenant.PreparedUID) tenant.MintedFiles {
	b, now := p.batch, p.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.holds {
		if (fileStudy{asReceived: s}).of(uid) {
			return tenant.MintedArriving
		}
	}
	for _, set := range b.open {
		for _, s := range set {
			if (fileStudy{asReceived: s}).of(uid) {
				return tenant.MintedArriving
			}
		}
	}
	at := tenant.MintedNone
	for _, sets := range []map[string]map[uint64]heldMark{b.waiting, b.undecided} {
		for _, set := range sets {
			for _, m := range set {
				switch {
				case m.study.of(uid):
					return tenant.MintedArriving
				case !m.study.known() && now.Sub(m.since) < tenant.MaxReleasedWait:
					at = tenant.MintedUndecided
				}
			}
		}
	}
	return at
}
