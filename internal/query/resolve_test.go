// SPDX-License-Identifier: Apache-2.0

package query

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// aliasRegistry is a registry with the catalog's UID and date fields, a
// series attribute that a study-level alias names, a series attribute no
// alias names, and the aliases a DICOM keyword or tag gives them.
func aliasRegistry(t *testing.T) *Registry {
	t.Helper()
	r, err := NewRegistry([]Table{
		{Level: LevelPatient, Name: "patient_search", Key: "patient_id"},
		{Level: LevelStudy, Name: "study_search", Key: "study_id", Parents: map[Level]string{LevelPatient: "patient_id"}},
		{Level: LevelSeries, Name: "series_search", Key: "series_id", Parents: map[Level]string{LevelPatient: "patient_id", LevelStudy: "study_id"}},
	}, []Column{
		{Field: "study.study_uid", Level: LevelStudy, Type: TypeText, Exact: "study_uid", Index: IndexExact, UID: true},
		{Field: "series.series_uid", Level: LevelSeries, Type: TypeText, Exact: "series_uid", Index: IndexExact, UID: true},
		{Field: "study.date", Level: LevelStudy, Type: TypeDate, Exact: "study_date", Index: IndexExact, EmptyAbsent: true},
		{Field: "Modality", Level: LevelSeries, Type: TypeText, Exact: "modality", Folded: "modality_folded", Index: IndexExact | IndexFolded},
		{Field: "PatientID", Level: LevelSeries, Type: TypeText, Exact: "patient_id_value", Folded: "patient_id_folded", Index: IndexExact | IndexFolded},
	},
		Alias{Field: "StudyInstanceUID", Target: "study.study_uid"},
		Alias{Field: "StudyDate", Target: "study.date"},
		Alias{Field: "(0020,000E)", Target: "series.series_uid"},
		Alias{Field: "ModalitiesInStudy", Target: "Modality", At: LevelStudy},
	)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestResolveWritesTheRegistryField guards that an alias, by keyword or by
// tag, is resolved to the field it names and prints as that field; that a
// UID is compared exactly whatever the condition's spelling; that Modalities
// in Study at the study level means a series of the modality; that a field
// no alias names (PatientID, the series' attribute) is left as written; and
// that the answer prints and parses back to itself and resolves to itself.
func TestResolveWritesTheRegistryField(t *testing.T) {
	r := aliasRegistry(t)
	for _, c := range []struct {
		cond  string
		level Level
		want  string
	}{
		{`StudyInstanceUID == "1.2.3"`, LevelStudy, `study.study_uid == "1.2.3"`},
		{`(0020,000D) == "1.2.3"`, LevelStudy, `study.study_uid == "1.2.3"`},
		{`StudyInstanceUID = "1.2.3"`, LevelStudy, `study.study_uid == "1.2.3"`},
		{`study.study_uid = "1.2.3"`, LevelStudy, `study.study_uid == "1.2.3"`},
		{`study.study_uid nocase in ("1.2", "1.3")`, LevelStudy, `study.study_uid in ("1.2", "1.3")`},
		{`StudyInstanceUID nocase prefix "2.25."`, LevelStudy, `study.study_uid prefix "2.25."`},
		{`StudyInstanceUID present`, LevelStudy, `study.study_uid present`},
		{`StudyDate between 2024-01-01 and 2024-03-31`, LevelStudy, `study.date between 2024-01-01 and 2024-03-31`},
		{`(0008,0020) >= 2024-01-01`, LevelStudy, `study.date >= 2024-01-01`},
		{`SeriesInstanceUID in ("2.25.1", "2.25.2")`, LevelSeries, `series.series_uid in ("2.25.1", "2.25.2")`},
		{`ModalitiesInStudy == "MR"`, LevelStudy, `has series (Modality == "MR")`},
		{`ModalitiesInStudy = "mr"`, LevelStudy, `has series (Modality = "mr")`},
		{`not ModalitiesInStudy == "MR" and StudyDate present`, LevelStudy, `not has series (Modality == "MR") and study.date present`},
		{`has study (StudyInstanceUID == "1.2" or StudyDate = today)`, LevelSeries, `has study (study.study_uid == "1.2" or study.date = today)`},
		{`has study (ModalitiesInStudy == "CT")`, LevelPatient, `has study (has series (Modality == "CT"))`},
		{`PatientID == "SUBJ-1"`, LevelSeries, `PatientID == "SUBJ-1"`},
	} {
		n := mustParse(t, c.cond)
		before := Print(n)
		got, err := r.Resolve(n, c.level)
		if err != nil {
			t.Errorf("%q at %s: %v", c.cond, c.level, err)
			continue
		}
		if p := Print(got); p != c.want {
			t.Errorf("%q at %s prints %q, want %q", c.cond, c.level, p, c.want)
		}
		if Print(n) != before {
			t.Errorf("%q: Resolve changed the tree it was given: %q", c.cond, Print(n))
		}
		again, err := r.Resolve(got, c.level)
		if err != nil || !reflect.DeepEqual(again, got) {
			t.Errorf("%q: resolving the answer again gave %v, %v", c.cond, again, err)
		}
		if back := mustParse(t, Print(got)); !reflect.DeepEqual(back, got) {
			t.Errorf("%q: the printed answer parses to another tree", c.cond)
		}
		for _, f := range Fields(got) {
			if f == "StudyInstanceUID" || f == "StudyDate" || f == "SeriesInstanceUID" || f == "ModalitiesInStudy" {
				t.Errorf("%q: Fields names the alias %s", c.cond, f)
			}
		}
	}
	if got, err := r.Resolve(nil, LevelSeries); got != nil || err != nil {
		t.Errorf("no condition resolved to %v, %v", got, err)
	}
}

// TestResolveRefusals guards what Resolve refuses, each naming the field as
// written: Modalities in Study at a level other than the study's, and a
// value of a UID field that is not a UID (PS3.5 9.1: at most 64 bytes of
// digit components joined by ".", none empty, none with a leading zero), by
// its place in a list. A prefix may end in "." and a pattern holds its
// wildcards; a UID at the bound and components of a lone 0 are taken.
func TestResolveRefusals(t *testing.T) {
	r := aliasRegistry(t)
	long := "1." + strings.Repeat("2", 62)
	for _, c := range []struct {
		cond  string
		level Level
		want  []string
	}{
		{`ModalitiesInStudy == "MR"`, LevelSeries, []string{"ModalitiesInStudy", "level study", "at level series compare Modality"}},
		{`ModalitiesInStudy == "MR"`, LevelPatient, []string{"ModalitiesInStudy", "at level patient"}},
		{`has series (ModalitiesInStudy == "MR")`, LevelStudy, []string{"ModalitiesInStudy", "at level series"}},
		{`StudyInstanceUID == "1.2 3"`, LevelStudy, []string{"StudyInstanceUID", "the value is not a UID", "PS3.5 9.1"}},
		{`StudyInstanceUID == " 1.2.3"`, LevelStudy, []string{"StudyInstanceUID", "the value is not a UID"}},
		{`study.study_uid == "1.2.a"`, LevelStudy, []string{"study.study_uid", "the value is not a UID"}},
		{`study.study_uid == ""`, LevelStudy, []string{"not empty"}},
		{`study.study_uid == ".1.2"`, LevelStudy, []string{"no empty component"}},
		{`study.study_uid == "1..2"`, LevelStudy, []string{"no empty component"}},
		{`study.study_uid == "1.2."`, LevelStudy, []string{"no empty component"}},
		{`study.study_uid == "1.02"`, LevelStudy, []string{"starts with 0 only when it is 0"}},
		{`study.study_uid == "` + long + `3"`, LevelStudy, []string{"at most 64 bytes"}},
		{`SeriesInstanceUID in ("1.2", "1.2.x")`, LevelSeries, []string{"SeriesInstanceUID", "value 2 is not a UID"}},
		{`(0020,000E) nocase in ("1.2", "1 2")`, LevelSeries, []string{"SeriesInstanceUID", "value 2 is not a UID"}},
		{`series.series_uid prefix "2.25.."`, LevelSeries, []string{"no empty component"}},
		{`series.series_uid like "2.25.*x"`, LevelSeries, []string{"pattern of a UID"}},
	} {
		_, err := r.Resolve(mustParse(t, c.cond), c.level)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%q at %s gave %v, want an error wrapping ErrInvalid", c.cond, c.level, err)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%q at %s: %q does not say %q", c.cond, c.level, err, w)
			}
		}
	}
	for _, cond := range []string{
		`study.study_uid == "` + long + `"`,
		`study.study_uid == "0.1.0.2"`,
		`study.study_uid prefix "2.25."`,
		`study.study_uid prefix "1.2.84"`,
		`study.study_uid like "1.2.*"`,
		`study.study_uid like "1.?.3"`,
	} {
		if _, err := r.Resolve(mustParse(t, cond), LevelStudy); err != nil {
			t.Errorf("%q was refused: %v", cond, err)
		}
	}
}

// TestCompileUIDAndAliases guards the SQL of UID and alias comparisons: "="
// on a UID compiles to its exact column, which has no folded one; an alias
// compiles to the same text and values as the field it names; Modalities in
// Study at the study level to "has series" of the modality; and Compile,
// which also compiles what a Query/Retrieve identifier built, resolves
// aliases without refusing a UID value that is not one (it matches no row).
func TestCompileUIDAndAliases(t *testing.T) {
	r := aliasRegistry(t)
	for _, d := range []Dialect{Postgres, SQLite} {
		c := Compiler{Registry: r, Dialect: d}
		got, err := c.Compile(mustParse(t, `study.study_uid = "1.2.3"`), LevelStudy)
		if err != nil {
			t.Fatalf("= on a UID: %v", err)
		}
		if want := `t0.study_uid = ` + d.Placeholder(1); got.Where != want || !reflect.DeepEqual(got.Args, []any{"1.2.3"}) {
			t.Errorf("= on a UID compiled to %q %v, want %q", got.Where, got.Args, want)
		}
		for alias, field := range map[string]struct {
			cond  string
			level Level
		}{
			`StudyInstanceUID = "1.2.3"`:                  {`study.study_uid == "1.2.3"`, LevelStudy},
			`(0020,000D) in ("1.2", "1.3")`:               {`study.study_uid in ("1.2", "1.3")`, LevelStudy},
			`StudyDate between 2024-01-01 and 2024-03-31`: {`study.date between 2024-01-01 and 2024-03-31`, LevelStudy},
			`SeriesInstanceUID prefix "2.25."`:            {`series.series_uid prefix "2.25."`, LevelSeries},
			`ModalitiesInStudy == "MR"`:                   {`has series (Modality == "MR")`, LevelStudy},
			`has study (StudyInstanceUID == "1.2")`:       {`has study (study.study_uid == "1.2")`, LevelSeries},
		} {
			a, err := c.Compile(mustParse(t, alias), field.level)
			if err != nil {
				t.Errorf("%q: %v", alias, err)
				continue
			}
			f, err := c.Compile(mustParse(t, field.cond), field.level)
			if err != nil {
				t.Fatalf("%q: %v", field.cond, err)
			}
			if !reflect.DeepEqual(a, f) {
				t.Errorf("%q compiled to %q %v, %q to %q %v", alias, a.Where, a.Args, field.cond, f.Where, f.Args)
			}
		}
		if _, err := c.Compile(mustParse(t, `study.study_uid == "not a uid"`), LevelStudy); err != nil {
			t.Errorf("Compile refused a UID value: %v", err)
		}
		if _, err := c.Compile(mustParse(t, `ModalitiesInStudy == "MR"`), LevelSeries); !errors.Is(err, ErrInvalid) {
			t.Errorf("ModalitiesInStudy at the series level compiled: %v", err)
		}
	}
}

// TestNewRegistryAliasRefusals guards the registry's checks of aliases and
// UID columns: an alias is no registered field and given once, names a
// registered target, and is kept only to a level with a table other than
// its target's; a UID column is text with an exact index alone.
func TestNewRegistryAliasRefusals(t *testing.T) {
	tables := []Table{
		{Level: LevelStudy, Name: "study_search", Key: "study_id"},
		{Level: LevelSeries, Name: "series_search", Key: "series_id", Parents: map[Level]string{LevelStudy: "study_id"}},
	}
	cols := []Column{
		{Field: "study.study_uid", Level: LevelStudy, Type: TypeText, Exact: "study_uid", Index: IndexExact, UID: true},
		{Field: "Modality", Level: LevelSeries, Type: TypeText, Exact: "modality", Index: IndexExact},
	}
	if _, err := NewRegistry(tables, cols, Alias{Field: "StudyInstanceUID", Target: "study.study_uid"},
		Alias{Field: "ModalitiesInStudy", Target: "Modality", At: LevelStudy}); err != nil {
		t.Fatalf("good aliases were refused: %v", err)
	}
	for name, a := range map[string][]Alias{
		"a registered field": {{Field: "Modality", Target: "study.study_uid"}},
		"twice":              {{Field: "StudyInstanceUID", Target: "study.study_uid"}, {Field: "(0020,000D)", Target: "study.study_uid"}},
		"unknown target":     {{Field: "StudyInstanceUID", Target: "study.nothing"}},
		"bad field":          {{Field: "NoSuchKeyword", Target: "study.study_uid"}},
		"level with none":    {{Field: "ModalitiesInStudy", Target: "Modality", At: LevelPatient}},
		"target's level":     {{Field: "ModalitiesInStudy", Target: "Modality", At: LevelSeries}},
	} {
		if _, err := NewRegistry(tables, cols, a...); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	for name, c := range map[string]Column{
		"folded":   {Field: "study.study_uid", Level: LevelStudy, Type: TypeText, Exact: "u", Folded: "uf", Index: IndexExact | IndexFolded, UID: true},
		"number":   {Field: "study.study_uid", Level: LevelStudy, Type: TypeNumber, Exact: "u", Index: IndexExact, UID: true},
		"no index": {Field: "study.study_uid", Level: LevelStudy, Type: TypeText, Exact: "u", UID: true},
	} {
		if _, err := NewRegistry(tables, []Column{c}); err == nil {
			t.Errorf("a UID column %s: taken", name)
		}
	}
	// A UID with several values (an extra attribute of VR UI) is held in a
	// values table, each value compared exactly.
	if _, err := NewRegistry(tables, []Column{{Field: "study.study_uid", Level: LevelStudy, Type: TypeText, Exact: "u", Index: IndexExact, Values: "v", UID: true}}); err != nil {
		t.Errorf("a UID column with a values table was refused: %v", err)
	}
}

// TestNewRegistryPickRefusals guards the registry's check of a column that
// picks its rows of a shared values table: it names the table, picks by a
// plain identifier and a number from 1, and writes that pick, and nothing
// of a condition, as the condition PickWhere returns.
func TestNewRegistryPickRefusals(t *testing.T) {
	tables := []Table{{Level: LevelSeries, Name: "series_search", Key: "series_id"}}
	good := Column{Field: "(0018,0010)", Level: LevelSeries, Type: TypeText, Exact: "value", Folded: "folded", Index: IndexExact | IndexFolded,
		Values: "extra", PickColumn: "attr_no", Pick: 3}
	r, err := NewRegistry(tables, []Column{good})
	if err != nil {
		t.Fatalf("a good pick was refused: %v", err)
	}
	c, _ := r.ColumnAt(Field{Path: []Step{{Tag: 0x00180010}}}, LevelSeries)
	if got := c.PickWhere("t0v"); got != "t0v.attr_no = 3 AND " {
		t.Errorf("PickWhere = %q, want the pick of number 3", got)
	}
	if got := (Column{}).PickWhere("t0v"); got != "" {
		t.Errorf("PickWhere of a column with its own values table = %q, want none", got)
	}
	for name, edit := range map[string]func(*Column){
		"no values table": func(c *Column) { c.Values = "" },
		"number zero":     func(c *Column) { c.Pick = 0 },
		"bad identifier":  func(c *Column) { c.PickColumn = "attr no" },
	} {
		c := good
		edit(&c)
		if _, err := NewRegistry(tables, []Column{c}); err == nil {
			t.Errorf("a pick with %s: taken", name)
		}
	}
}
