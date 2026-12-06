// SPDX-License-Identifier: Apache-2.0

package search

import (
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/query"
)

// aliases are the DICOM attributes that name the value a catalog field or
// another attribute holds: a condition may name either (query.Alias), and a
// Query/Retrieve identifier's key of the attribute is matched on the same
// field (cfindFields), so one name reads one column in the condition
// language, a C-FIND and a QIDO-RS search alike. Modalities in Study is the
// modalities of a study's series (PS3.4 C.6.2.1.2; PS3.18 10.6.1): a study
// matches when it holds a series of the modality, so a condition names it
// only at the study level.
var aliases = []query.Alias{
	{Field: "StudyInstanceUID", Target: "study.study_uid"},
	{Field: "StudyDate", Target: "study.date"},
	{Field: "SeriesInstanceUID", Target: "series.series_uid"},
	{Field: "ModalitiesInStudy", Target: "Modality", At: query.LevelStudy},
}

// The search fields a Query/Retrieve identifier's keys are matched on
// (PS3.4 C.6.1.1, C.6.2.1): the unique keys and the catalog's own fields
// by the catalog (each alias's target), every other key by the search
// attribute of its keyword. Patient ID is the patient's label, as a QIDO-RS
// search answers it, so the two services agree on what a patient is; on an
// archive that de-identifies, it is the identifier the archive gave, and a
// query by an original Patient ID matches nothing. The condition language
// does not take that line: there PatientID is the attribute the series' row
// holds.
var cfindFields = func() map[uint32]string {
	m := map[uint32]string{0x00100020: "patient.label"} // Patient ID
	for _, a := range aliases {
		m[aliasTag(a)] = a.Target
	}
	return m
}()

// aliasTag returns the tag of an alias's attribute.
func aliasTag(a query.Alias) uint32 {
	f, err := query.ParseField(a.Field)
	if err != nil || len(f.Path) != 1 {
		// The aliases are constants of this package; one the grammar does
		// not read as one attribute is a mistake caught by its test.
		panic("search: the alias " + a.Field + " is not one attribute")
	}
	return f.Path[0].Tag
}

// CFindField returns the search field that matches the key t of a
// Query/Retrieve identifier, and false for a key no search field matches,
// which a C-FIND then leaves unmatched (an optional key, PS3.4 C.2.2.1.2).
func CFindField(t uint32) (query.Field, bool) {
	name, ok := cfindFields[t]
	if !ok {
		kw := tag.Tag(t).GetKeyword()
		if kw == "" || !Known(kw) {
			return query.Field{}, false
		}
		name = kw
	}
	f, err := query.ParseField(name)
	if err != nil {
		return query.Field{}, false
	}
	if len(Registry().Levels(f)) == 0 {
		return query.Field{}, false
	}
	return f, true
}

// KeyCondition moves n, the condition of one key built over the attribute t
// itself (query.FromCFind, query.FromQIDO), onto the search field that
// matches t (CFindField), reached from a row of level through "has" when
// the field is held at another level; field is the field's name. It
// returns false for an attribute no search field matches. A C-FIND and a
// QIDO-RS search both map their keys here, so one key reads the same
// column, by the same comparison, in both services. A field held at the
// level searched is matched on that level's own column, as a condition
// written there is; else on the nearest level above that holds it, the
// row's parent; else on the topmost that holds it (query.ColumnNear).
func KeyCondition(level query.Level, t uint32, n query.Node) (cond query.Node, field string, ok bool) {
	f, ok := CFindField(t)
	if !ok {
		return nil, "", false
	}
	return keyCondition(Registry(), level, f, n), query.FieldString(f), true
}

// keyCondition is KeyCondition's move of n onto the field f, a field r
// holds, for a row of level.
func keyCondition(r *query.Registry, level query.Level, f query.Field, n query.Node) query.Node {
	col, _ := r.ColumnNear(f, level)
	cond := onField(n, f, col.Index&query.IndexExact == 0)
	if col.Level != level {
		cond = &query.Has{Level: col.Level, Child: cond}
	}
	return cond
}

// onField returns n with each leaf comparing f. With folded, the column has
// no index of its exact value (a patient's label, unique by its folded
// form), so each exact leaf is joined with the same leaf on the folded
// value, which the index serves; the exact one keeps the answer exact.
func onField(n query.Node, f query.Field, folded bool) query.Node {
	switch v := n.(type) {
	case *query.Leaf:
		l := *v
		l.Field = f
		if folded && !l.Fold && l.Op != query.OpAbsent && l.Op != query.OpPresent {
			fl := l
			fl.Fold = true
			return &query.And{Children: []query.Node{&fl, &l}}
		}
		return &l
	case *query.Or:
		children := make([]query.Node, len(v.Children))
		for i, c := range v.Children {
			children[i] = onField(c, f, folded)
		}
		return &query.Or{Children: children}
	}
	return n
}

// PatientAttributes are the search attributes of a patient (PS3.4
// C.6.1.1.2), the same in each of its files, which a patient's answer
// takes from one of its series and a search of patients matches.
func PatientAttributes() []string { return []string{"PatientName", "PatientSex"} }

// StudyAttributes are the search attributes a study is matched on and
// answers beside the catalog's own fields: the patient's and the study's
// (PS3.4 C.6.2.1.2; PS3.18 Table 10.6.1-5), the same in each of its files.
func StudyAttributes() []string {
	return []string{"PatientName", "PatientSex", "PatientAge", "StudyDescription", "StudyTime", "AccessionNumber", "StudyID"}
}

// QueryRetrieveFields returns the search fields the Required keys of a
// C-FIND are matched on (PS3.4 Tables C.6-1, C.6-2, C.6-5): Patient's Name
// and Patient ID; Study Date, Study Time, Accession Number, Study ID and
// Study Instance UID; Modality, Series Number and Series Instance UID. A
// receiver may answer Query/Retrieve only while each is searchable, since
// a required key must be matched. The image level's keys are read from
// the catalog and the series' metadata file.
func QueryRetrieveFields() []string {
	return []string{"PatientName", "patient.label", "study.date", "StudyTime", "AccessionNumber", "StudyID", "study.study_uid",
		"Modality", "SeriesNumber", "series.series_uid"}
}
