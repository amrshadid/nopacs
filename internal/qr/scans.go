package qr

import (
	"context"
	"time"

	"github.com/amrshadid/go-dicom/matching"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// firstScanPages bounds the pages of scans firstScans reads for one page
// of rows; a row they did not reach is read alone.
const firstScanPages = 3

// firstScans returns one scan of each of a page's rows, with its search
// values, by the row's key (keyOf): the scans whose attribute t is one of
// values, in a few searches of all the rows together. Any scan of a row
// serves, since the attributes read from it are the same in each of its
// files.
func (f *finder) firstScans(ctx context.Context, t uint32, values []string, keyOf func(scanAt) string) (map[string]scanAt, error) {
	vals := make([]query.Value, len(values))
	for i, v := range values {
		vals[i] = query.Value{Kind: query.KindText, Text: v}
	}
	cond, _, ok := search.KeyCondition(query.LevelScan, t, &query.Leaf{Op: query.OpIn, Values: vals})
	if !ok {
		return nil, nil
	}
	sq := tenant.SearchQuery{Level: query.LevelScan, Condition: cond, Hide: f.hide, Now: f.s.cfg.Now(), Fields: scanFields(),
		Page: master.Page{Limit: searchPage}}
	out := map[string]scanAt{}
	for range firstScanPages {
		res, err := f.p.Search(ctx, sq)
		if err != nil {
			return nil, err
		}
		for i, sc := range res.Scans {
			a := scanAt{scan: sc}
			if i < len(res.Values) {
				a.values = res.Values[i]
			}
			if k := keyOf(a); k != "" {
				if _, had := out[k]; !had {
					out[k] = a
				}
			}
		}
		if len(out) >= len(values) || res.Next == "" {
			break
		}
		sq.Page.Cursor = res.Next
	}
	return out, nil
}

// scanOf returns a row's scan and its search values when its answer needs
// one: from firsts by key, or, for a row they did not reach, by sq alone.
func (f *finder) scanOf(ctx context.Context, firsts map[string]scanAt, key string, sq tenant.SearchQuery) (*tenant.CatalogScan, tenant.SearchValues, error) {
	if !f.needScan {
		return nil, nil, nil
	}
	if a, ok := firsts[key]; ok {
		return &a.scan, a.values, nil
	}
	return f.oneScan(ctx, sq)
}

// oneScan returns the first scan sq finds, by id, and its search values:
// what a patient's or a study's answer holds of the attributes each of its
// files keeps the same. No scan is a nil scan.
func (f *finder) oneScan(ctx context.Context, sq tenant.SearchQuery) (*tenant.CatalogScan, tenant.SearchValues, error) {
	sq.Level, sq.Hide, sq.Now, sq.Fields, sq.Page = query.LevelScan, f.hide, f.s.cfg.Now(), scanFields(), master.Page{Limit: 1}
	res, err := f.p.Search(ctx, sq)
	if err != nil || len(res.Scans) == 0 {
		return nil, nil, err
	}
	var v tenant.SearchValues
	if len(res.Values) > 0 {
		v = res.Values[0]
	}
	return &res.Scans[0], v, nil
}

// scanAt is a scan a query names, with its search values.
type scanAt struct {
	scan   tenant.CatalogScan
	values tenant.SearchValues
}

// scansOf returns the scans the unique keys of an identifier name above
// the image level, or at the level of a retrieve: the series, the study's
// series, or the patient's, whichever the keys name. It stops at more than
// max scans, each holding at least one instance, with tooMany, so a request
// that names more than its bound is never paged whole into memory.
func scansOf(ctx context.Context, p tenant.Pipeline, hide bool, keys []matching.Key, now time.Time, max int, tooMany error) ([]scanAt, error) {
	unique := map[uint32]bool{tagPatientID: true, tagStudyInstanceUID: true, tagSeriesInstanceUID: true}
	parts, err := conditionParts(query.LevelScan, keys, func(t uint32) bool { return unique[t] })
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		// The keys name no patient, study or series: an identifier that
		// reaches here was checked to hold one, so none is a mistake, never
		// every scan of the tenant.
		return nil, &Refusal{Status: StatusIdentifierDoesNotMatch, Comment: "the identifier names no patient, study or series"}
	}
	sq := tenant.SearchQuery{Level: query.LevelScan, Condition: andOf(parts), Hide: hide, Now: now, Fields: scanFields(),
		Page: master.Page{Limit: searchPage}}
	var out []scanAt
	for {
		res, err := p.Search(ctx, sq)
		if err != nil {
			return nil, err
		}
		for i, sc := range res.Scans {
			var v tenant.SearchValues
			if i < len(res.Values) {
				v = res.Values[i]
			}
			out = append(out, scanAt{scan: sc, values: v})
		}
		if len(out) > max {
			return nil, tooMany
		}
		if res.Next == "" {
			return out, nil
		}
		sq.Page.Cursor = res.Next
	}
}

// eachInstance calls fn with each instance the catalog holds of a scan, in
// order of SOP Instance UID, page by page.
func eachInstance(ctx context.Context, p tenant.Pipeline, sc tenant.CatalogScan, fn func(tenant.ScanInstance) error) error {
	path := label.Path{Subject: sc.SubjectLabel, Session: sc.SessionLabel, Scan: sc.Label}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		held, next, err := p.ListHeldInstances(ctx, path, page)
		if err != nil {
			return err
		}
		for _, in := range held {
			if err := fn(in); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		page.Cursor = next
	}
}
