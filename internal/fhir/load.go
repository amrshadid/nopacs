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
