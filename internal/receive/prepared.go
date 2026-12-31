// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"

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
//
// sibling is the reception in flight the study was named by, the zero value
// for none. Given the ids of a prepared study, it was given the study's labels
// too, and this reception takes both from it: the record may have ended since,
// and the naming rule would give the rest of the study another name.
func (p *Pipeline) preparationOf(ctx context.Context, r tenant.Reception, rcv tenant.Receiver, groups []seriesUID, sibling tenant.Reception) (preparation, error) {
	var out preparation
	deidentified := rcv.Deidentifies() || anyDeidentified(groups)
	if sibling.Prepared.Study != "" {
		out.hold = tenant.JudgePreparedArrival([]tenant.PreparedStudy{{ID: sibling.Prepared.Study}}, rcv.AcceptGivenLabels, deidentified)
		if out.hold == nil {
			out.under = label.Path{Patient: sibling.PatientLabel, Study: sibling.StudyLabel}
			out.ids = sibling.Prepared
		}
		return out, nil
	}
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
	if out.hold = tenant.JudgePreparedArrival(found, rcv.AcceptGivenLabels, deidentified); out.hold != nil {
		return out, nil
	}
	s := found[0]
	now, err := p.preparedPatientOf(ctx, s)
	if err != nil {
		return out, err
	}
	if now.Hold.Correction != "" {
		// The label the record says is still looked for among the deletes.
		out.hold, out.under.Patient = tenant.HeldByCorrection(now.Hold), s.PatientLabel
		return out, nil
	}
	out.under = label.Path{Patient: now.Label, Study: s.Label}
	out.ids = tenant.PreparedIDs{Patient: now.ID, Study: s.ID}
	return out, nil
}

// preparedPatientOf returns where the patient a prepared study is of is now.
// The record says it as it was when it was made or last brought in step; an
// archived patient may have been relabeled or merged a moment ago, and files
// archived under its old label would make a second patient. While a merge or a
// delete can be undone the answer is the correction alone: archived under the
// patient that absorbed it, the study would stay there when the undo brings
// its own patient back. A patient the catalog no longer has gives its label,
// with a new id unless it waits itself: the id of one deleted is not given to
// another.
func (p *Pipeline) preparedPatientOf(ctx context.Context, s tenant.PreparedStudy) (tenant.PreparedPatientNow, error) {
	now, err := p.store.PreparedPatientNow(ctx, s.PatientID)
	if err != nil || now.Hold.Correction != "" || now.ID != "" {
		return now, err
	}
	now.Label = s.PatientLabel
	rec, err := p.store.PreparedPatient(ctx, s.PatientID)
	switch {
	case err == nil && rec.State == tenant.PreparedWaiting:
		now.ID = s.PatientID
	case err != nil && fault.KindOf(err) != fault.NotFound:
		return tenant.PreparedPatientNow{}, err
	default:
		now.ID = tenant.NewPatientID()
	}
	return now, nil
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
		id, hold, err := patientBesidePrepared(ctx, p.store, patient, p.now())
		if err != nil || hold != nil {
			prep.hold = hold
			return err
		}
		if id != "" {
			prep.ids.Patient = id
		}
	}
	if prep.under.Study != "" || !prep.studies {
		return nil
	}
	hold, err := studyBesidePrepared(ctx, p.store, patient, study, p.now())
	prep.hold = hold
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
// file whose UIDs, or whose patient by the label the rule makes for it, a
// delete names stays held with nothing of it kept, whatever label was given.
//
// The label given matching a delete proves less: a person typed it, and the
// file may be of a patient never deleted. The delete still stands, so the file
// is not archived under it; but it is held with its bytes, which are lost for
// good if the label alone could drop them.
func (p *Pipeline) holdDeletedPrepared(ctx context.Context, w tenant.Work, r tenant.Reception, groups []seriesUID, rule *naming.Rule, given string) ([]seriesUID, error) {
	made, err := p.rulePatient(ctx, rule, groups)
	if err != nil {
		return nil, err
	}
	if groups, err = p.holdDeleted(ctx, w, r, groups, made); err != nil || len(groups) == 0 || given == "" || given == made {
		return groups, err
	}
	m, err := p.store.DeletedMatches(ctx, tenant.DeletedProbe{Patient: given})
	if err != nil || m.Patient == "" {
		return groups, err
	}
	return nil, p.hold(ctx, w, p.holdRecords(r, groups, tenant.QuarantineWasDeleted, map[string]string{"correction": m.Patient}))
}

// holdRecords returns the record of every file of the groups, held with its
// bytes for the reason and the details.
func (p *Pipeline) holdRecords(r tenant.Reception, groups []seriesUID, reason tenant.QuarantineReason, details map[string]string) []tenant.QuarantinedFile {
	var records []tenant.QuarantinedFile
	for _, g := range groups {
		for _, f := range g.files {
			records = append(records, p.holdRecord(r, f, reason, details))
		}
	}
	return records
}

// holdPrepared holds every file of the reception for the prepared record's
// sake, then ends it as quarantined.
func (p *Pipeline) holdPrepared(ctx context.Context, w tenant.Work, r tenant.Reception, groups []seriesUID, h tenant.PreparedHold) error {
	p.at("identify.before-hold-prepared")
	if err := p.hold(ctx, w, p.holdRecords(r, groups, h.Reason, h.Details())); err != nil {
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
// (seriesCatalog.ids), the prepared records' in place of new ones, or why the
// files cannot be archived under the labels they were given.
//
// Between the identify step and here a prepared study's patient may have been
// relabeled, merged or deleted: under the old label the commit would make a
// second patient, so the files are held, and named again when released. One the
// naming rule named has the rule's label whatever became of the patient it was
// given the id of. An id the catalog has a row of, or a delete that can be
// undone hides, is not given again: the row made here is another, with an id of
// its own.
func (p *Pipeline) idsFor(ctx context.Context, c seriesCatalog, prep tenant.PreparedIDs) (tenant.CatalogIDs, *tenant.PreparedHold, error) {
	if !c.hasStudy && prep.Patient != "" && c.patientID != prep.Patient {
		now, err := p.store.PreparedPatientNow(ctx, prep.Patient)
		if err != nil {
			return tenant.CatalogIDs{}, nil, err
		}
		if prep.Study != "" {
			if hold := tenant.JudgePreparedPatientNow(c.path.Patient, now); hold != nil {
				return tenant.CatalogIDs{}, hold, nil
			}
		}
		// A patient found under this label was made a moment ago, by another
		// reception of the same prepared patient.
		if free := now == (tenant.PreparedPatientNow{}); c.patientID == "" && (free || now.Label == c.path.Patient && now.ID == prep.Patient) {
			c.patientID = prep.Patient
		}
	}
	ids := c.ids()
	if !c.hasStudy && prep.Study != "" {
		taken, err := p.store.StudyIDTaken(ctx, prep.Study)
		if err != nil {
			return tenant.CatalogIDs{}, nil, err
		}
		if !taken {
			ids.Study = prep.Study
		}
	}
	return ids, nil, nil
}
