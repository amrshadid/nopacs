// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// PreparedLookup is what a trial reads to say what a prepared study would do
// to its file; tenant.Pipeline is one.
type PreparedLookup interface {
	preparedLabelsLookup
	OldestWaitingPreparedStudy(ctx context.Context) (time.Time, bool, error)
	WaitingPreparedStudies(ctx context.Context, joinKey string, now time.Time) ([]tenant.PreparedStudy, error)
	PreparedPatientIdentity(ctx context.Context, id string) (string, bool, error)
	CatalogLabels(ctx context.Context, studyUID string, seriesUIDs []string) (tenant.CatalogLabels, error)
}

// TrialPrepared has a trial look for the study its file is of among the
// prepared ones, as the reception's identify step does.
type TrialPrepared struct {
	// Store is the tenant's.
	Store PreparedLookup
	// UIDKey returns the tenant's own UID key, asked for only while a study
	// waits: the digest a prepared study is found by is keyed with it, and the
	// trial's own keys would find none. Nothing made with it is answered.
	UIDKey func(ctx context.Context) ([]byte, error)
	// Now is when the file is tried.
	Now time.Time
}

// trialPreparation is what the prepared records say of a trial's file.
type trialPreparation struct {
	// hold is why the file would be held before its labels are made.
	hold *tenant.PreparedHold
	// under are the labels the record of the prepared study the file is of
	// says, empty for none.
	under label.Path
	// given says which of the labels a person gave, at a receiver that
	// de-identifies, and otherPatient that the patient's record keeps the
	// identity of another person than the file's.
	given        givenLabels
	otherPatient bool
	// archived says the catalog has the study, whose labels the file takes.
	archived bool
}

// of returns what the prepared records say of the file of h at the receiver.
func (o *TrialPrepared) of(ctx context.Context, rcv tenant.Receiver, h *header.Header) (trialPreparation, error) {
	var out trialPreparation
	if o == nil {
		return out, nil
	}
	_, waits, err := o.Store.OldestWaitingPreparedStudy(ctx)
	if err != nil || !waits {
		return out, err
	}
	studyUID, _ := h.UID(header.StudyUID)
	key, err := o.UIDKey(ctx)
	if err != nil {
		return out, err
	}
	u, err := prepared.UID(key, studyUID)
	defer clear(key)
	if err != nil {
		// The receiving checks refused it already.
		return out, nil
	}
	remapped, asReceived := u.ArchivedForms()
	joinKey, joinKeyAsReceived := u.JoinKeys()
	archivedUID, digest := asReceived, joinKeyAsReceived
	if rcv.Deidentifies() {
		archivedUID, digest = remapped, joinKey
	}
	labels, err := o.Store.CatalogLabels(ctx, archivedUID, nil)
	if err != nil || labels.Study != nil {
		out.archived = err == nil
		return out, err
	}
	found, err := o.Store.WaitingPreparedStudies(ctx, digest, o.Now)
	if err != nil {
		return out, err
	}
	if out.hold = tenant.JudgePreparedArrival(found, rcv.AcceptGivenLabels); out.hold != nil || len(found) == 0 {
		return out, nil
	}
	s := found[0]
	out.under = label.Path{Patient: s.PatientLabel, Study: s.Label}
	if !rcv.Deidentifies() {
		return out, nil
	}
	out.given.study = s.Label != ""
	if out.given.identity, out.given.patient, err = o.Store.PreparedPatientIdentity(ctx, s.PatientID); err != nil || out.given.identity == "" {
		return out, err
	}
	id, err := naming.ReadPatientIdentity(h, rcv.Namespace)
	if err != nil {
		out.otherPatient = true
		return out, nil
	}
	own, err := identityDigest(key, s.PatientID, id)
	out.otherPatient = own != out.given.identity
	return out, err
}

// beside returns why the labels the naming rule makes for a study of its own
// cannot be used beside the prepared ones, nil when they can.
func (o *TrialPrepared) beside(ctx context.Context, p trialPreparation, path label.Path) (*tenant.PreparedHold, error) {
	if o == nil || p.archived || p.under.Study != "" {
		return nil, nil
	}
	if p.under.Patient == "" {
		if _, hold, err := patientBesidePrepared(ctx, o.Store, path.Patient, o.Now); err != nil || hold != nil {
			return hold, err
		}
	}
	return studyBesidePrepared(ctx, o.Store, path.Patient, path.Study, o.Now)
}

// preparedLabelsLookup is what tells whether a label the naming rule makes is
// one a prepared record holds.
type preparedLabelsLookup interface {
	WaitingPreparedPatient(ctx context.Context, patientLabel string, now time.Time) (tenant.PreparedPatient, bool, error)
	WaitingPreparedStudyOf(ctx context.Context, patientLabel, studyLabel string, now time.Time) (tenant.PreparedStudy, bool, error)
	CatalogPatient(ctx context.Context, patientLabel string) (tenant.CatalogPatient, error)
}

// patientBesidePrepared returns the id of the prepared patient a patient label
// the naming rule made is the label of, empty for none or for a patient the
// catalog has already, or why the label cannot be used beside it.
func patientBesidePrepared(ctx context.Context, s preparedLabelsLookup, patient string, now time.Time) (string, *tenant.PreparedHold, error) {
	rec, found, err := s.WaitingPreparedPatient(ctx, patient, now)
	if err != nil || !found {
		return "", nil, err
	}
	switch _, err := s.CatalogPatient(ctx, patient); {
	case err == nil:
		return "", nil, nil
	case fault.KindOf(err) != fault.NotFound:
		return "", nil, err
	}
	if hold := tenant.JudgePreparedPatientLabel(patient, rec); hold != nil {
		return "", hold, nil
	}
	return rec.ID, nil, nil
}

// studyBesidePrepared returns why a study label the naming rule made cannot be
// used: a study prepared for another Study Instance UID holds it.
func studyBesidePrepared(ctx context.Context, s preparedLabelsLookup, patient, study string, now time.Time) (*tenant.PreparedHold, error) {
	rec, found, err := s.WaitingPreparedStudyOf(ctx, patient, study, now)
	if err != nil || !found {
		return nil, err
	}
	return tenant.JudgePreparedStudyLabel(study, rec), nil
}
