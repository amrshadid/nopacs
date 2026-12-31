// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// A study may be prepared before its files arrive: a record beside the
// catalog says which labels and stable ids it gets (tenant.Prepared). The
// identify step looks for one before it runs the naming rule, for a study the
// catalog does not hold, and keeps the ids with the reception; the archive
// step gives them to the commit, which marks the record filled. Every path
// that brings a new study into the tenant runs those two steps, so none of
// them looks for a prepared study itself.

// preparation is what a tenant's prepared records say of a reception whose
// study the catalog does not hold.
type preparation struct {
	// under are the labels of the prepared study the files are of: its
	// patient's, and its own unless only the patient's was given. Empty when
	// they are of none.
	under label.Path
	// ids are the ids the commit gives the patient and the study it makes.
	ids tenant.PreparedIDs
	// hold, when not nil, is why every file of the reception is held.
	hold *tenant.PreparedHold
	// studies says some study waits, so a label the rule makes may be held.
	studies bool
}

// preparationOf looks for the prepared study the reception's files are of,
// by the digest of the Study Instance UID they are archived under. The digest
// needs the tenant's UID key, read only once some study waits: a tenant that
// prepares none pays one read of an index, and does not depend on the key.
func (p *Pipeline) preparationOf(ctx context.Context, r tenant.Reception, rcv tenant.Receiver, groups []seriesUID) (preparation, error) {
	var out preparation
	_, waits, err := p.store.OldestWaitingPreparedStudy(ctx)
	if err != nil || !waits {
		return out, err
	}
	out.studies = true
	keys, err := p.deidKeys(ctx)
	if err != nil {
		// Never the rule's labels instead: whether the study is a prepared one
		// is not known, so the step is tried again.
		return out, err
	}
	found, err := p.store.WaitingPreparedStudies(ctx, worklist.JoinKey(keys.UID, r.StudyUID), p.now())
	if err != nil || len(found) == 0 {
		return out, err
	}
	if out.hold = tenant.JudgePreparedArrival(found, rcv.AcceptGivenLabels, rcv.Deidentifies() || anyDeidentified(groups)); out.hold != nil {
		return out, nil
	}
	s := found[0]
	patient, id, err := p.preparedPatientOf(ctx, s)
	if err != nil {
		return out, err
	}
	out.under = label.Path{Patient: patient, Study: s.Label}
	out.ids = tenant.PreparedIDs{Patient: id, Study: s.ID}
	return out, nil
}

// preparedPatientOf returns the label and the id of the patient a prepared study is
// of now. The record says them as they were when it was made or last brought
// in step; an archived patient may have been relabeled or merged a moment ago,
// and files archived under its old label would make a second patient. A
// patient the catalog no longer has gives its label alone, unless it waits
// itself: the id of one deleted is not given to another.
func (p *Pipeline) preparedPatientOf(ctx context.Context, s tenant.PreparedStudy) (patient, id string, err error) {
	ref, err := p.store.ResolveCatalogID(ctx, s.PatientID)
	var merged *tenant.Merged
	if errors.As(err, &merged) {
		ref, err = p.store.ResolveCatalogID(ctx, merged.Into)
	}
	switch {
	case err == nil:
		return ref.Path.Patient, ref.IDs.Patient, nil
	case fault.KindOf(err) != fault.NotFound:
		return "", "", err
	}
	rec, err := p.store.PreparedPatient(ctx, s.PatientID)
	switch {
	case err == nil && rec.State == tenant.PreparedWaiting:
		return s.PatientLabel, s.PatientID, nil
	case err != nil && fault.KindOf(err) != fault.NotFound:
		return "", "", err
	}
	return s.PatientLabel, tenant.NewPatientID(), nil
}

// anyDeidentified reports whether a file was recorded at a receiver that
// de-identifies, or must be de-identified: such a file is archived as one even
// when its receiver was changed to archive as received since.
func anyDeidentified(groups []seriesUID) bool {
	for _, g := range groups {
		for _, f := range g.files {
			if f.Deidentified || f.MustDeidentify {
				return true
			}
		}
	}
	return false
}

// besidePrepared compares the labels the naming rule made for a new study
// with the prepared records, and sets on prep what they change: a patient
// label a prepared patient has gives that patient's id, unless the catalog has
// the patient already; a study label prepared for another study holds the
// files, since archived under it they would take the place kept for the
// other. A label prepared itself is not looked for.
func (p *Pipeline) besidePrepared(ctx context.Context, prep *preparation, patient, study string) error {
	if prep.under.Patient == "" {
		rec, found, err := p.store.WaitingPreparedPatient(ctx, patient, p.now())
		if err != nil {
			return err
		}
		if found {
			_, err := p.store.CatalogPatient(ctx, patient)
			switch {
			case fault.KindOf(err) == fault.NotFound:
				if prep.hold = tenant.JudgePreparedPatientLabel(patient, rec); prep.hold != nil {
					return nil
				}
				prep.ids.Patient = rec.ID
			case err != nil:
				return err
			}
		}
	}
	if prep.under.Study != "" || !prep.studies {
		return nil
	}
	rec, found, err := p.store.WaitingPreparedStudyOf(ctx, patient, study, p.now())
	if err == nil && found {
		prep.hold = tenant.JudgePreparedStudyLabel(study, rec)
	}
	return err
}

// rulePatient returns the patient label the naming rule makes of the first
// series it can name one for, or "" when it can for none. It reserves no
// number.
func (p *Pipeline) rulePatient(ctx context.Context, rule *naming.Rule, groups []seriesUID) (string, error) {
	for _, g := range groups {
		patient := ""
		_, lf, err := p.labeledBy(ctx, rule, g, func(h naming.Attributes, parts map[string]string) (label.Path, error) {
			var err error
			patient, err = rule.PatientWithParts(h, parts, p.cfg.Hasher)
			return label.Path{}, err
		})
		if err != nil {
			return "", err
		}
		if lf == nil {
			return patient, nil
		}
	}
	return "", nil
}

// holdDeletedPrepared is holdDeleted for a reception a prepared study is
// found for. Preparing a study does not bring back data a delete removed: a
// file whose patient was deleted under the label the rule makes for it stays
// held, whatever label was given.
func (p *Pipeline) holdDeletedPrepared(ctx context.Context, w tenant.Work, r tenant.Reception, groups []seriesUID, rule *naming.Rule, given string) ([]seriesUID, error) {
	made, err := p.rulePatient(ctx, rule, groups)
	if err != nil {
		return nil, err
	}
	if given != "" {
		if groups, err = p.holdDeleted(ctx, w, r, groups, given); err != nil || len(groups) == 0 || made == "" || made == given {
			return groups, err
		}
	}
	return p.holdDeleted(ctx, w, r, groups, made)
}

// holdPrepared holds every file of the reception for the prepared record's
// sake, then ends it as quarantined.
func (p *Pipeline) holdPrepared(ctx context.Context, w tenant.Work, r tenant.Reception, groups []seriesUID, h tenant.PreparedHold) error {
	var records []tenant.QuarantinedFile
	for _, g := range groups {
		for _, f := range g.files {
			records = append(records, p.holdRecord(r, f, h.Reason, h.Details()))
		}
	}
	p.at("identify.before-hold-prepared")
	if err := p.hold(ctx, w, records); err != nil {
		return err
	}
	return p.quarantineAll(ctx, w, r)
}

// seriesLabelOf is labelsOf for the label of a series: under are the study's
// labels when a prepared study gave them, empty otherwise, and archived the
// study the catalog holds, nil for none. A file that lacks what the rule makes
// a patient or study label of is still named in a prepared study, whose
// labels are not the rule's: in the reception that fills it, and in every
// later one, told by the record its id still finds.
func (p *Pipeline) seriesLabelOf(ctx context.Context, rule *naming.Rule, g seriesUID, c naming.Counters, under label.Path,
	archived *tenant.StudyLabels) (label.Path, *labelFault, error) {
	path, lf, err := p.labelsOf(ctx, rule, g, c, under)
	if err != nil || lf == nil || lf.level == "series" || archived == nil {
		return path, lf, err
	}
	se, err := p.store.CatalogStudy(ctx, archived.PatientLabel, archived.StudyLabel)
	if err != nil {
		return path, lf, err
	}
	rec, err := p.store.PreparedStudy(ctx, se.ID)
	switch {
	case fault.KindOf(err) == fault.NotFound:
		return path, lf, nil
	case err != nil:
		return path, lf, err
	case rec.State != tenant.PreparedFilled:
		return path, lf, nil
	}
	return p.labelsOf(ctx, rule, g, c, label.Path{Patient: archived.PatientLabel, Study: archived.StudyLabel})
}

// idsFor returns the ids the series' metadata names and its commit gives
// (seriesCatalog.ids), the prepared records' in place of new ones. An id a
// row of the catalog has taken since it was kept (the prepared patient's
// first study filled it, and the patient was then given another label) is not
// given again: the row made here is another, with an id of its own.
func (p *Pipeline) idsFor(ctx context.Context, c seriesCatalog, prep tenant.PreparedIDs) (tenant.CatalogIDs, error) {
	if c.patientID == "" && prep.Patient != "" {
		free, err := p.idFree(ctx, prep.Patient)
		if err != nil {
			return tenant.CatalogIDs{}, err
		}
		if free {
			c.patientID = prep.Patient
		}
	}
	ids := c.ids()
	if !c.hasStudy && prep.Study != "" {
		free, err := p.idFree(ctx, prep.Study)
		if err != nil {
			return tenant.CatalogIDs{}, err
		}
		if free {
			ids.Study = prep.Study
		}
	}
	return ids, nil
}

// idFree reports whether the id names no row of the catalog, nor one a merge
// absorbed.
func (p *Pipeline) idFree(ctx context.Context, id string) (bool, error) {
	_, err := p.store.ResolveCatalogID(ctx, id)
	var merged *tenant.Merged
	if errors.As(err, &merged) {
		return false, nil
	}
	if fault.KindOf(err) == fault.NotFound {
		return true, nil
	}
	return false, err
}
