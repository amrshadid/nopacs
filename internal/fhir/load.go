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

// MaxListedInstances bounds the instances a study lists: a session holding
// more is written with its series and their counts, and no instance, so
// one completion never reads, or sends, a whole large study's rows. Ten
// thousand instances write about 1.8 MB.
const MaxListedInstances = 10_000

// MaxListedScans bounds the scans whose instances a study lists: each is one
// read of a metadata file from the storage, so a session of more scans is
// written with its series and their counts only.
const MaxListedScans = 500

// maxPages bounds the pages of one list read, so a store that never ends a
// list cannot hold the reader.
const maxPages = 10_000

// Catalog is what a study is read from: a tenant's catalog.
type Catalog interface {
	// CatalogSession reads the session (tenant.SessionReads).
	CatalogSession(ctx context.Context, subjectLabel, sessionLabel string) (tenant.CatalogSession, error)
	// ListScans reads its scans (tenant.ScanReads).
	ListScans(ctx context.Context, filter tenant.ScanFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogScan], error)
	// ListHeldInstances reads a scan's instances (tenant.InstanceReads).
	ListHeldInstances(ctx context.Context, path label.Path, page master.Page) ([]tenant.ScanInstance, string, error)
}

// InstanceFacts is what a scan's metadata file says of one instance that
// the catalog's row does not: its SOP Class UID and Instance Number as its
// archived header holds them, each empty when absent.
type InstanceFacts struct {
	// SOPClass is its SOP Class UID.
	SOPClass string
	// Number is its Instance Number, as text.
	Number string
}

// Facts reads the facts of a scan's instances by SOP Instance UID. Any
// error (ErrNoFacts for a metadata file missing or not in its form, or a
// storage that does not answer) writes the scan's series without its
// instances: the instances are a convenience a study is never held back
// for, and the caller logs what failed.
type Facts func(ctx context.Context, sc tenant.CatalogScan) (map[string]InstanceFacts, error)

// ErrNoFacts is a scan whose instances' facts cannot be read.
var ErrNoFacts = errors.New("fhir: the scan's metadata file cannot be read")

// ErrNoSession is a session the catalog does not hold (any more), or one
// that holds no scan: there is no study to write.
var ErrNoSession = errors.New("fhir: the catalog holds no study for the session")

// ErrAsReceived is a session every scan of which was archived as received,
// for a webhook not marked to carry such values: nothing de-identified is
// left to write, so the event is passed.
var ErrAsReceived = errors.New("fhir: every scan of the session was archived as received")

// Load reads the session of the tenant named tenantName with these labels
// from the catalog, its scans in order of series number (then label), and,
// when it holds at most MaxListedInstances instances in at most
// MaxListedScans scans, each scan's instances with their SOP classes
// (facts). A session the catalog does not hold, or that holds no scan, is
// ErrNoSession.
//
// Unless identified (the webhook's allow_identified, which only the
// installation's admin sets, as a sender's), no value a sender gave leaves:
// a session archived as received in any scan is written without its Study
// Instance UID and date, and a scan archived as received is left out of
// the series, counted only (its UIDs and description are the sender's); a
// session left with no scan is ErrAsReceived. The catalog keeps whether a
// row was archived as received on the row itself (CatalogSession and
// CatalogScan AsReceived), so the rule reads no instance.
func Load(ctx context.Context, cat Catalog, facts Facts, tenantName, subjectLabel, sessionLabel string, identified bool) (Study, error) {
	sess, err := cat.CatalogSession(ctx, subjectLabel, sessionLabel)
	if fault.KindOf(err) == fault.NotFound {
		return Study{}, ErrNoSession
	}
	if err != nil {
		return Study{}, err
	}
	var scans []tenant.CatalogScan
	page := master.Page{Limit: master.MaxPageLimit}
	for i := 0; ; i++ {
		if i == maxPages {
			return Study{}, errors.New("fhir: the list of the session's scans did not end")
		}
		p, err := cat.ListScans(ctx, tenant.ScanFilter{SubjectLabel: subjectLabel, SessionLabel: sessionLabel, Order: tenant.OrderLabel}, page)
		if fault.KindOf(err) == fault.NotFound {
			return Study{}, ErrNoSession
		}
		if err != nil {
			return Study{}, err
		}
		scans = append(scans, p.Items...)
		if p.Next == "" {
			break
		}
		page.Cursor = p.Next
	}
	if len(scans) == 0 {
		return Study{}, ErrNoSession
	}
	slices.SortStableFunc(scans, func(a, b tenant.CatalogScan) int {
		if a.Values.HasSeriesNumber != b.Values.HasSeriesNumber {
			if a.Values.HasSeriesNumber {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Values.SeriesNumber, b.Values.SeriesNumber)
	})
	s := Study{Tenant: tenantName, SubjectLabel: subjectLabel, SessionLabel: sessionLabel, SessionID: sess.ID}
	if identified || !sess.AsReceived {
		s.UID, s.StudyDate = sess.StudyUID, sess.StudyDate
	}
	list := sess.Instances <= MaxListedInstances && len(scans) <= MaxListedScans && facts != nil
	for _, sc := range scans {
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

// listed returns a scan's instances with their SOP classes, in order of
// SOP Instance UID; none when the scan's facts cannot be read, whatever the
// reason, or when one instance's class is not known, since an instance is
// written only with its class (ImagingStudy.series.instance.sopClass 1..1).
// An error is a failure to read the catalog's own rows.
func listed(ctx context.Context, cat Catalog, facts Facts, sc tenant.CatalogScan) ([]Instance, error) {
	f, err := facts(ctx, sc)
	if err != nil {
		return nil, nil
	}
	path := label.Path{Subject: sc.SubjectLabel, Session: sc.SessionLabel, Scan: sc.Label}
	var out []Instance
	page := master.Page{Limit: master.MaxPageLimit}
	for i := 0; ; i++ {
		if i == maxPages {
			return nil, errors.New("fhir: the list of the scan's instances did not end")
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
