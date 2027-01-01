// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Row is a row or rows being read, as both drivers' result types are.
type Row interface {
	// Series copies the row's columns into dest, in order.
	Scan(dest ...any) error
}

// CatalogRunner runs the catalog's statements on one tenant's database:
// what differs between the drivers besides the text CatalogSQL writes.
type CatalogRunner interface {
	// Rows runs q and calls scan with each row it returns; a failure is
	// returned as the driver's error, with message.
	Rows(ctx context.Context, message string, q CatalogRead, scan func(Row) error) error
	// One runs q and scans its one row; no row is NotFound, with what,
	// and another failure the driver's error, with message. scan returns
	// the row's own error unchanged, so no row is told apart.
	One(ctx context.Context, what, message string, q CatalogRead, scan func(Row) error) error
	// Totals returns the tenant's running totals.
	Totals(ctx context.Context) (tenant.CatalogCounts, error)
	// Binding returns what a list's cursor is bound to: the tenant and
	// parts.
	Binding(parts ...string) string
}

// CatalogReader is the catalog's reads (tenant.CatalogReads) on a SQL
// database, which both drivers answer with: which statement a list sends,
// which running total answers its count, that a patient or study the
// filter names exists, its cursor, and a study's modalities. T is the
// type a time column is read into (a time, or microseconds).
type CatalogReader[T any] struct {
	// SQL writes the statements in the driver's terms.
	SQL CatalogSQL
	// Run runs them.
	Run CatalogRunner
	// Time returns the time a column read into a T holds, in UTC.
	Time func(T) time.Time
}

// patientRow is a patient read with its key.
type patientRow struct {
	key CatalogKey
	s   tenant.CatalogPatient
}

// studyRow is a study read with its key.
type studyRow struct {
	key CatalogKey
	s   tenant.CatalogStudy
}

// seriesRow is a series read with its key.
type seriesRow struct {
	key CatalogKey
	s   tenant.CatalogSeries
}

// scanPatient reads a row of PatientColumns.
func (c CatalogReader[T]) scanPatient(row Row, r *patientRow) error {
	var created, updated T
	err := row.Scan(&r.key.ID, &created, &r.key.Folded, &r.s.Label, &r.s.Studies, &r.s.Instances, &r.s.Bytes, &updated, &r.s.ID)
	r.key.Created, r.s.Updated = c.Time(created), c.Time(updated)
	r.s.Created = r.key.Created
	return err
}

// scanStudy reads a row of StudyColumns.
func (c CatalogReader[T]) scanStudy(row Row, r *studyRow) error {
	var created, updated T
	err := row.Scan(&r.key.ID, &created, &r.key.PatientFolded, &r.key.Folded, &r.s.StudyDate, &r.s.PatientLabel, &r.s.Label,
		&r.s.StudyUID, &r.s.Series, &r.s.Instances, &r.s.Bytes, &r.s.Storage, &r.s.Receiver, &updated, &r.s.AsReceived, &r.s.ID,
		&r.s.PatientID, &r.s.VisitNumber, &r.s.VisitIndex)
	r.key.StudyDate = r.s.StudyDate
	r.key.Created, r.s.Updated = c.Time(created), c.Time(updated)
	r.key.Updated = r.s.Updated
	r.s.Created = r.key.Created
	return err
}

// scanSeries reads a row of SeriesColumns.
func (c CatalogReader[T]) scanSeries(row Row, r *seriesRow) error {
	var created, updated T
	var number *int32
	var manifest []byte
	err := row.Scan(&r.key.ID, &created, &r.key.PatientFolded, &r.key.StudyFolded, &r.key.Folded, &r.key.DescriptionFolded,
		&r.s.PatientLabel, &r.s.StudyLabel, &r.s.Label, &r.s.SeriesUID, &r.s.Values.Modality, &r.s.Values.SeriesDescription,
		&number, &r.s.Instances, &r.s.Bytes, &r.s.Storage, &manifest, &r.s.Receiver, &updated, &r.s.AsReceived, &r.s.ID, &r.s.StudyID,
		&r.s.PatientID, &r.s.Run.Base, &r.s.Run.Number)
	if number != nil {
		r.s.Values.SeriesNumber, r.s.Values.HasSeriesNumber = *number, true
	}
	r.s.ManifestSHA256 = ToSHA256(manifest)
	r.key.Created, r.s.Updated = c.Time(created), c.Time(updated)
	r.s.Created = r.key.Created
	return err
}

// scanHeld reads a row of HeldInstanceColumns, its key as the row keeps it.
func (c CatalogReader[T]) scanHeld(row Row, in *tenant.SeriesInstance) error {
	var sum, archived []byte
	var held T
	var mark string
	err := row.Scan(&in.SOPInstanceUID, &in.ReceptionID, &in.Key, &in.Offset, &in.Length, &in.Size, &sum, &archived, &held,
		&in.Profile.Name, &in.Profile.Version, &mark, &in.PixelRiskAccepted)
	in.SHA256, in.ArchivedSHA256, in.Held, in.Damaged = ToSHA256(sum), ToSHA256(archived), c.Time(held), mark != ""
	return err
}

// placeHeld gives instances read by scanHeld from a series their series'
// storage and their key (tenant.InstanceKey), made from the labels the series
// holds, which are those the instances were archived under.
func placeHeld(series tenant.CatalogSeries, ins []tenant.SeriesInstance) error {
	p := label.Path{Patient: series.PatientLabel, Study: series.StudyLabel, Series: series.Label}
	storage := series.Storage
	for i := range ins {
		key, err := tenant.InstanceKey(p, ins[i].SOPInstanceUID, ins[i].Key)
		if err != nil {
			return err
		}
		ins[i].Storage, ins[i].Key = storage, key
	}
	return nil
}

// rows runs q and reads each row with scan into a new element of the
// result.
func rows[E any](ctx context.Context, run CatalogRunner, message string, q CatalogRead, scan func(Row, *E) error) ([]E, error) {
	var out []E
	err := run.Rows(ctx, message, q, func(row Row) error {
		var e E
		if err := scan(row, &e); err != nil {
			return err
		}
		out = append(out, e)
		return nil
	})
	return out, err
}

// one runs q and reads its one row with scan, or returns NotFound with
// what.
func one[E any](ctx context.Context, run CatalogRunner, what, message string, q CatalogRead, scan func(Row, *E) error) (E, error) {
	var e E
	err := run.One(ctx, what, message, q, func(row Row) error { return scan(row, &e) })
	return e, err
}

// patientByLabel reads the patient with this label, or NotFound.
func (c CatalogReader[T]) patientByLabel(ctx context.Context, patientLabel string) (patientRow, error) {
	return one(ctx, c.Run, "the tenant has no patient with this label", "the patient cannot be read",
		c.SQL.PatientByLabel(patientLabel), c.scanPatient)
}

// studyByLabels reads the study with these labels, or NotFound.
func (c CatalogReader[T]) studyByLabels(ctx context.Context, patientLabel, studyLabel string) (studyRow, error) {
	return one(ctx, c.Run, "the tenant has no study with these labels", "the study cannot be read",
		c.SQL.StudyByLabels(patientLabel, studyLabel), c.scanStudy)
}

// seriesByLabels reads the series with these labels, or NotFound.
func (c CatalogReader[T]) seriesByLabels(ctx context.Context, p label.Path) (seriesRow, error) {
	return one(ctx, c.Run, "the tenant has no series with these labels", "the series cannot be read", c.SQL.SeriesByLabels(p), c.scanOneSeries)
}

// scanOneSeries reads a row of SeriesColumns and seriesSidecarColumn.
func (c CatalogReader[T]) scanOneSeries(row Row, r *seriesRow) error {
	var created, updated T
	var number *int32
	var manifest, sidecar []byte
	err := row.Scan(&r.key.ID, &created, &r.key.PatientFolded, &r.key.StudyFolded, &r.key.Folded, &r.key.DescriptionFolded,
		&r.s.PatientLabel, &r.s.StudyLabel, &r.s.Label, &r.s.SeriesUID, &r.s.Values.Modality, &r.s.Values.SeriesDescription,
		&number, &r.s.Instances, &r.s.Bytes, &r.s.Storage, &manifest, &r.s.Receiver, &updated, &r.s.AsReceived, &r.s.ID, &r.s.StudyID,
		&r.s.PatientID, &r.s.Run.Base, &r.s.Run.Number, &sidecar)
	if number != nil {
		r.s.Values.SeriesNumber, r.s.Values.HasSeriesNumber = *number, true
	}
	r.s.ManifestSHA256, r.s.SidecarSHA256 = ToSHA256(manifest), ToSHA256(sidecar)
	r.key.Created, r.s.Updated = c.Time(created), c.Time(updated)
	r.s.Created = r.key.Created
	return err
}

// tenantTotal returns the tenant's running total that pick chooses.
func (c CatalogReader[T]) tenantTotal(ctx context.Context, pick func(tenant.CatalogCounts) int64) (*int64, error) {
	totals, err := c.Run.Totals(ctx)
	if err != nil {
		return nil, err
	}
	n := pick(totals)
	return &n, nil
}

// CatalogPatient implements tenant.PatientReads.
func (c CatalogReader[T]) CatalogPatient(ctx context.Context, patientLabel string) (tenant.CatalogPatient, error) {
	if err := tenant.ValidateLabel("patient", patientLabel); err != nil {
		return tenant.CatalogPatient{}, err
	}
	r, err := c.patientByLabel(ctx, patientLabel)
	return r.s, err
}

// ListPatients implements tenant.PatientReads.
func (c CatalogReader[T]) ListPatients(ctx context.Context, f tenant.PatientFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogPatient], error) {
	var out tenant.CatalogPage[tenant.CatalogPatient]
	if err := f.Validate(); err != nil {
		return out, err
	}
	binding := c.Run.Binding(patientFilterParts(f)...)
	after, err := catalogAfter(page, ListCatalogPatients, binding, f.Order, levelPatients,
		func(k CatalogKey) bool { return patientKeyFits(f, k) })
	if err != nil {
		return out, err
	}
	if f.Total() == tenant.TotalTenant {
		if out.Total, err = c.tenantTotal(ctx, func(t tenant.CatalogCounts) int64 { return t.Patients }); err != nil {
			return out, err
		}
	}
	got, err := rows(ctx, c.Run, "the patients cannot be listed", c.SQL.Patients(f, after, page.Limit+1), c.scanPatient)
	if err != nil {
		return out, err
	}
	got, last, more := Cut(got, page.Limit)
	keys := make([]int64, len(got))
	for i, r := range got {
		keys[i] = r.key.ID
	}
	topics, err := c.topicsOf(ctx, tenant.TopicPatient, keys)
	if err != nil {
		return out, err
	}
	for _, r := range got {
		out.Items = append(out.Items, r.s)
	}
	out.Topics = topics
	if more {
		out.Next = catalogCursor(ListCatalogPatients, binding, f.Order, levelPatients, last.key)
	}
	return out, nil
}

// CatalogStudy implements tenant.StudyReads.
func (c CatalogReader[T]) CatalogStudy(ctx context.Context, patientLabel, studyLabel string) (tenant.CatalogStudy, error) {
	for _, l := range [][2]string{{"patient", patientLabel}, {"study", studyLabel}} {
		if err := tenant.ValidateLabel(l[0], l[1]); err != nil {
			return tenant.CatalogStudy{}, err
		}
	}
	r, err := c.studyByLabels(ctx, patientLabel, studyLabel)
	if err != nil {
		return tenant.CatalogStudy{}, err
	}
	got := []studyRow{r}
	if err := c.addModalities(ctx, got); err != nil {
		return tenant.CatalogStudy{}, err
	}
	return got[0].s, nil
}

// ListStudies implements tenant.StudyReads.
func (c CatalogReader[T]) ListStudies(ctx context.Context, f tenant.StudyFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error) {
	var out tenant.CatalogPage[tenant.CatalogStudy]
	if err := f.Validate(); err != nil {
		return out, err
	}
	phases := studyPhases(f)
	if err := page.Validate(); err != nil {
		return out, err
	}
	// A cursor belongs to the phase whose binding it carries.
	start, after := 0, (*CatalogKey)(nil)
	if page.Cursor != "" {
		var first error
		for i, ph := range phases {
			a, aerr := catalogAfter(page, ListCatalogStudies, c.Run.Binding(studyFilterParts(ph)...), studyOrder(ph), levelStudies,
				func(k CatalogKey) bool { return studyKeyFits(ph, k) })
			if aerr == nil {
				start, after, first = i, a, nil
				break
			}
			if i == 0 {
				first = aerr
			}
		}
		if first != nil {
			return out, first
		}
	}
	var err error
	var patientID int64
	if f.PatientLabel != "" {
		sub, err := c.patientByLabel(ctx, f.PatientLabel)
		if err != nil {
			return out, err
		}
		patientID = sub.key.ID
		if f.Total() == tenant.TotalParent {
			out.Total = &sub.s.Studies
		}
	} else if f.Total() == tenant.TotalTenant {
		if out.Total, err = c.tenantTotal(ctx, func(t tenant.CatalogCounts) int64 { return t.Studies }); err != nil {
			return out, err
		}
	}
	// The rows of the phases, in order, up to one more than the page: the
	// next phase is read only for what the one before did not fill.
	var got []studyRow
	var from []int
	for i := start; i < len(phases) && len(got) <= page.Limit; i++ {
		ph := phases[i]
		rest := page.Limit + 1 - len(got)
		q := c.SQL.Studies(ph, patientID, after, rest)
		var rs []studyRow
		if StudiesOfModality(ph) {
			rs, err = c.studiesOfModality(ctx, q)
		} else {
			rs, err = rows(ctx, c.Run, "the studies cannot be listed", q, c.scanStudy)
		}
		if err != nil {
			return out, err
		}
		for range rs {
			from = append(from, i)
		}
		got, after = append(got, rs...), nil
	}
	cut, last, more := Cut(got, page.Limit)
	if err := c.addModalities(ctx, cut); err != nil {
		return out, err
	}
	keys := make([]int64, len(cut))
	for i, r := range cut {
		keys[i] = r.key.ID
	}
	topics, err := c.topicsOf(ctx, tenant.TopicStudy, keys)
	if err != nil {
		return out, err
	}
	for _, r := range cut {
		out.Items = append(out.Items, r.s)
	}
	out.Topics = topics
	if more {
		ph := phases[from[len(cut)-1]]
		out.Next = catalogCursor(ListCatalogStudies, c.Run.Binding(studyFilterParts(ph)...), studyOrder(ph), levelStudies, last.key)
	}
	return out, nil
}

// studyPhases returns the filters a list is read through, in order. One,
// the filter, but for an order by study date or in visit order that hides
// the studies archived as received (tenant.OriginalsHidden) with no range
// of dates: those studies, whose dates are not shown, follow in label
// order.
func studyPhases(f tenant.StudyFilter) []tenant.StudyFilter {
	dated := f.Order == tenant.OrderStudyDate || f.Order == tenant.OrderVisit
	if f.Originals != tenant.OriginalsHidden || !dated || f.StudyDateStart != "" || f.StudyDateEnd != "" {
		return []tenant.StudyFilter{f}
	}
	rest := tenant.StudyFilter{PatientLabel: f.PatientLabel, Order: tenant.OrderLabel, Originals: tenant.OriginalsOnly}
	return []tenant.StudyFilter{f, rest}
}

// studiesOfModality reads a page of a modality's studies: their ids in
// order from study_modalities, then the studies by id.
func (c CatalogReader[T]) studiesOfModality(ctx context.Context, q CatalogRead) ([]studyRow, error) {
	ids, err := rows(ctx, c.Run, "the studies cannot be listed", q, func(row Row, id *int64) error {
		var created T
		return row.Scan(id, &created)
	})
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	byIDs, err := c.SQL.StudiesByID(ids)
	if err != nil {
		return nil, err
	}
	found, err := rows(ctx, c.Run, "the studies cannot be listed", byIDs, c.scanStudy)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]studyRow, len(found))
	for _, r := range found {
		byID[r.key.ID] = r
	}
	out := make([]studyRow, 0, len(ids))
	for _, id := range ids {
		// A study is never removed, so each id has its row.
		if r, ok := byID[id]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

// addModalities sets the modalities of each study read, each once, in
// byte order.
func (c CatalogReader[T]) addModalities(ctx context.Context, got []studyRow) error {
	if len(got) == 0 {
		return nil
	}
	ids := make([]int64, len(got))
	at := make(map[int64]int, len(got))
	for i, r := range got {
		ids[i], at[r.key.ID] = r.key.ID, i
	}
	q, err := c.SQL.ModalitiesOf(ids)
	if err != nil {
		return err
	}
	type pair struct {
		id       int64
		modality string
	}
	pairs, err := rows(ctx, c.Run, "the studies' modalities cannot be read", q, func(row Row, p *pair) error {
		return row.Scan(&p.id, &p.modality)
	})
	if err != nil {
		return err
	}
	for _, p := range pairs {
		i := at[p.id]
		got[i].s.Modalities = append(got[i].s.Modalities, p.modality)
	}
	for i := range got {
		slices.Sort(got[i].s.Modalities)
	}
	return nil
}

// CatalogSeries implements tenant.SeriesReads.
func (c CatalogReader[T]) CatalogSeries(ctx context.Context, p label.Path) (tenant.CatalogSeries, error) {
	if err := tenant.ValidateSeriesPath(p); err != nil {
		return tenant.CatalogSeries{}, err
	}
	r, err := c.seriesByLabels(ctx, p)
	return r.s, err
}

// ListSeries implements tenant.SeriesReads.
func (c CatalogReader[T]) ListSeries(ctx context.Context, f tenant.SeriesFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
	var out tenant.CatalogPage[tenant.CatalogSeries]
	if err := f.Validate(); err != nil {
		return out, err
	}
	phases := seriesPhases(f)
	if err := page.Validate(); err != nil {
		return out, err
	}
	start, after := 0, (*CatalogKey)(nil)
	if page.Cursor != "" {
		var first error
		for i, ph := range phases {
			a, aerr := catalogAfter(page, ListCatalogSeries, c.Run.Binding(seriesFilterParts(ph)...), ph.Order, levelSeries,
				func(k CatalogKey) bool { return seriesKeyFits(ph, k) })
			if aerr == nil {
				start, after, first = i, a, nil
				break
			}
			if i == 0 {
				first = aerr
			}
		}
		if first != nil {
			return out, first
		}
	}
	var err error
	var studyID int64
	switch {
	case f.StudyLabel != "":
		se, err := c.studyByLabels(ctx, f.PatientLabel, f.StudyLabel)
		if err != nil {
			return out, err
		}
		studyID = se.key.ID
		if f.Total() == tenant.TotalParent {
			out.Total = &se.s.Series
		}
	case f.PatientLabel != "":
		if _, err := c.patientByLabel(ctx, f.PatientLabel); err != nil {
			return out, err
		}
	case f.Total() == tenant.TotalTenant:
		if out.Total, err = c.tenantTotal(ctx, func(t tenant.CatalogCounts) int64 { return t.Series }); err != nil {
			return out, err
		}
	}
	if f.WithoutDefacing {
		// One phase: the filter is served in the newest order only.
		got, last, err := c.seriesWithoutDefacing(ctx, f, studyID, after, page.Limit)
		if err != nil {
			return out, err
		}
		if err := c.addSeries(ctx, &out, got); err != nil {
			return out, err
		}
		if last != nil {
			out.Next = catalogCursor(ListCatalogSeries, c.Run.Binding(seriesFilterParts(f)...), f.Order, levelSeries, *last)
		}
		return out, nil
	}
	var got []seriesRow
	var from []int
	for i := start; i < len(phases) && len(got) <= page.Limit; i++ {
		rs, err := rows(ctx, c.Run, "the series cannot be listed", c.SQL.Series(phases[i], studyID, after, page.Limit+1-len(got)), c.scanSeries)
		if err != nil {
			return out, err
		}
		for range rs {
			from = append(from, i)
		}
		got, after = append(got, rs...), nil
	}
	cut, last, more := Cut(got, page.Limit)
	if err := c.addSeries(ctx, &out, cut); err != nil {
		return out, err
	}
	if more {
		ph := phases[from[len(cut)-1]]
		out.Next = catalogCursor(ListCatalogSeries, c.Run.Binding(seriesFilterParts(ph)...), ph.Order, levelSeries, last.key)
	}
	return out, nil
}

// addSeries puts the series read into the page, each with its topics.
func (c CatalogReader[T]) addSeries(ctx context.Context, out *tenant.CatalogPage[tenant.CatalogSeries], got []seriesRow) error {
	keys := make([]int64, len(got))
	for i, r := range got {
		keys[i] = r.key.ID
	}
	topics, err := c.topicsOf(ctx, tenant.TopicSeries, keys)
	if err != nil {
		return err
	}
	for _, r := range got {
		out.Items = append(out.Items, r.s)
	}
	out.Topics = topics
	return nil
}

// seriesPhases is studyPhases for series: an order by series description
// that hides the series archived as received, with no description prefix,
// is followed by those series in label order.
func seriesPhases(f tenant.SeriesFilter) []tenant.SeriesFilter {
	if f.Originals != tenant.OriginalsHidden || f.Order != tenant.OrderSeriesDescription || f.DescriptionPrefix != "" {
		return []tenant.SeriesFilter{f}
	}
	return []tenant.SeriesFilter{f, {Order: tenant.OrderLabel, Originals: tenant.OriginalsOnly}}
}

// ListHeldInstances implements tenant.InstanceReads.
func (c CatalogReader[T]) ListHeldInstances(ctx context.Context, p label.Path, page master.Page) ([]tenant.SeriesInstance, string, error) {
	if err := tenant.ValidateSeriesPath(p); err != nil {
		return nil, "", err
	}
	binding := c.Run.Binding(ListHeldInstances, p.Patient, p.Study, p.Series)
	after, err := heldAfter(page, binding)
	if err != nil {
		return nil, "", err
	}
	series, err := c.seriesByLabels(ctx, p)
	if err != nil {
		return nil, "", err
	}
	out, err := rows(ctx, c.Run, "the series' instances cannot be listed", c.SQL.HeldInstances(series.key.ID, after, page.Limit+1), c.scanHeld)
	if err == nil {
		err = placeHeld(series.s, out)
	}
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, EncodeCursor(ListHeldInstances, binding, last.SOPInstanceUID), nil
}

// largestInstanceSQL reads the largest instance file and the furthest end
// of an instance's range in its object: an aggregate, so always one row.
const largestInstanceSQL = `SELECT COALESCE(MAX(size), 0), COALESCE(MAX(byte_offset + byte_length), 0) FROM instances`

// LargestInstance implements tenant.InstanceSizes.
func (c CatalogReader[T]) LargestInstance(ctx context.Context) (int64, error) {
	var size, extent int64
	err := c.Run.One(ctx, "the catalog's instances cannot be read", "the largest instance cannot be read", CatalogRead{SQL: largestInstanceSQL},
		func(row Row) error { return row.Scan(&size, &extent) })
	if err != nil {
		return 0, err
	}
	return max(size, extent), nil
}

// HeldInstance implements tenant.InstanceReads.
func (c CatalogReader[T]) HeldInstance(ctx context.Context, p label.Path, uid string) (tenant.SeriesInstance, error) {
	if err := tenant.ValidateSeriesPath(p); err != nil {
		return tenant.SeriesInstance{}, err
	}
	if err := tenant.ValidateInstanceUID(uid); err != nil {
		return tenant.SeriesInstance{}, err
	}
	series, err := c.seriesByLabels(ctx, p)
	if err != nil {
		return tenant.SeriesInstance{}, err
	}
	in, err := one(ctx, c.Run, "the series holds no instance with this SOP Instance UID", "the instance cannot be read",
		c.SQL.HeldInstance(series.key.ID, uid), c.scanHeld)
	if err != nil {
		return tenant.SeriesInstance{}, err
	}
	got := []tenant.SeriesInstance{in}
	if err := placeHeld(series.s, got); err != nil {
		return tenant.SeriesInstance{}, err
	}
	return got[0], nil
}
