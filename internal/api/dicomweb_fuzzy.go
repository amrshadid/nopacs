// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A search with fuzzymatching=true matches each person's name as a C-FIND
// agreed to fuzzy names does (PS3.18 8.3.4.2, PS3.4 C.2.2.2.1.1;
// search.FuzzyName): the search tables narrow the rows by what a matching
// name must begin with, where that is sure, and the DICOM library decides
// each row read. A name of one component narrows nothing, so the rows read
// are bounded as any search's are (webMaxPassed), and a search that meets the
// bound answers what it found with a Warning that it stopped
// (dicomweb.WarnExamined). The rows come in an order that does not change, and
// the bound falls on the same row whatever the offset and the limit, so the
// pages of one search repeat nothing and skip nothing.
//
// Studies and series are read from the one archived last, so that a name too
// short to narrow them finds the recent ones; one archived between two pages
// moves the later ones down by a row, as it does in the catalog's own lists
// of the newest first. Instances are read in the order of their labels, as
// any search of them is.
//
// What a masked key may not see takes no part in it. The studies and series
// archived as received, and the series beside one in its study, are left out
// by the search itself (tenant.SearchQuery.Hide, HideMixed), so they are
// neither read nor counted. An instance archived as received is counted, but
// passed over before its name is read. So neither the results nor the
// Warning depend on a name they hold.

// fuzzyPage is how many studies or series a fuzzy search reads at a time: as
// many as one list of UIDs names, by which their series and the keys no
// index serves are then read. It is the same for every limit, so the bound
// on the series read (fuzzySeriesFactor) falls at the same study for each
// page of one search.
const fuzzyPage = query.MaxListValues

// fuzzySeriesFactor bounds the series whose names a fuzzy search of studies
// reads, as a multiple of the studies it may pass over: a tenant whose
// studies hold very many series is read no further than any other.
const fuzzySeriesFactor = 10

// fuzzyKey reports whether k is a person's name that q matches fuzzily: one
// matched on the instances' own values, or that the search tables hold.
func fuzzyKey(q dicomweb.Query, k dicomweb.Key) bool {
	return q.Fuzzy && k.VR == "PN" && (q.Level == dicomweb.Instance || indexedKey(k))
}

// fuzzyConds returns the keys matched fuzzily among conds.
func fuzzyConds(conds []keyCond) []keyCond {
	var out []keyCond
	for _, c := range conds {
		if c.fuzzy != nil {
			out = append(out, c)
		}
	}
	return out
}

// narrowedByNames returns cond narrowed by what the names matched fuzzily are
// sure to begin with. A condition past the bounds of one is left as it was:
// what it adds only saves reading.
func narrowedByNames(level query.Level, cond query.Node, names []keyCond) query.Node {
	var parts []query.Node
	if cond != nil {
		parts = append(parts, cond)
	}
	for _, c := range names {
		if n, _, ok := c.fuzzy.Condition(level); ok {
			parts = append(parts, n)
		}
	}
	var out query.Node
	switch len(parts) {
	case 0:
		return nil
	case 1:
		out = parts[0]
	default:
		out = &query.And{Children: parts}
	}
	if query.Check(out) != nil {
		return cond
	}
	return out
}

// namesFilled refuses a search of a name whose column is still being filled,
// as the search tables refuse a condition on it: a name that narrows nothing
// is in no condition, and the series not filled yet would pass for series
// without a name.
func (x *webRequest) namesFilled(ctx context.Context, names []keyCond) error {
	if len(names) == 0 {
		return nil
	}
	states, err := x.p.SearchAttributes(ctx)
	if err != nil {
		return err
	}
	for _, s := range states {
		if !s.Ready && slices.ContainsFunc(names, func(c keyCond) bool { return c.key.Keyword == s.Field }) {
			return &dicomweb.Error{Status: http.StatusServiceUnavailable,
				Message: s.Field + " is still being filled for the series already archived; search it when the fill ends"}
		}
	}
	return nil
}

// stoppedShort takes the bound on the rows a search passes over as the end of
// a search of fuzzy names, whose rows found so far are then its answer:
// true, and no error. Any other error, and the bound met by a search without
// such a name, stays the refusal it is.
func stoppedShort(names []keyCond, err error) (bool, error) {
	if len(names) > 0 && errors.Is(err, errTooBroad) {
		return true, nil
	}
	return false, err
}

// namesMatch reports whether every key of names matches the values values
// gives of its attribute.
func namesMatch(names []keyCond, values func(tag.Tag) ([]string, error)) (bool, error) {
	for _, c := range names {
		vs, err := values(c.key.Tag)
		if err != nil {
			return false, err
		}
		if !c.fuzzy.Match(vs) {
			return false, nil
		}
	}
	return true, nil
}

// keywordsOf returns the attributes names match, as the search tables name
// them.
func keywordsOf(names []keyCond) []string {
	out := make([]string, len(names))
	for i, c := range names {
		out[i] = c.key.Keyword
	}
	return out
}

// fuzzyRows are the studies or the series a fuzzy search reads, page by page.
type fuzzyRows struct {
	x *webRequest
	// sq is the search of them; its Condition narrows them.
	sq tenant.SearchQuery
	// uid is the attribute the rows of the level are named by.
	uid tag.Tag
	// unserved is the condition no index serves, matched on the rows of each
	// page alone; nil for none.
	unserved query.Node
}

// fuzzyRowsOf returns the rows of level a search reads for cond, the newest
// first, of one study when studyUID is not empty.
func (x *webRequest) fuzzyRowsOf(level query.Level, uid tag.Tag, cond query.Node, studyUID string, fields []string) *fuzzyRows {
	return &fuzzyRows{x: x, uid: uid, sq: tenant.SearchQuery{Level: level, Condition: cond, StudyUID: studyUID, Fields: fields,
		Hide: originalsFor(x.d) == tenant.OriginalsHidden, HideMixed: true, Newest: true, Now: x.c.now()}}
}

// page reads one page of the rows. A condition no index serves, which a name
// that narrows nothing leaves alone, would be refused or read the whole
// tenant: it is taken out of the search at its first page and matched on
// each page's rows (meets), as a C-FIND does, so its rows are bounded as the
// names' are.
func (f *fuzzyRows) page(ctx context.Context, page master.Page) (tenant.SearchResult, error) {
	f.sq.Page = page
	got, err := f.x.p.Search(ctx, f.sq)
	var ns *query.NotServedError
	if err != nil && errors.As(err, &ns) && f.sq.Condition != nil && f.unserved == nil {
		f.unserved, f.sq.Condition = f.sq.Condition, nil
		got, err = f.x.p.Search(ctx, f.sq)
	}
	return got, err
}

// named returns the condition of the rows of level whose attribute t is one
// of uids, at most query.MaxListValues.
func named(level query.Level, t tag.Tag, uids []string) query.Node {
	vals := make([]query.Value, len(uids))
	for i, u := range uids {
		vals[i] = query.Value{Kind: query.KindText, Text: u}
	}
	n, _, _ := search.KeyCondition(level, uint32(t), &query.Leaf{Op: query.OpIn, Values: vals})
	return n
}

// meets returns which of a page's rows, by their UIDs, meet the condition no
// index serves: nil, and true, when the search itself matched them all.
func (f *fuzzyRows) meets(ctx context.Context, uids []string) (ids map[string]bool, all bool, err error) {
	if f.unserved == nil || len(uids) == 0 {
		return nil, true, nil
	}
	sq := f.sq
	sq.Fields, sq.Page = nil, master.Page{Limit: len(uids)}
	sq.Condition = &query.And{Children: []query.Node{named(sq.Level, f.uid, uids), f.unserved}}
	got, err := f.x.p.Search(ctx, sq)
	if err != nil {
		return nil, false, err
	}
	ids = map[string]bool{}
	for _, s := range got.Studies {
		ids[s.ID] = true
	}
	for _, s := range got.Series {
		ids[s.ID] = true
	}
	return ids, false, nil
}

// fuzzyStudies iterates the studies the search tables answer for cond, the
// newest first, and puts in matched the ids of those of the page read last
// that cond and names match.
func (x *webRequest) fuzzyStudies(cond query.Node, names []keyCond, matched map[string]bool) iterator[tenant.CatalogStudy] {
	examined := 0
	rows := x.fuzzyRowsOf(query.LevelStudy, dicomweb.TagStudyInstanceUID, cond, "", nil)
	return pagesOf(func(ctx context.Context, page master.Page) ([]tenant.CatalogStudy, string, error) {
		got, err := rows.page(ctx, page)
		if err != nil {
			return nil, "", err
		}
		clear(matched)
		uids := make([]string, len(got.Studies))
		for i, s := range got.Studies {
			uids[i] = s.StudyUID
		}
		met, all, err := rows.meets(ctx, uids)
		if err != nil {
			return nil, "", err
		}
		of := got.Studies
		if !all {
			of = slices.DeleteFunc(slices.Clone(of), func(s tenant.CatalogStudy) bool { return !met[s.ID] })
		}
		return got.Studies, got.Next, x.matchStudies(ctx, of, names, matched, &examined)
	}, fuzzyPage)
}

// matchStudies puts in matched the ids of the studies names match: a study
// matches a name one of its series holds, as it does a name that is not
// fuzzy. The series are read for all the studies together, and counted in
// examined; past the bound on them it is errTooBroad.
func (x *webRequest) matchStudies(ctx context.Context, studies []tenant.CatalogStudy, names []keyCond, matched map[string]bool, examined *int) error {
	if len(studies) == 0 {
		return nil
	}
	uids := make([]string, len(studies))
	for i, s := range studies {
		uids[i] = s.StudyUID
	}
	sq := tenant.SearchQuery{Level: query.LevelSeries, Condition: named(query.LevelSeries, dicomweb.TagStudyInstanceUID, uids), Fields: keywordsOf(names), Page: master.Page{Limit: master.MaxPageLimit},
		Hide: originalsFor(x.d) == tenant.OriginalsHidden, Now: x.c.now()}
	// left are the names each study still has to hold.
	left := make(map[string][]keyCond, len(studies))
	for _, s := range studies {
		left[s.ID] = names
	}
	for {
		got, err := x.p.Search(ctx, sq)
		if err != nil {
			return err
		}
		if *examined += len(got.Series); *examined > fuzzySeriesFactor*x.c.passedBound() {
			return errTooBroad
		}
		for i, s := range got.Series {
			if matched[s.StudyID] {
				continue
			}
			still := slices.DeleteFunc(slices.Clone(left[s.StudyID]), func(c keyCond) bool { return c.fuzzy.Match(got.Values[i][c.key.Keyword]) })
			left[s.StudyID] = still
			if len(still) == 0 {
				matched[s.StudyID] = true
			}
		}
		if got.Next == "" || len(matched) == len(studies) {
			return nil
		}
		sq.Page.Cursor = got.Next
	}
}

// fuzzySeries iterates the series the search tables answer for cond, the
// newest first, and puts in matched the ids of those of the page read last
// that cond and names match.
func (x *webRequest) fuzzySeries(cond query.Node, studyUID string, names []keyCond, matched map[string]bool) iterator[tenant.CatalogSeries] {
	rows := x.fuzzyRowsOf(query.LevelSeries, dicomweb.TagSeriesInstanceUID, cond, studyUID, keywordsOf(names))
	return pagesOf(func(ctx context.Context, page master.Page) ([]tenant.CatalogSeries, string, error) {
		got, err := rows.page(ctx, page)
		if err != nil {
			return nil, "", err
		}
		clear(matched)
		uids := make([]string, len(got.Series))
		for i, s := range got.Series {
			uids[i] = s.SeriesUID
		}
		met, all, err := rows.meets(ctx, uids)
		if err != nil {
			return nil, "", err
		}
		for i, s := range got.Series {
			if !all && !met[s.ID] {
				continue
			}
			ok, err := namesMatch(names, func(t tag.Tag) ([]string, error) { return got.Values[i][t.GetKeyword()], nil })
			if err != nil {
				return nil, "", err
			}
			if ok {
				matched[s.ID] = true
			}
		}
		return got.Series, got.Next, nil
	}, fuzzyPage)
}
