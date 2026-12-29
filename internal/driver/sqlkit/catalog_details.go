// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"database/sql"
	"strings"

	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The catalog's batched reads by stable id: the rows of many ids, and the
// values their search rows hold, each in a fixed number of statements
// whatever the number of ids, so a page costs no statement a row. Every row
// is found by the unique index on ref of its table.

// refIn adds the condition that column is one of refs, each a parameter.
func (b *builder) refIn(column string, refs []string) {
	marks := make([]string, len(refs))
	for i, r := range refs {
		marks[i] = b.arg(r)
	}
	b.cond = append(b.cond, column+" IN ("+strings.Join(marks, ", ")+")")
}

// CatalogPatientsByID implements tenant.PatientReads.
func (c CatalogReader[T]) CatalogPatientsByID(ctx context.Context, ids []string) ([]tenant.CatalogPatient, error) {
	if err := tenant.ValidateCatalogBatch("patient", ids); err != nil || len(ids) == 0 {
		return nil, err
	}
	b := &builder{c: c.SQL}
	b.refIn("ref", ids)
	got, err := rows(ctx, c.Run, "the patients cannot be read", b.one(PatientColumns, "patients"), c.scanPatient)
	if err != nil {
		return nil, err
	}
	out := make([]tenant.CatalogPatient, len(got))
	for i, r := range got {
		out[i] = r.s
	}
	return out, nil
}

// PatientsWithoutOriginals implements tenant.PatientReads: each patient's
// studies are probed by their patient's index.
func (c CatalogReader[T]) PatientsWithoutOriginals(ctx context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if err := tenant.ValidateCatalogBatch("patient", ids); err != nil || len(ids) == 0 {
		return out, err
	}
	b := &builder{c: c.SQL}
	b.refIn("ref", ids)
	b.cond = append(b.cond, "NOT EXISTS (SELECT 1 FROM studies AS s WHERE s.patient_id = patients.id AND s.as_received)")
	err := c.Run.Rows(ctx, "the patients cannot be read", b.one("ref", "patients"), func(row Row) error {
		var ref string
		if err := row.Scan(&ref); err != nil {
			return err
		}
		out[ref] = true
		return nil
	})
	return out, err
}

// CatalogStudiesByID implements tenant.StudyReads: the studies, then their
// modalities.
func (c CatalogReader[T]) CatalogStudiesByID(ctx context.Context, ids []string) ([]tenant.CatalogStudy, error) {
	if err := tenant.ValidateCatalogBatch("study", ids); err != nil || len(ids) == 0 {
		return nil, err
	}
	b := &builder{c: c.SQL}
	b.refIn("ref", ids)
	got, err := rows(ctx, c.Run, "the studies cannot be read", b.one(StudyColumns, "studies"), c.scanStudy)
	if err != nil {
		return nil, err
	}
	if err := c.addModalities(ctx, got); err != nil {
		return nil, err
	}
	out := make([]tenant.CatalogStudy, len(got))
	for i, r := range got {
		out[i] = r.s
	}
	return out, nil
}

// CatalogStudyDescriptions implements tenant.StudyReads. Study Description
// is the same in each file of a study (PS3.4 C.6.2.1.2) and is held on each
// series' search row, so it is taken from the first cataloged series that
// has one.
func (c CatalogReader[T]) CatalogStudyDescriptions(ctx context.Context, ids []string) (map[string]tenant.StudyDescription, error) {
	out := map[string]tenant.StudyDescription{}
	if err := tenant.ValidateCatalogBatch("study", ids); err != nil || len(ids) == 0 {
		return out, err
	}
	b := &builder{c: c.SQL}
	b.refIn("ref", ids)
	columns := `ref, as_received, (SELECT t.study_description FROM series AS s JOIN ` + search.SeriesTable + ` AS t ON t.series_id = s.id
		WHERE s.study_id = studies.id AND t.study_description IS NOT NULL ORDER BY s.id LIMIT 1)`
	err := c.Run.Rows(ctx, "the studies' descriptions cannot be read", b.one(columns, "studies"), func(row Row) error {
		var ref string
		var d tenant.StudyDescription
		var text sql.NullString
		if err := row.Scan(&ref, &d.AsReceived, &text); err != nil {
			return err
		}
		d.Text = tenant.HeaderText(text.String)
		out[ref] = d
		return nil
	})
	return out, err
}

// CatalogSeriesAttributes implements tenant.SeriesReads. Image Type, of
// several values, is read first and the row with its mark last, so a file
// archived as received between the two marks the row read after its values.
func (c CatalogReader[T]) CatalogSeriesAttributes(ctx context.Context, ids []string) (map[string]tenant.SeriesAttributes, error) {
	out := map[string]tenant.SeriesAttributes{}
	if err := tenant.ValidateCatalogBatch("series", ids); err != nil || len(ids) == 0 {
		return out, err
	}
	types, err := c.imageTypes(ctx, ids)
	if err != nil {
		return nil, err
	}
	b := &builder{c: c.SQL}
	b.refIn("series.ref", ids)
	read := b.one(`series.ref, series.as_received, t.protocol_name, t.body_part_examined, t.manufacturer,
		t.magnetic_field_strength, t.slice_thickness, t.repetition_time, t.echo_time`,
		"series JOIN "+search.SeriesTable+" AS t ON t.series_id = series.id")
	err = c.Run.Rows(ctx, "the series' attributes cannot be read", read, func(row Row) error {
		var ref string
		var a tenant.SeriesAttributes
		var protocol, body, maker sql.NullString
		var field, thickness, repetition, echo sql.NullFloat64
		if err := row.Scan(&ref, &a.AsReceived, &protocol, &body, &maker, &field, &thickness, &repetition, &echo); err != nil {
			return err
		}
		a.ProtocolName, a.BodyPartExamined, a.Manufacturer = tenant.HeaderText(protocol.String), tenant.HeaderText(body.String),
			tenant.HeaderText(maker.String)
		a.MagneticFieldStrength, a.SliceThickness = number(field), number(thickness)
		a.RepetitionTime, a.EchoTime = number(repetition), number(echo)
		a.ImageType = types[ref]
		out[ref] = a
		return nil
	})
	return out, err
}

// number returns a column's number, nil for none.
func number(n sql.NullFloat64) *float64 {
	if !n.Valid {
		return nil
	}
	return &n.Float64
}

// imageTypes reads the Image Type values of the series of these ids, each in
// the order its file wrote them.
func (c CatalogReader[T]) imageTypes(ctx context.Context, ids []string) (map[string][]string, error) {
	table := search.SeriesTable + "_image_type"
	b := &builder{c: c.SQL}
	b.refIn("series.ref", ids)
	read := b.one("series.ref, v."+search.PlaceColumn+", v.image_type", "series JOIN "+table+" AS v ON v.series_id = series.id")
	parts := map[string][]search.Part{}
	err := c.Run.Rows(ctx, "the series' image types cannot be read", read, func(row Row) error {
		var ref string
		var p search.Part
		var v sql.NullString
		if err := row.Scan(&ref, &p.Place, &v); err != nil {
			return err
		}
		p.Text = tenant.HeaderText(v.String)
		parts[ref] = append(parts[ref], p)
		return nil
	})
	out := make(map[string][]string, len(parts))
	for ref, ps := range parts {
		out[ref] = search.Assemble(ps)
	}
	return out, err
}
