// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"slices"
	"time"

	"github.com/amrshadid/go-dicom/matching"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// firstSeriesPages bounds the pages of series firstSeries reads for one list
// of a page's rows; a row they did not reach is read alone.
const firstSeriesPages = 3

// firstSeries returns one series of each of a page's rows, with its search
// values, by the row's key (keyOf): the series whose attribute t is one of
// values, in a few searches of all the rows together. Any series of a row
// serves, since the attributes read from it are the same in each of its
// files. A page holds more rows than one list of a condition holds values
// (query.MaxListValues), so the rows are searched for a list at a time.
func (f *finder) firstSeries(ctx context.Context, t uint32, values []string, keyOf func(seriesAt) string) (map[string]seriesAt, error) {
	out := map[string]seriesAt{}
	for list := range slices.Chunk(values, query.MaxListValues) {
		if err := f.firstSeriesOf(ctx, t, list, keyOf, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// firstSeriesOf is firstSeries for the rows of one list, added to out.
func (f *finder) firstSeriesOf(ctx context.Context, t uint32, values []string, keyOf func(seriesAt) string, out map[string]seriesAt) error {
	vals := make([]query.Value, len(values))
	for i, v := range values {
		vals[i] = query.Value{Kind: query.KindText, Text: v}
	}
	cond, _, ok := search.KeyCondition(query.LevelSeries, t, &query.Leaf{Op: query.OpIn, Values: vals})
	if !ok {
		return nil
	}
	sq := tenant.SearchQuery{Level: query.LevelSeries, Condition: cond, Hide: f.hide, Now: f.s.cfg.Now(), Fields: seriesFields(),
		Page: master.Page{Limit: searchPage}}
	before := len(out)
	for range firstSeriesPages {
		res, err := f.p.Search(ctx, sq)
		if err != nil {
			return err
		}
		for i, sc := range res.Series {
			a := seriesAt{series: sc}
			if i < len(res.Values) {
				a.values = res.Values[i]
			}
			if k := keyOf(a); k != "" {
				if _, had := out[k]; !had {
					out[k] = a
				}
			}
		}
		if len(out)-before >= len(values) || res.Next == "" {
			break
		}
		sq.Page.Cursor = res.Next
	}
	return nil
}

// seriesOf returns a row's series and its search values when its answer needs
// one: from firsts by key, or, for a row they did not reach, by sq alone.
func (f *finder) seriesOf(ctx context.Context, firsts map[string]seriesAt, key string, sq tenant.SearchQuery) (*tenant.CatalogSeries, tenant.SearchValues, error) {
	if !f.needSeries {
		return nil, nil, nil
	}
	if a, ok := firsts[key]; ok {
		return &a.series, a.values, nil
	}
	return f.oneSeries(ctx, sq)
}

// oneSeries returns the first series sq finds, by id, and its search values:
// what a patient's or a study's answer holds of the attributes each of its
// files keeps the same. No series is a nil series.
func (f *finder) oneSeries(ctx context.Context, sq tenant.SearchQuery) (*tenant.CatalogSeries, tenant.SearchValues, error) {
	sq.Level, sq.Hide, sq.Now, sq.Fields, sq.Page = query.LevelSeries, f.hide, f.s.cfg.Now(), seriesFields(), master.Page{Limit: 1}
	res, err := f.p.Search(ctx, sq)
	if err != nil || len(res.Series) == 0 {
		return nil, nil, err
	}
	var v tenant.SearchValues
	if len(res.Values) > 0 {
		v = res.Values[0]
	}
	return &res.Series[0], v, nil
}

// seriesAt is a series a query names, with its search values.
type seriesAt struct {
	series tenant.CatalogSeries
	values tenant.SearchValues
}

// seriesOf returns the series the unique keys of an identifier name above
// the image level, or at the level of a retrieve: the series, the study's
// series, or the patient's, whichever the keys name. It stops at more than
// max series, each holding at least one instance, with tooMany, so a request
// that names more than its bound is never paged whole into memory.
func seriesOf(ctx context.Context, p tenant.Pipeline, hide bool, keys []matching.Key, now time.Time, max int, tooMany error) ([]seriesAt, error) {
	unique := map[uint32]bool{tagPatientID: true, tagStudyInstanceUID: true, tagSeriesInstanceUID: true}
	parts, err := conditionParts(query.LevelSeries, keys, func(t uint32) bool { return unique[t] })
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		// The keys name no patient, study or series: an identifier that
		// reaches here was checked to hold one, so none is a mistake, never
		// every series of the tenant.
		return nil, &Refusal{Status: StatusIdentifierDoesNotMatch, Comment: "the identifier names no patient, study or series"}
	}
	if parts, err = boundParts(parts); err != nil {
		return nil, err
	}
	sq := tenant.SearchQuery{Level: query.LevelSeries, Condition: andOf(parts), Hide: hide, Now: now, Fields: seriesFields(),
		Page: master.Page{Limit: searchPage}}
	var out []seriesAt
	for {
		res, err := p.Search(ctx, sq)
		if err != nil {
			return nil, err
		}
		for i, sc := range res.Series {
			var v tenant.SearchValues
			if i < len(res.Values) {
				v = res.Values[i]
			}
			out = append(out, seriesAt{series: sc, values: v})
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

// eachInstance calls fn with each instance the catalog holds of a series, in
// order of SOP Instance UID, page by page.
func eachInstance(ctx context.Context, p tenant.Pipeline, sc tenant.CatalogSeries, fn func(tenant.SeriesInstance) error) error {
	path := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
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
