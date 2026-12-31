// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"slices"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maxIssuerDonorReads bounds the headers studyIdentity reads, for one file
// that names no issuer, to find a file of its study and reception that names
// the issuer the study's patient was named with: a study whose patient is
// truly another holds its file after that many reads, not after a read of
// every file of a large reception.
const maxIssuerDonorReads = 64

// errDonorFound ends the scan of a reception's files once a donor is found.
var errDonorFound = errors.New("an issuer donor was found")

// studyIdentity returns the attributes the engine reads the patient
// identity of a file from, so it shifts and hashes by the identity its
// study's patient is named by, or the reason and details the file is held
// with. A file's own identity is the study's when the patient label the
// receiver's rule makes from the file itself is the study's patient
// (path.Patient), or the one a chain of committed relabels moved that label
// to. When it is not, the file may still be the study's patient seen with
// or without the issuer the other files carry: within one Study Instance
// UID, which names one study of one patient (PS3.3 C.7.2.1), a Patient ID
// that equals the study's identity's is the same patient, and only the
// presence of the Issuer of Patient ID (0010,0021) and its qualifiers
// sequence (0010,0024) differs (PS3.3 Table 10-18 makes them optional).
// Two cases are taken, each proven by the label its identity makes being
// the study's patient, never assumed:
//
//   - The file names an issuer and the study's patient was named from the
//     same Patient ID with none, under this receiver's namespace: the file
//     is read with its issuer hidden, and its issuer is recorded as the one
//     that joined the study (joinStudy) unless another did first.
//   - The file names no issuer and the study's identity names one with the
//     same Patient ID: the identity sealed when the study's files were first
//     committed (studySeal), when it was named through this receiver's
//     namespace, else that of a file of the same study in the same
//     reception whose own label is the study's patient. The file is read
//     with that issuer.
//
// Everything else fails closed, held deid_failed with cause
// patient_mismatch: another Patient ID, two different issuers (a second
// issuer joining a study named with none included), two namespaces, an
// issuer nothing proves, or a sealed identity that does not open (another
// key, another study's, or changed since). Under a patient label a person gave
// (g), the label proves nothing, and givenPatient decides instead. A file
// whose own label cannot be made is held bad_label with its fault. A release
// runs it all again.
func (p *Pipeline) studyIdentity(ctx context.Context, r tenant.Reception, rcv tenant.Receiver, path label.Path, g givenLabels, f tenant.ReceivedFile, h *header.Header) (naming.Attributes, tenant.QuarantineReason, map[string]string, error) {
	mismatch := map[string]string{"cause": patientMismatch}
	switch ok, decided, err := p.givenPatient(ctx, rcv, g, f, h); {
	case err != nil:
		return nil, "", nil, err
	case ok:
		return h, "", nil, nil
	case decided:
		return nil, tenant.QuarantineDeidFailed, mismatch, nil
	}
	rule, err := ruleOf(rcv)
	if err != nil {
		return nil, "", nil, err
	}
	var parts map[string]string
	if len(rule.GivenParts()) > 0 {
		if parts, _, err = p.store.ArrivalParts(ctx, f.ReceptionID, f.SOPInstanceUID, f.SHA256); err != nil {
			return nil, "", nil, err
		}
	}
	own, err := rule.PatientWithParts(h, parts, p.cfg.Hasher)
	if err != nil {
		lf, err := labelFaultOf(err)
		if err != nil {
			return nil, "", nil, err
		}
		return nil, tenant.QuarantineBadLabel, lf.details(), nil
	}
	if ok, err := p.patientOf(ctx, own, path); err != nil || ok {
		return h, "", nil, err
	}
	id, err := naming.ReadPatientIdentity(h, rcv.Namespace)
	if err != nil {
		return nil, tenant.QuarantineDeidFailed, mismatch, nil
	}
	var candidate naming.Attributes
	sealed, state, err := p.studySeal(ctx, f.StudyUID, tenant.StudyIdentityNamed)
	switch {
	case err != nil:
		return nil, "", nil, err
	case state == sealBroken:
		// A kept identity that does not open was written by another key,
		// for another study, or changed since: nothing it says is taken.
		p.log.Warn("a study's sealed identity does not open; its file is held", "reception", r.ID)
		return nil, tenant.QuarantineDeidFailed, mismatch, nil
	case state == sealOpened && sealed.PatientID == id.PatientID && id.HasIssuer() && !sealed.HasIssuer():
		candidate = withoutIssuer{h}
	case state == sealOpened && sealed.PatientID == id.PatientID && !id.HasIssuer() && sealed.HasIssuer() &&
		sealed.Namespace == rcv.Namespace:
		// A file with no issuer is its receiver's namespace's population: it
		// takes the study's issuer only through a receiver of the namespace
		// the study's patient was named through.
		candidate = issuedBy{h: h, id: sealed}
	}
	switch {
	case candidate != nil:
	case id.HasIssuer():
		candidate = withoutIssuer{h}
	default:
		donor, found, err := p.issuerDonor(ctx, r, rcv, rule, path, f, id.PatientID)
		if err != nil {
			return nil, "", nil, err
		}
		if !found {
			return nil, tenant.QuarantineDeidFailed, mismatch, nil
		}
		candidate = issuedBy{h: h, id: donor}
	}
	// The candidate is taken only when the label it makes is the study's
	// patient: the identity the engine keys on is then exactly the one the
	// study's patient label is the keyed hash of.
	named, err := rule.PatientWithParts(candidate, parts, p.cfg.Hasher)
	if err != nil {
		return nil, tenant.QuarantineDeidFailed, mismatch, nil
	}
	if ok, err := p.patientOf(ctx, named, path); err != nil || !ok {
		if err != nil {
			return nil, "", nil, err
		}
		return nil, tenant.QuarantineDeidFailed, mismatch, nil
	}
	if id.HasIssuer() {
		// The file names an issuer and joins a study named with none: the
		// first issuer to join it is recorded, and a file naming another
		// is another population's patient of the same Patient ID.
		joined, state, err := p.joinStudy(ctx, f.StudyUID, id)
		if err != nil {
			return nil, "", nil, err
		}
		if state != sealOpened || !sameIssuer(joined, id) {
			return nil, tenant.QuarantineDeidFailed, mismatch, nil
		}
	}
	return candidate, "", nil, nil
}

// patientOf reports whether the patient label own is the patient of path:
// the same label, or one a committed relabel renamed to it, whose files
// keep the label they had (tenant.RelabelPointers, which follows only
// patient relabels for a patient's labels).
func (p *Pipeline) patientOf(ctx context.Context, own string, path label.Path) (bool, error) {
	return isPatientOf(ctx, p.store, own, path)
}

// relabels follows a label a committed relabel renamed.
type relabels interface {
	RelabeledTo(ctx context.Context, p label.Path) (tenant.Relabeled, bool, error)
}

// isPatientOf is patientOf over what it reads.
func isPatientOf(ctx context.Context, s relabels, own string, path label.Path) (bool, error) {
	if own == path.Patient {
		return true, nil
	}
	moved, ok, err := s.RelabeledTo(ctx, label.Path{Patient: own})
	if err != nil {
		return false, err
	}
	return ok && moved.To.Patient == path.Patient, nil
}

// issuerDonor returns the patient identity of a file of reception r and of
// f's study, other than f, that names an issuer, whose Patient ID is
// patientID, and whose own patient label is the study's patient: the
// identity f, which names no issuer, is the study's patient by. It reads at
// most maxIssuerDonorReads headers, and skips a file whose bytes are no
// longer in the incoming area.
func (p *Pipeline) issuerDonor(ctx context.Context, r tenant.Reception, rcv tenant.Receiver, rule *naming.Rule, path label.Path, f tenant.ReceivedFile, patientID string) (naming.PatientIdentity, bool, error) {
	var donor naming.PatientIdentity
	reads := 0
	given := len(rule.GivenParts()) > 0
	err := p.eachReceived(ctx, r.ID, func(o tenant.ReceivedFile) error {
		if o.StudyUID != f.StudyUID || o.SOPInstanceUID == f.SOPInstanceUID || o.Incoming == "" {
			return nil
		}
		if reads >= maxIssuerDonorReads {
			return errDonorFound
		}
		reads++
		oh, err := p.readHeader(ctx, o.Incoming)
		if err != nil {
			return nil
		}
		id, err := naming.ReadPatientIdentity(oh, rcv.Namespace)
		if err != nil || !id.HasIssuer() || id.PatientID != patientID {
			return nil
		}
		var parts map[string]string
		if given {
			if parts, _, err = p.store.ArrivalParts(ctx, o.ReceptionID, o.SOPInstanceUID, o.SHA256); err != nil {
				return err
			}
		}
		own, err := rule.PatientWithParts(oh, parts, p.cfg.Hasher)
		if err != nil {
			return nil
		}
		ok, err := p.patientOf(ctx, own, path)
		if err != nil {
			return err
		}
		if ok {
			donor = id
			return errDonorFound
		}
		return nil
	})
	if errors.Is(err, errDonorFound) {
		return donor, donor.PatientID != "", nil
	}
	return donor, false, err
}

// issuerTag reports whether t is the Issuer of Patient ID or its
// qualifiers sequence.
func issuerTag(t naming.Tag) bool {
	return t == naming.TagIssuerOfPatientID || t == naming.TagIssuerQualifiers
}

// withoutIssuer reads a file's header as if it named no issuer: the Issuer
// of Patient ID and its qualifiers sequence are absent, every other value
// is the file's.
type withoutIssuer struct{ h *header.Header }

// Lookup implements naming.Attributes.
func (w withoutIssuer) Lookup(t naming.Tag) (string, bool) {
	if issuerTag(t) {
		return "", false
	}
	return w.h.Lookup(t)
}

// Item implements naming.ItemAttributes.
func (w withoutIssuer) Item(path []naming.Tag) (string, bool, error) {
	if len(path) > 0 && issuerTag(path[0]) {
		return "", false, nil
	}
	return w.h.Item(path)
}

// issuedBy reads a file's header as if it named the issuer of id: the
// Issuer of Patient ID and the qualifiers naming.QualifierPaths reads are
// id's, every other value is the file's.
type issuedBy struct {
	h  *header.Header
	id naming.PatientIdentity
}

// Lookup implements naming.Attributes.
func (w issuedBy) Lookup(t naming.Tag) (string, bool) {
	switch t {
	case naming.TagIssuerOfPatientID:
		return w.id.Issuer, w.id.Issuer != ""
	case naming.TagIssuerQualifiers:
		return "", slices.ContainsFunc(w.id.Qualifiers[:], func(q string) bool { return q != "" })
	}
	return w.h.Lookup(t)
}

// Item implements naming.ItemAttributes.
func (w issuedBy) Item(path []naming.Tag) (string, bool, error) {
	if len(path) == 0 || !issuerTag(path[0]) {
		return w.h.Item(path)
	}
	if len(path) == 1 && path[0] == naming.TagIssuerOfPatientID {
		return w.id.Issuer, w.id.Issuer != "", nil
	}
	for i, q := range naming.QualifierPaths {
		if slices.Equal(q, path) {
			return w.id.Qualifiers[i], w.id.Qualifiers[i] != "", nil
		}
	}
	return "", false, nil
}
