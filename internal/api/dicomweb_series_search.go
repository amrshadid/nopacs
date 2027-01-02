// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A search of series names, besides the study its path gives, keys the
// search tables index (internal/search): each is matched by the same
// condition tree and the same index the search service uses, which a
// series' one row holds, so a page costs the same at ten thousand series as
// at ten million and no metadata file is read to find the series. A series'
// row is read from its file with the lowest SOP Instance UID; a value that
// varies inside a series is matched per file at the instance level, which
// still reads the metadata files.

// catalogSeriesKeys are the keys a search of series always matched from the
// catalog's own values, which the search tables also hold.
var catalogSeriesKeys = []tag.Tag{dicomweb.TagModality, dicomweb.TagSeriesDescription, dicomweb.TagSeriesNumber}

// indexedKey reports whether the search tables hold the attribute k names
// for a series.
func indexedKey(k dicomweb.Key) bool {
	f, err := query.ParseField(k.Keyword)
	if err != nil {
		return false
	}
	col, ok := search.Registry().ColumnNear(f, query.LevelSeries)
	return ok && col.Level == query.LevelSeries
}

// instanceKey reports whether the search tables hold the attribute k names
// for an instance only: its SOP Class UID, its Instance Number, its SOP
// Instance UID. A search of series or of studies that names one matches the
// series or the study that holds an instance with the value, through the
// instance rows ("has instance"), which an instance's row holds whatever
// the length of its header. PS3.18 10.6.1.2.1 allows the composite
// instance attributes as keys of the instance resources only; matching them
// above is optional, and served.
func instanceKey(k dicomweb.Key) bool {
	f, err := query.ParseField(k.Keyword)
	if err != nil {
		return false
	}
	reg := search.Registry()
	// The SOP Instance UID is the catalog's own field of an instance,
	// reached by its keyword through an alias.
	if a, ok := reg.Alias(f); ok {
		if f, err = query.ParseField(a.Target); err != nil {
			return false
		}
	}
	col, ok := reg.ColumnNear(f, query.LevelSeries)
	return ok && col.Level == query.LevelInstance
}

// seriesHeldKey reports whether the search tables hold the attribute k
// names at the series level and no higher: a search of studies that names
// one (an Image Type) matches the study that holds a series with the
// value, as a search of series matches it on the series' own row. A key a
// search of studies matches as the patient's or the study's own (studyKeys,
// studyIndexedKey) is not one: Patient ID is held on a series' row as the
// file gave it, while a study is matched by its patient's label, as a
// C-FIND's study-level key is (PS3.4 C.6.2.1), so a study found through
// its series' rows would answer another set of studies.
func seriesHeldKey(k dicomweb.Key) bool {
	if slices.Contains(studyKeys, k.Tag) || studyIndexedKey(k.Tag) {
		return false
	}
	f, err := query.ParseField(k.Keyword)
	if err != nil {
		return false
	}
	col, ok := search.Registry().ColumnNear(f, query.LevelStudy)
	return ok && col.Level == query.LevelSeries
}

// seriesSearch is the part of a search of series the search tables serve.
type seriesSearch struct {
	// cond is the condition of the keys the tables index, nil for none.
	cond query.Node
	// used says the request is served by the search tables.
	used bool
	// extended says it names an attribute beyond the three the catalog also
	// holds, which no other path matches.
	extended bool
}

// seriesSearchOf returns how a search of series is served by the search
// tables: they serve a request that names at least one key they index, and
// no key outside them and the study and series UIDs (checkKeys refuses
// those). A request that names a Series Instance UID and only the catalog's
// own keys is served by the UID's lookup, as it always was. The condition
// is the keys' own (keyConditions), on the attributes the tables index.
func seriesSearchOf(q dicomweb.Query, conds []keyCond) seriesSearch {
	var out seriesSearch
	var parts []query.Node
	names := len(fuzzyConds(conds)) > 0
	for _, c := range conds {
		k := c.key
		switch {
		case k.Tag == dicomweb.TagSeriesInstanceUID && names:
			// A fuzzy name may narrow nothing: the series named are then the
			// rows read, not every series of the tenant.
			if n, _, ok := search.KeyCondition(query.LevelSeries, uint32(k.Tag), c.node); ok {
				parts = append(parts, n)
			}
			continue
		case k.Tag == dicomweb.TagStudyInstanceUID, k.Tag == dicomweb.TagSeriesInstanceUID:
			continue
		case instanceKey(k):
			// An instance's attribute: the series that holds an instance
			// with the value.
			if c.node != nil {
				parts = append(parts, &query.Has{Level: query.LevelInstance, Child: c.node})
			}
			out.extended = true
			continue
		case !indexedKey(k):
			return seriesSearch{}
		}
		if c.node != nil {
			parts = append(parts, c.node)
		}
		out.extended = out.extended || !slices.Contains(catalogSeriesKeys, k.Tag)
	}
	if len(parts) == 0 {
		// A fuzzy name is in no condition, and only the tables match it.
		return seriesSearch{used: names, extended: names}
	}
	if _, byUID := q.Key(dicomweb.TagSeriesInstanceUID); byUID && !out.extended {
		return seriesSearch{}
	}
	out.cond, out.used = parts[0], true
	if len(parts) > 1 {
		out.cond = &query.And{Children: parts}
	}
	return out
}

// seriesValues returns what a series' row of the catalog holds of an
// attribute a search of series matches from the catalog.
func seriesValues(s tenant.CatalogSeries) func(tag.Tag) ([]string, error) {
	return func(t tag.Tag) ([]string, error) {
		switch t {
		case dicomweb.TagSeriesInstanceUID:
			return []string{s.SeriesUID}, nil
		case dicomweb.TagModality:
			return []string{s.Values.Modality}, nil
		case dicomweb.TagSeriesDescription:
			return []string{s.Values.SeriesDescription}, nil
		case dicomweb.TagSeriesNumber:
			if s.Values.HasSeriesNumber {
				return []string{strconv.Itoa(int(s.Values.SeriesNumber))}, nil
			}
		}
		return nil, nil
	}
}

// searchedSeries iterates the series the search tables answer for cond, in
// order of their ids, of one study when studyUID is not empty. A key that
// may not learn original values is never answered a series archived as
// received, nor one beside it in its study, whose number would otherwise
// tell of its values by the bound on the rows passed over.
func (x *webRequest) searchedSeries(cond query.Node, studyUID string, size int) iterator[tenant.CatalogSeries] {
	return pagesOf(func(ctx context.Context, page master.Page) ([]tenant.CatalogSeries, string, error) {
		got, err := x.p.Search(ctx, tenant.SearchQuery{Level: query.LevelSeries, Condition: cond, StudyUID: studyUID, Page: page,
			Hide: originalsFor(x.d) == tenant.OriginalsHidden, HideMixed: true, Now: x.c.now()})
		return got.Series, got.Next, err
	}, size)
}

// searchRefusal returns the 400 of a condition the search tables refuse for
// an attribute no other path matches, and false for any other error: an
// attribute still being filled is the search's own precondition failure.
func searchRefusal(err error) (*dicomweb.Error, bool) {
	switch fault.KindOf(err) {
	case fault.Invalid:
		return &dicomweb.Error{Status: http.StatusBadRequest, Message: fault.Message(err)}, true
	case fault.Precondition:
		// A column still being filled: the request is right and meets a
		// state that ends by itself, so it is retried, not changed.
		return &dicomweb.Error{Status: http.StatusServiceUnavailable, Message: fault.Message(err)}, true
	}
	return nil, false
}

// searchKeysNote ends the message of a key a level does not match: at the
// series level, every attribute the search tables index is matched too; at
// the study level, the patient's and the study's.
func searchKeysNote(l dicomweb.Level) string {
	switch l {
	case dicomweb.Series:
		return " and the attributes the search tables index (SearchService.ListSearchAttributes)"
	case dicomweb.Study:
		var names []string
		for _, kw := range search.StudyAttributes() {
			if t := tag.GlobalDictionary().GetByKeyword(kw); t != 0 && studyIndexedKey(t) {
				names = append(names, kw)
			}
		}
		if len(names) > 0 {
			return ", and " + strings.Join(names, ", ") + " as the search tables index them"
		}
	}
	return ""
}
