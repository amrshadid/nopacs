// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The reads of the rows a committed delete hides until its purge
// (tenant.HiddenReads), on hidden_studies and hidden_series: a delete's
// publish moves the catalog's rows there, an undo moves them back and a
// purge removes them, so what they hold is always a delete not yet purged.

// ListHiddenStudies implements tenant.HiddenReads.
func (k Sending) ListHiddenStudies(ctx context.Context, patientLabel string) ([]tenant.CatalogStudy, error) {
	if err := tenant.ValidateLabel("patient", patientLabel); err != nil {
		return nil, err
	}
	var out []tenant.CatalogStudy
	err := k.Host.Read(ctx, "the studies a delete hides cannot be read", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, `SELECT ref, patient_ref, patient_label, label, study_uid, study_date, as_received, created
			FROM hidden_studies WHERE patient_folded = ? ORDER BY folded, label, id LIMIT ?`,
			[]any{label.Fold(patientLabel), tenant.MaxHiddenRows}, func(r Row) error {
				var s tenant.CatalogStudy
				var created DBTime
				if err := r.Scan(&s.ID, &s.PatientID, &s.PatientLabel, &s.Label, &s.StudyUID, &s.StudyDate, &s.AsReceived, &created); err != nil {
					return err
				}
				s.Created = created.T
				out = append(out, s)
				return nil
			})
	})
	return out, err
}

// ListHiddenSeries implements tenant.HiddenReads.
func (k Sending) ListHiddenSeries(ctx context.Context, patientLabel, studyLabel string) ([]tenant.CatalogSeries, error) {
	for _, l := range [][2]string{{"patient", patientLabel}, {"study", studyLabel}} {
		if err := tenant.ValidateLabel(l[0], l[1]); err != nil {
			return nil, err
		}
	}
	var out []tenant.CatalogSeries
	err := k.Host.Read(ctx, "the series a delete hides cannot be read", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, `SELECT ref, study_ref, patient_ref, patient_label, study_label, label, series_uid, as_received
			FROM hidden_series WHERE patient_folded = ? AND study_folded = ? ORDER BY folded, label, id LIMIT ?`,
			[]any{label.Fold(patientLabel), label.Fold(studyLabel), tenant.MaxHiddenRows}, func(r Row) error {
				var s tenant.CatalogSeries
				if err := r.Scan(&s.ID, &s.StudyID, &s.PatientID, &s.PatientLabel, &s.StudyLabel, &s.Label, &s.SeriesUID, &s.AsReceived); err != nil {
					return err
				}
				out = append(out, s)
				return nil
			})
	})
	return out, err
}
