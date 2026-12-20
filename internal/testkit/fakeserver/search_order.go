// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"cmp"
	"slices"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
)

// queryLevel is the level a search request asks for, series when it names
// none, as the server reads it.
func queryLevel(l v1.SearchLevel) query.Level {
	switch l {
	case v1.SearchLevel_SEARCH_LEVEL_STUDY:
		return query.LevelStudy
	case v1.SearchLevel_SEARCH_LEVEL_PATIENT:
		return query.LevelPatient
	case v1.SearchLevel_SEARCH_LEVEL_INSTANCE:
		return query.LevelInstance
	}
	return query.LevelSeries
}

// resolveOrder reads a request's order the way the server does: each field
// as a condition writes it, then checked against the level with the search
// tables' own registry, so the fake refuses what the server refuses (a
// multi-valued field, a field of another level, a fourth field, a field
// named twice) with the same words.
func resolveOrder(req *v1.SearchRequest) ([]query.OrderField, error) {
	var o []query.OrderField
	for i, f := range req.GetOrder() {
		if i > query.MaxOrderFields {
			break
		}
		if f.GetField() == "" {
			return nil, fault.New(fault.Invalid, "order: each entry names a field")
		}
		field, err := query.ParseField(f.GetField())
		if err != nil {
			return nil, fault.New(fault.Invalid, "order: "+strings.TrimPrefix(err.Error(), "query: "))
		}
		o = append(o, query.OrderField{Field: field, Descending: f.GetDescending()})
	}
	if len(o) == 0 {
		return nil, nil
	}
	r, err := search.Registry().ResolveOrder(o, queryLevel(req.GetLevel()))
	if err != nil {
		return nil, fault.New(fault.Invalid, "order: "+strings.TrimPrefix(err.Error(), "query: "))
	}
	return r, nil
}

// orderValue is the value of a field in one row: whether the row holds one,
// and it as text or, for a number, as a number.
type orderValue struct {
	held  bool
	text  string
	num   int64
	isNum bool
}

// compareValues orders two values as the server does: a row without a value
// last in both directions, numbers numerically, text byte by byte.
func compareValues(a, b orderValue, descending bool) int {
	switch {
	case !a.held && !b.held:
		return 0
	case !a.held:
		return 1
	case !b.held:
		return -1
	}
	c := cmp.Compare(a.text, b.text)
	if a.isNum && b.isNum {
		c = cmp.Compare(a.num, b.num)
	}
	if descending {
		return -c
	}
	return c
}

// sortedBy returns rows in the order o gives, rows that tie keeping the
// order a test set them in. A field the fake's rows do not carry holds no
// value in any row, so it leaves the order as set.
func sortedBy[T any](rows []T, o []query.OrderField, value func(T, string) orderValue) []T {
	out := slices.Clone(rows)
	slices.SortStableFunc(out, func(a, b T) int {
		for _, f := range o {
			name := query.FieldString(f.Field)
			if c := compareValues(value(a, name), value(b, name), f.Descending); c != 0 {
				return c
			}
		}
		return 0
	})
	return out
}

// textValue is the value of a text field, held when not empty.
func textValue(s string) orderValue { return orderValue{held: s != "", text: s} }

// patientValue is a patient row's value of a field it carries.
func patientValue(p *v1.Patient, field string) orderValue {
	if field == "patient.label" {
		return textValue(p.GetLabel())
	}
	return orderValue{}
}

// studyValue is a study row's value of a field it carries.
func studyValue(s *v1.Study, field string) orderValue {
	if field == "study.date" {
		return textValue(s.GetStudyDate())
	}
	return orderValue{}
}

// seriesValue is a series row's value of a field it carries.
func seriesValue(s *v1.Series, field string) orderValue {
	switch field {
	case "Modality":
		return textValue(s.GetModality())
	case "SeriesDescription":
		return textValue(s.GetSeriesDescription())
	case "SeriesNumber":
		if s.SeriesNumber == nil {
			return orderValue{}
		}
		return orderValue{held: true, num: int64(s.GetSeriesNumber()), isNum: true}
	}
	return orderValue{}
}

// instanceValue is an instance row's value of a field it carries.
func instanceValue(i *v1.SearchInstance, field string) orderValue {
	switch field {
	case "InstanceNumber":
		if i.InstanceNumber == nil {
			return orderValue{}
		}
		return orderValue{held: true, num: i.GetInstanceNumber(), isNum: true}
	case "SOPClassUID":
		return textValue(i.GetSopClassUid())
	case "SOPInstanceUID":
		return textValue(i.GetSopInstanceUid())
	}
	return orderValue{}
}

// catalogSortable says whether the search tables can sort a search of the
// field's own level by it, as ListSearchAttributes marks it.
func catalogSortable(field, level string) bool {
	f, err := query.ParseField(field)
	if err != nil {
		return false
	}
	_, err = search.Registry().ResolveOrder([]query.OrderField{{Field: f}}, query.Level(level))
	return err == nil
}
