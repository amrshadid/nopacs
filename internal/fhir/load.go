// SPDX-License-Identifier: Apache-2.0

package fhir

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// MaxListedInstances bounds the instances a study lists: a study holding
// more is written with its series and their counts, and no instance, so
// one completion never reads, or sends, a whole large study's rows. Ten
// thousand instances write about 1.8 MB.
const MaxListedInstances = 10_000

// MaxListedSeries bounds the series whose instances a study lists: each is one
// read of a metadata file from the storage, so a study of more series is
// written with its series and their counts only.
const MaxListedSeries = 500

// maxPages bounds the pages of one list read, so a store that never ends a
// list cannot hold the reader.
const maxPages = 10_000

// Catalog is what a study is read from: a tenant's catalog.
type Catalog interface {
	// CatalogStudy reads the study (tenant.StudyReads).
	CatalogStudy(ctx context.Context, patientLabel, studyLabel string) (tenant.CatalogStudy, error)
	// ListSeries reads its series (tenant.SeriesReads).
	ListSeries(ctx context.Context, filter tenant.SeriesFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error)
	// ListHeldInstances reads a series' instances (tenant.InstanceReads).
	ListHeldInstances(ctx context.Context, path label.Path, page master.Page) ([]tenant.SeriesInstance, string, error)
}

// StudyReads lists a patient's studies: a tenant's catalog.
type StudyReads interface {
	// ListStudies reads the patient's studies (tenant.StudyReads).
	ListStudies(ctx context.Context, filter tenant.StudyFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error)
}

// HiddenCatalog is what a tenant's catalog says of the rows a published
// delete hides until its purge: they are no longer in any list, but they
// say which studies the delete took and whether they were archived as
// received. A tenant's store that has no such read does not implement it,
// and a removal is then sent as for any study the catalog does not hold.
type HiddenCatalog interface {
	// ListHiddenStudies lists the studies of the patient that a delete not
	// yet purged hides, each with its stable id and labels.
	ListHiddenStudies(ctx context.Context, patientLabel string) ([]tenant.CatalogStudy, error)
	// ListHiddenSeries lists the series of the study that a delete not yet
	// purged hides, each with whether it was archived as received.
	ListHiddenSeries(ctx context.Context, patientLabel, studyLabel string) ([]tenant.CatalogSeries, error)
}

// ErrNoHiddenRead is a tenant's store that cannot read the rows a delete
// hides (it does not implement HiddenCatalog).
var ErrNoHiddenRead = errors.New("fhir: the tenant's store cannot read the rows a delete hides")

// MaxPatientStudies bounds the studies one event of a whole patient sends:
// a patient holding more is sent the first this many by label, and the
// caller says so in its log. One correction thus never makes an unbounded
// run of requests.
const MaxPatientStudies = 2_000

// StudyName names one study a platform may hold.
type StudyName struct {
	// PatientLabel and StudyLabel place it.
	PatientLabel, StudyLabel string
	// StudyID is its stable id, empty when the read does not give one.
	StudyID string
}

// PatientStudies lists the studies the catalog holds under the patient, in
// order of label, at most MaxPatientStudies; more reports whether it left
// some out. A patient the catalog does not hold has none.
func PatientStudies(ctx context.Context, cat StudyReads, patientLabel string) (names []StudyName, more bool, err error) {
	page := master.Page{Limit: master.MaxPageLimit}
	for i := 0; i < maxPages; i++ {
		p, err := cat.ListStudies(ctx, tenant.StudyFilter{PatientLabel: patientLabel, Order: tenant.OrderLabel}, page)
		if fault.KindOf(err) == fault.NotFound {
			return names, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		for _, s := range p.Items {
			if len(names) == MaxPatientStudies {
				return names, true, nil
			}
			names = append(names, StudyName{PatientLabel: s.PatientLabel, StudyLabel: s.Label, StudyID: s.ID})
		}
		if p.Next == "" {
			return names, false, nil
		}
		page.Cursor = p.Next
	}
	return nil, false, errors.New("fhir: the list of the patient's studies did not end")
}

// HiddenStudies lists the studies of the patient that a published delete
// hides, as PatientStudies lists the live ones, bounded the same way.
func HiddenStudies(ctx context.Context, cat HiddenCatalog, patientLabel string) (names []StudyName, more bool, err error) {
	rows, err := cat.ListHiddenStudies(ctx, patientLabel)
	if err != nil {
		return nil, false, err
	}
	for _, s := range rows {
		if len(names) == MaxPatientStudies {
			return names, true, nil
		}
		names = append(names, StudyName{PatientLabel: s.PatientLabel, StudyLabel: s.Label, StudyID: s.ID})
	}
	return names, false, nil
}

// HiddenAsReceived reports whether the study a published delete hides held
// series and every one was archived as received: such a study was never
// sent to a webhook that may not carry what a sender gave, so its removal
// is not either (ErrAsReceived).
func HiddenAsReceived(ctx context.Context, cat HiddenCatalog, patientLabel, studyLabel string) (bool, error) {
	series, err := cat.ListHiddenSeries(ctx, patientLabel, studyLabel)
	if err != nil {
		return false, err
	}
	for _, s := range series {
		if !s.AsReceived {
			return false, nil
		}
	}
	return len(series) > 0, nil
}

// NoStudy returns the error for a study the catalog does not hold: ErrNoStudy,
// or ErrAsReceived when the catalog is one that reads the rows a delete
// hides (a HiddenCatalog), the study is one it hid with every series
// archived as received, and the reader may not carry such values
// (identified false): a webhook never sent the study is not sent its
// removal. A catalog that cannot read hidden rows, or a study whose hidden
// rows are purged, is ErrNoStudy.
func NoStudy(ctx context.Context, cat any, patientLabel, studyLabel string, identified bool) error {
	if hc, ok := cat.(HiddenCatalog); ok && !identified {
		all, err := HiddenAsReceived(ctx, hc, patientLabel, studyLabel)
		if err != nil {
			return err
		}
		if all {
			return ErrAsReceived
		}
	}
	return ErrNoStudy
}

// InstanceFacts is what a series' metadata file says of one instance that
// the catalog's row does not: its SOP Class UID and Instance Number as its
// archived header holds them, each empty when absent.
type InstanceFacts struct {
	// SOPClass is its SOP Class UID.
	SOPClass string
	// Number is its Instance Number, as text.
	Number string
}

// Facts reads the facts of a series' instances by SOP Instance UID. Any
// error (ErrNoFacts for a metadata file missing or not in its form, or a
// storage that does not answer) writes the series' Series Instance UID without its
// instances: the instances are a convenience a study is never held back
// for, and the caller logs what failed.
type Facts func(ctx context.Context, sc tenant.CatalogSeries) (map[string]InstanceFacts, error)

// ErrNoFacts is a series whose instances' facts cannot be read.
var ErrNoFacts = errors.New("fhir: the series' metadata file cannot be read")

// ErrNoStudy is a study the catalog does not hold (any more), or one
// that holds no series: there is no study to write.
var ErrNoStudy = errors.New("fhir: the catalog holds no study for the study")

// ErrAsReceived is a study every series of which was archived as received,
// for a webhook not marked to carry such values: nothing de-identified is
// left to write, so the event is passed.
var ErrAsReceived = errors.New("fhir: every series of the study was archived as received")

// Load reads the study of the tenant named tenantName with these labels
// from the catalog, its series in order of series number (then label), and,
// when it holds at most MaxListedInstances instances in at most
// MaxListedSeries series, each series' instances with their SOP classes
// (facts). A study the catalog does not hold, or that holds no series, is
// ErrNoStudy.
//
// Unless identified (the webhook's allow_identified, which only the
// installation's admin sets, as a sender's), no value a sender gave leaves:
// a study archived as received in any series is written without its Study
// Instance UID and date, and a series archived as received is left out of
// the series, counted only (its UIDs and description are the sender's); a
// study left with no series is ErrAsReceived. The catalog keeps whether a
// row was archived as received on the row itself (CatalogStudy and
// CatalogSeries AsReceived), so the rule reads no instance.
func Load(ctx context.Context, cat Catalog, facts Facts, tenantName, patientLabel, studyLabel string, identified bool) (Study, error) {
	sess, err := cat.CatalogStudy(ctx, patientLabel, studyLabel)
	if fault.KindOf(err) == fault.NotFound {
		return Study{}, ErrNoStudy
	}
	if err != nil {
		return Study{}, err
	}
	var seriesList []tenant.CatalogSeries
	page := master.Page{Limit: master.MaxPageLimit}
	for i := 0; ; i++ {
		if i == maxPages {
			return Study{}, errors.New("fhir: the list of the study's series did not end")
		}
		p, err := cat.ListSeries(ctx, tenant.SeriesFilter{PatientLabel: patientLabel, StudyLabel: studyLabel, Order: tenant.OrderLabel}, page)
		if fault.KindOf(err) == fault.NotFound {
			return Study{}, ErrNoStudy
		}
		if err != nil {
			return Study{}, err
		}
		seriesList = append(seriesList, p.Items...)
		if p.Next == "" {
			break
		}
		page.Cursor = p.Next
	}
	if len(seriesList) == 0 {
		return Study{}, ErrNoStudy
	}
	slices.SortStableFunc(seriesList, func(a, b tenant.CatalogSeries) int {
		if a.Values.HasSeriesNumber != b.Values.HasSeriesNumber {
			if a.Values.HasSeriesNumber {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Values.SeriesNumber, b.Values.SeriesNumber)
	})
	s := Study{Tenant: tenantName, PatientLabel: patientLabel, StudyLabel: studyLabel, StudyID: sess.ID}
	if identified || !sess.AsReceived {
		s.UID, s.StudyDate = sess.StudyUID, sess.StudyDate
	}
	list := sess.Instances <= MaxListedInstances && len(seriesList) <= MaxListedSeries && facts != nil
	for _, sc := range seriesList {
		if sc.AsReceived && !identified {
			s.SeriesLeftOut++
			s.InstancesLeftOut += sc.Instances
			continue
		}
		se := Series{UID: sc.SeriesUID, Number: sc.Values.SeriesNumber, HasNumber: sc.Values.HasSeriesNumber,
			Modality: sc.Values.Modality, Description: sc.Values.SeriesDescription, Instances: sc.Instances}
		if list && sc.Instances > 0 {
			if se.Listed, err = listed(ctx, cat, facts, sc); err != nil {
				return Study{}, err
			}
		}
		s.Series = append(s.Series, se)
	}
	if len(s.Series) == 0 {
		return Study{}, ErrAsReceived
	}
	return s, nil
}

// listed returns a series' instances with their SOP classes, in order of
// SOP Instance UID; none when the series' facts cannot be read, whatever the
// reason, or when one instance's class is not known, since an instance is
// written only with its class (ImagingStudy.series.instance.sopClass 1..1).
// An error is a failure to read the catalog's own rows.
func listed(ctx context.Context, cat Catalog, facts Facts, sc tenant.CatalogSeries) ([]Instance, error) {
	f, err := facts(ctx, sc)
	if err != nil {
		return nil, nil
	}
	path := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
	var out []Instance
	var rowClasses map[string]string
	page := master.Page{Limit: master.MaxPageLimit}
	for i := 0; ; i++ {
		if i == maxPages {
			return nil, errors.New("fhir: the list of the series' instances did not end")
		}
		rows, next, err := cat.ListHeldInstances(ctx, path, page)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			x := f[r.SOPInstanceUID]
			if x.SOPClass == "" {
				// The line of an instance whose data set was left out for its
				// length holds no class; its search row does, read from the
				// header the archive read.
				if rowClasses == nil {
					if rowClasses, err = seriesRowClasses(ctx, cat, path); err != nil {
						return nil, err
					}
				}
				x.SOPClass = rowClasses[r.SOPInstanceUID]
			}
			if x.SOPClass == "" {
				return nil, nil
			}
			in := Instance{UID: r.SOPInstanceUID, SOPClass: x.SOPClass}
			if n, err := strconv.ParseInt(x.Number, 10, 64); err == nil && n >= 0 {
				in.Number, in.HasNumber = n, true
			}
			out = append(out, in)
		}
		if next == "" {
			return out, nil
		}
		page.Cursor = next
	}
}

// seriesRowClasses reads the SOP Classes the series' instance search rows
// hold, when the catalog keeps them (tenant.SeriesClasses); none otherwise.
func seriesRowClasses(ctx context.Context, cat Catalog, path label.Path) (map[string]string, error) {
	rc, ok := cat.(tenant.SeriesClasses)
	if !ok {
		return map[string]string{}, nil
	}
	return rc.SeriesSOPClasses(ctx, path)
}
