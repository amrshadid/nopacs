// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"

	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A search of studies is served by the catalog's lists when it names only
// the keys the catalog holds of a study (studyKeys), each matched on the
// row read; and by the search tables, at the study level, when it names
// one of the patient's or the study's attributes they index
// (search.StudyAttributes): every key then goes to the tables, mapped onto
// the same column a C-FIND's key of that attribute is (search.KeyCondition),
// so the two services answer one identifier with the same studies.

// studyIndexedKey reports whether the search tables match the attribute t
// for a search of studies.
func studyIndexedKey(t tag.Tag) bool {
	if !slices.Contains(search.StudyAttributes(), t.GetKeyword()) {
		return false
	}
	_, ok := search.CFindField(uint32(t))
	return ok
}

// studySearchOf returns the condition the search tables match a search of
// studies by, and false when the catalog's lists serve it: no key it names
// is one only the tables hold.
func studySearchOf(conds []keyCond) (query.Node, bool) {
	used := false
	var parts []query.Node
	for _, c := range conds {
		used = used || studyIndexedKey(c.key.Tag) || instanceKey(c.key) || seriesHeldKey(c.key)
		if c.node == nil {
			continue
		}
		if instanceKey(c.key) {
			parts = append(parts, &query.Has{Level: query.LevelInstance, Child: c.node})
			continue
		}
		if seriesHeldKey(c.key) {
			parts = append(parts, &query.Has{Level: query.LevelSeries, Child: c.node})
			continue
		}
		n, _, ok := search.KeyCondition(query.LevelStudy, uint32(c.key.Tag), c.node)
		if !ok {
			return nil, false
		}
		parts = append(parts, n)
	}
	switch {
	case !used:
		return nil, false
	case len(parts) == 1:
		return parts[0], true
	case len(parts) == 0:
		return nil, true
	}
	return &query.And{Children: parts}, true
}

// studyValues returns what a study's row of the catalog holds of an
// attribute a search of studies matches from the catalog.
func studyValues(s tenant.CatalogStudy) func(tag.Tag) ([]string, error) {
	return func(t tag.Tag) ([]string, error) {
		switch t {
		case dicomweb.TagStudyInstanceUID:
			return []string{s.StudyUID}, nil
		case dicomweb.TagPatientID:
			return []string{s.PatientLabel}, nil
		case dicomweb.TagStudyDate:
			return []string{s.StudyDate}, nil
		case dicomweb.TagModalitiesInStudy:
			return s.Modalities, nil
		}
		return nil, nil
	}
}

// dateBounds returns the study dates of a StudyDate key as the catalog's
// range takes them, and false when the key names no date that exists, so
// it matches nothing.
func dateBounds(k dicomweb.Key) (string, string, bool) {
	low, high := k.Value, k.Value
	if k.Match == dicomweb.MatchRange {
		low, high = k.Low, k.High
	}
	for _, d := range []string{low, high} {
		if d != "" && !tenant.ValidStudyDate(d) {
			return "", "", false
		}
	}
	if low != "" && high != "" && high < low {
		return "", "", false
	}
	return low, high, true
}

// studiesFromCatalog iterates the studies the catalog's lists hold for a
// search of studies: of one or more Study Instance UIDs, of a patient, in a
// range of study dates, with a series of a modality, or all of them newest
// first. Each key is matched again on every row read, so a list that
// serves one key only narrows what the others match.
func (x *webRequest) studiesFromCatalog(ctx context.Context, q dicomweb.Query) (iterator[tenant.CatalogStudy], error) {
	studyKey, byStudy := q.Key(dicomweb.TagStudyInstanceUID)
	patient, byPatient := q.Key(dicomweb.TagPatientID)
	date, byDate := q.Key(dicomweb.TagStudyDate)
	modality, byModality := q.Key(dicomweb.TagModalitiesInStudy)
	switch {
	case byStudy:
		var rows []tenant.CatalogStudy
		for _, u := range uidsOf(studyKey) {
			s, err := x.study(ctx, u)
			if k := fault.KindOf(err); k == fault.NotFound || k == fault.Invalid {
				// A UID the tenant does not hold matches nothing, and so does
				// text that is no UID at all, as a C-FIND's key of it does:
				// single value matching compares, it does not validate
				// (PS3.4 C.2.2.2.1).
				continue
			}
			if err != nil {
				return nil, err
			}
			rows = append(rows, s)
		}
		return &rowsOf[tenant.CatalogStudy]{rows: rows}, nil
	case byPatient && patient.Match == dicomweb.MatchSingle:
		if tenant.ValidateLabel("patient", patient.Value) != nil {
			return none[tenant.CatalogStudy]{}, nil
		}
		f := tenant.StudyFilter{PatientLabel: patient.Value, Order: tenant.OrderLabel}
		if byDate {
			low, high, ok := dateBounds(date)
			if !ok {
				return none[tenant.CatalogStudy]{}, nil
			}
			f = tenant.StudyFilter{PatientLabel: patient.Value, StudyDateStart: low, StudyDateEnd: high, Order: tenant.OrderStudyDate}
		}
		return x.studies(f, pageSize(q)), nil
	case byDate:
		low, high, ok := dateBounds(date)
		if !ok {
			return none[tenant.CatalogStudy]{}, nil
		}
		return x.studies(tenant.StudyFilter{StudyDateStart: low, StudyDateEnd: high, Order: tenant.OrderStudyDate}, pageSize(q)), nil
	case byModality && modality.Match == dicomweb.MatchSingle:
		if tenant.ValidateModality(modality.Value) != nil {
			return none[tenant.CatalogStudy]{}, nil
		}
		return x.studies(tenant.StudyFilter{Modality: modality.Value}, pageSize(q)), nil
	}
	return x.studies(tenant.StudyFilter{}, pageSize(q)), nil
}

// searchStudies answers a search of studies, from the catalog's lists or
// from the search tables (studySearchOf).
func (x *webRequest) searchStudies(ctx context.Context, q dicomweb.Query, ls *lines) (searchAnswer, error) {
	conds, perr := keyConditions(q)
	if perr != nil {
		return searchAnswer{}, perr
	}
	cond, viaSearch := studySearchOf(conds)
	names, matched := fuzzyConds(conds), map[string]bool{}
	if err := x.namesFilled(ctx, names); err != nil {
		return searchAnswer{}, err
	}
	var it iterator[tenant.CatalogStudy]
	switch {
	case len(names) > 0:
		// A name is a key only the search tables hold of a study.
		it = x.fuzzyStudies(narrowedByNames(query.LevelStudy, cond, names), names, matched)
	case viaSearch:
		it = x.searchedStudies(cond, pageSize(q))
	default:
		var err error
		if it, err = x.studiesFromCatalog(ctx, q); err != nil {
			return searchAnswer{}, err
		}
	}
	keep := func(s tenant.CatalogStudy) (bool, error) {
		if !x.opensRow(s.ID) {
			return false, nil
		}
		if x.d.Masked() && s.AsReceived {
			// A study that holds an instance archived as received is left out of
			// a masked key's search: its values are the sender's, whichever
			// instance the answer is filled from. The list is already cut in the
			// query (tenant.OriginalsOmitted, or the search tables' Hide); this
			// holds for any path that is not.
			return false, nil
		}
		if viaSearch {
			// Every key was matched by the search tables, and the names
			// matched fuzzily as the page was read.
			return len(names) == 0 || matched[s.ID], nil
		}
		return rowMatches(conds, nil, studyValues(s))
	}
	rows, more, err := walk(ctx, it, keep, q.Offset, q.Limit, x.c.passedBound())
	short, err := stoppedShort(names, err)
	if err != nil && viaSearch {
		// No index serves what was asked (a 400 that says what to ask
		// instead), or a column is still being filled (a 503 that ends by
		// itself): no other path matches the attribute.
		if perr, ok := searchRefusal(err); ok {
			return searchAnswer{}, perr
		}
	}
	if err != nil {
		return searchAnswer{}, err
	}
	want := q.Returned()
	return searchAnswer{n: len(rows), more: more, short: short, each: func(ctx context.Context, yield func(*dicomweb.Result) error) error {
		for _, s := range rows {
			r := dicomweb.NewResult()
			x.studyAttributes(r, s, want)
			if err := x.fillStudy(ctx, r, s, want, ls); err != nil {
				return err
			}
			if err := yield(r); err != nil {
				return err
			}
		}
		return nil
	}}, nil
}

// studies iterates a list of studies.
func (x *webRequest) studies(f tenant.StudyFilter, size int) iterator[tenant.CatalogStudy] {
	return pagesOf(func(ctx context.Context, page master.Page) ([]tenant.CatalogStudy, string, error) {
		f.Originals = omittedFor(x.d)
		got, err := x.p.ListStudies(ctx, f, page)
		return got.Items, got.Next, err
	}, size)
}

// searchedStudies iterates the studies the search tables answer for
// cond, in order of their ids. A key that may not learn original values is
// never answered a study that holds a series archived as received.
func (x *webRequest) searchedStudies(cond query.Node, size int) iterator[tenant.CatalogStudy] {
	return pagesOf(func(ctx context.Context, page master.Page) ([]tenant.CatalogStudy, string, error) {
		got, err := x.p.Search(ctx, tenant.SearchQuery{Level: query.LevelStudy, Condition: cond, Page: page,
			Hide: originalsFor(x.d) == tenant.OriginalsHidden, Now: x.c.now()})
		return got.Studies, got.Next, err
	}, size)
}
