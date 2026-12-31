// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenantkey"
)

// A label a person gave a study before its files came stands where a
// receiver that de-identifies has a keyed hash, and gives up what the hash
// proved: that every file under a patient's label is of one patient, and that
// the label names nobody. Both are proven here instead. The patient's record
// keeps a digest of the identity its first files were de-identified by, and a
// file of another is held, compared by identity and never by label; and the
// labels given are searched for what the profile removed from each file. The
// profile itself runs as it does without them, keyed by the file's own
// identity.

// givenLabels is what the prepared records say of the labels files are
// archived under. The zero value is labels the naming rule made.
type givenLabels struct {
	// patient and study say which of the two labels a person gave.
	patient, study bool
	// archived says the catalog has the study, and prepared that it was
	// prepared, whichever of its labels were given.
	archived, prepared bool
	// patientID is the patient's stable id, when it has a record.
	patientID string
	// identity is the digest the patient's record keeps, empty for none.
	identity string
	// first says the catalog has no such patient yet, so the first commit
	// gives the record its identity.
	first bool
}

// byRecord says the files are the patient's by the identity its record keeps
// or takes from them, and not by the label the naming rule makes.
func (g givenLabels) byRecord() bool { return g.patient && (g.first || g.identity != "") }

// givenLabelsOf reads what the prepared records say of the labels at path, for
// the files of reception r. It asks nothing for files archived as received.
func (p *Pipeline) givenLabelsOf(ctx context.Context, r tenant.Reception, path label.Path, files []tenant.ReceivedFile) (givenLabels, error) {
	var g givenLabels
	deidentified := false
	for _, f := range files {
		deidentified = deidentified || f.Deidentified
	}
	if !deidentified {
		return g, nil
	}
	studyID, patientID, known := r.Prepared.Study, r.Prepared.Patient, false
	se, err := p.store.CatalogStudy(ctx, path.Patient, path.Study)
	switch {
	case err == nil:
		studyID, patientID, known, g.archived = se.ID, se.PatientID, true, true
	case fault.KindOf(err) != fault.NotFound:
		return g, err
	default:
		pt, err := p.store.CatalogPatient(ctx, path.Patient)
		if err != nil && fault.KindOf(err) != fault.NotFound {
			return g, err
		}
		if err == nil {
			patientID, known = pt.ID, true
		}
	}
	if studyID != "" {
		rec, err := p.store.PreparedStudy(ctx, studyID)
		if err != nil && fault.KindOf(err) != fault.NotFound {
			return g, err
		}
		// The record may have ended since the files were given its labels: they
		// are given all the same.
		g.study = err == nil && rec.Label != "" || err != nil && !g.archived
		g.prepared = err == nil && g.archived
	}
	if patientID == "" {
		return g, nil
	}
	if g.identity, g.patient, err = p.store.PreparedPatientIdentity(ctx, patientID); err != nil {
		return g, err
	}
	if g.patient {
		g.patientID, g.first = patientID, !known
	}
	return g, nil
}

// identityDigest is the digest a prepared patient's record keeps of a patient
// identity: an HMAC-SHA256 (RFC 2104) under a key derived from the tenant's UID
// key for this alone, over the record's id and the bytes the engine keys the
// date shift by (naming.PatientIdentity.Key). Two identities of one digest thus
// have one shift, and one person prepared under two labels has two digests.
func identityDigest(uidKey []byte, patientID string, id naming.PatientIdentity) (string, error) {
	key, err := tenantkey.Derive(uidKey, tenantkey.PatientSalt, tenantkey.PatientInfo)
	if err != nil {
		return "", err
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(patientID))
	m.Write([]byte{0})
	m.Write(id.Key())
	return hex.EncodeToString(m.Sum(nil)), nil
}

// givenDigest is identityDigest under the tenant's key.
func (p *Pipeline) givenDigest(ctx context.Context, patientID string, id naming.PatientIdentity) (string, error) {
	keys, err := p.deidKeys(ctx)
	if err != nil {
		return "", err
	}
	return identityDigest(keys.UID, patientID, id)
}

// givenPatient decides whether a file is of the patient it is archived under,
// by its identity: ok says it is, decided that the label the rule makes is not
// asked. A file of an archived study is judged by the identity the study was
// sealed with, which holds though its patient was merged into another since;
// any other by the one the patient's record keeps. Either is compared whole: an
// identity that differs in the issuer alone is another. A patient with no
// files yet takes any: the commit makes it the patient's
// (tenant.JudgePatientIdentity), and firstOf holds a second one of the series.
func (p *Pipeline) givenPatient(ctx context.Context, rcv tenant.Receiver, g givenLabels, f tenant.ReceivedFile, h *header.Header) (ok, decided bool, err error) {
	if !g.patient && !g.prepared {
		return false, false, nil
	}
	id, err := naming.ReadPatientIdentity(h, rcv.Namespace)
	if err != nil {
		// A file that names no patient cannot be compared with one.
		return false, g.byRecord(), nil
	}
	if g.archived {
		sealed, state, err := p.studySeal(ctx, f.StudyUID, tenant.StudyIdentityNamed)
		if err != nil {
			return false, true, err
		}
		if state == sealOpened && string(sealed.Key()) == string(id.Key()) {
			return true, true, nil
		}
		if state != sealNone {
			return false, g.byRecord(), nil
		}
	}
	if !g.byRecord() {
		return false, false, nil
	}
	if g.identity == "" {
		return true, true, nil
	}
	got, err := p.givenDigest(ctx, g.patientID, id)
	return err == nil && got == g.identity, true, err
}

// firstOf splits the files ready to be the first of a prepared patient into
// those of one identity, the first file's, and the rest, which are of another
// person: the commit gives the patient one identity.
func firstOf(g givenLabels, files []written) (kept, others []written) {
	if !g.first || g.identity != "" || len(files) == 0 {
		return files, nil
	}
	first := string(files[0].identity.Key())
	for _, wr := range files {
		if string(wr.identity.Key()) == first {
			kept = append(kept, wr)
		} else {
			others = append(others, wr)
		}
	}
	return kept, others
}

// commitIdentity returns the identity the commits of the files keep: the
// study's, sealed, unless it has one, and the patient's digest when its record
// says whose files it holds.
func (p *Pipeline) commitIdentity(ctx context.Context, studyUID string, g givenLabels, files []written) (tenant.CommitIdentity, error) {
	var out tenant.CommitIdentity
	for _, wr := range files {
		if wr.identity.PatientID == "" {
			continue
		}
		if g.byRecord() {
			got, err := p.givenDigest(ctx, g.patientID, wr.identity)
			if err != nil {
				return out, err
			}
			// Another than the record's is the study's own seal's (givenPatient).
			if g.first || got == g.identity {
				out.Patient = got
			}
		}
		var err error
		out.Study, err = p.sealFor(ctx, studyUID, wr.identity)
		return out, err
	}
	return out, nil
}

// givenPatientTaken reports whether another reception made the prepared
// patient another person's since g was read: looked for before anything is put
// on the storage, where the commit, which decides, would come after.
func (p *Pipeline) givenPatientTaken(ctx context.Context, g givenLabels, id tenant.CommitIdentity) (bool, error) {
	if id.Patient == "" {
		return false, nil
	}
	now, _, err := p.store.PreparedPatientIdentity(ctx, g.patientID)
	return err == nil && now != "" && now != id.Patient, err
}

// givenResidual is labelResidual for the labels a person gave, whatever the
// receiver's rule: the search labelsHold does, and one for what a person does
// to a value when writing it into a label. A name, an identifier or a date is
// found without its separators and theirs ("19700131" in "1970-01-31"), and a
// label that stands as a word in a removed name or identifier is found too
// ("0042" of "HOSP-0042"). A UID is looked for as it is.
func givenResidual(g givenLabels, path label.Path, needles engine.Needles) (level, kind string) {
	var given label.Path
	if g.patient {
		given.Patient = path.Patient
	}
	if g.study {
		given.Study = path.Study
	}
	if given == (label.Path{}) {
		return "", ""
	}
	if level, kind = labelsHold(given, needles); level != "" {
		return level, kind
	}
	for _, l := range []struct{ level, label string }{{"patient", given.Patient}, {"study", given.Study}} {
		if l.label == "" {
			continue
		}
		bare, low := squeezed(l.label), strings.ToLower(l.label)
		for _, n := range needles {
			if n.Kind == engine.NeedleList || n.Kind == engine.NeedleUID {
				continue
			}
			if v := squeezed(n.Value); len(v) >= minLabelNeedle && strings.Contains(bare, v) {
				return l.level, residualKindOf(n.Kind)
			}
			if n.Kind != engine.NeedleDate && len(low) >= minLabelNeedle && standsIn(strings.ToLower(n.Value), low) {
				return l.level, residualKindOf(n.Kind)
			}
		}
	}
	return "", ""
}

// squeezed returns the letters and digits of v, in lower case.
func squeezed(v string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, v)
}

// standsIn reports whether word is in v with neither a letter nor a digit
// beside it.
func standsIn(v, word string) bool {
	part := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	for from := 0; ; {
		i := strings.Index(v[from:], word)
		if i < 0 {
			return false
		}
		at := from + i
		before, after := []rune(v[:at]), []rune(v[at+len(word):])
		if (len(before) == 0 || !part(before[len(before)-1])) && (len(after) == 0 || !part(after[0])) {
			return true
		}
		from = at + 1
	}
}
