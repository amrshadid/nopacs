// SPDX-License-Identifier: Apache-2.0

package search

import (
	"reflect"
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/query"
)

// TestAliasesNameOneFieldEverywhere guards the one list of aliases: each is
// in the registry with its target, a Query/Retrieve key of its attribute is
// matched on that same target, and the target's description lists it by
// keyword and by tag; every alias a description lists resolves to the field
// described.
func TestAliasesNameOneFieldEverywhere(t *testing.T) {
	described := map[string]Description{}
	for _, d := range Descriptions() {
		described[d.Field] = d
	}
	for _, a := range aliases {
		f, err := query.ParseField(a.Field)
		if err != nil {
			t.Fatalf("%s: %v", a.Field, err)
		}
		got, ok := Registry().Alias(f)
		if !ok || got.Target != a.Target || got.At != a.At {
			t.Errorf("the registry has %s as %+v, %v; want %+v", a.Field, got, ok, a)
		}
		cf, ok := CFindField(aliasTag(a))
		if !ok || query.FieldString(cf) != a.Target {
			t.Errorf("a C-FIND key of %s is matched on %s, %v; want %s", a.Field, query.FieldString(cf), ok, a.Target)
		}
		if d := described[a.Target]; !slices.Contains(d.Aliases, a.Field) || d.AliasLevel != string(a.At) {
			t.Errorf("%s is described with aliases %v at %q; want %s at %q", a.Target, d.Aliases, d.AliasLevel, a.Field, a.At)
		}
	}
	for _, d := range Descriptions() {
		for _, name := range d.Aliases {
			f, err := query.ParseField(name)
			if err != nil {
				t.Errorf("%s lists the alias %s, which is not a field: %v", d.Field, name, err)
				continue
			}
			if a, ok := Registry().Alias(f); !ok || a.Target != d.Field {
				t.Errorf("%s lists the alias %s, which names %+v, %v", d.Field, name, a, ok)
			}
		}
	}
	want := map[string][]string{
		"study.study_uid":   {"StudyInstanceUID", "(0020,000D)"},
		"series.series_uid": {"SeriesInstanceUID", "(0020,000E)"},
		"study.date":        {"StudyDate", "(0008,0020)"},
		"Modality":          {"ModalitiesInStudy", "(0008,0061)"},
	}
	for field, names := range want {
		if got := described[field].Aliases; !reflect.DeepEqual(got, names) {
			t.Errorf("%s has the aliases %v, want %v", field, got, names)
		}
	}
	if described["Modality"].AliasLevel != "study" {
		t.Errorf("Modality's alias is named at %q, want study", described["Modality"].AliasLevel)
	}
}

// TestPatientIDStaysTheSeriesAttribute guards the one line the condition
// language does not share with a Query/Retrieve identifier: a C-FIND key of
// Patient ID is the patient's label, while a condition naming PatientID
// compares the attribute the series' row holds.
func TestPatientIDStaysTheSeriesAttribute(t *testing.T) {
	if f, ok := CFindField(0x00100020); !ok || query.FieldString(f) != "patient.label" {
		t.Errorf("a C-FIND key of Patient ID is matched on %s, %v", query.FieldString(f), ok)
	}
	f, err := query.ParseField("PatientID")
	if err != nil {
		t.Fatal(err)
	}
	if a, ok := Registry().Alias(f); ok {
		t.Errorf("PatientID is an alias of %s", a.Target)
	}
	n, err := query.Parse(`PatientID == "SUBJ-0042"`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Registry().Resolve(n, query.LevelSeries)
	if err != nil || query.Print(got) != `PatientID == "SUBJ-0042"` {
		t.Errorf("PatientID resolved to %v, %v", got, err)
	}
}

// TestCorpusUIDsCompileAsTheCatalogFields guards a search by the UIDs a real
// file holds: the Study and Series Instance UIDs of the public file
// CT_small.dcm, as pydicom 3.0.2 reads them (pydicom.dcmread(...)
// .StudyInstanceUID and .SeriesInstanceUID), searched by keyword, by tag and
// with "=", print as the catalog's field and compile to the same SQL and
// values as the field written with "==", on both databases.
func TestCorpusUIDsCompileAsTheCatalogFields(t *testing.T) {
	const (
		studyUID  = "1.3.6.1.4.1.5962.1.2.1.20040119072730.12322"
		seriesUID = "1.3.6.1.4.1.5962.1.3.1.1.20040119072730.12322"
	)
	for _, c := range []struct {
		conds []string
		want  string
		level query.Level
	}{
		{[]string{`StudyInstanceUID = "` + studyUID + `"`, `(0020,000D) == "` + studyUID + `"`, `study.study_uid = "` + studyUID + `"`},
			`study.study_uid == "` + studyUID + `"`, query.LevelStudy},
		{[]string{`SeriesInstanceUID = "` + seriesUID + `"`, `(0020,000E) nocase == "` + seriesUID + `"`},
			`series.series_uid == "` + seriesUID + `"`, query.LevelSeries},
	} {
		want, err := query.Parse(c.want)
		if err != nil {
			t.Fatal(err)
		}
		for _, cond := range c.conds {
			n, err := query.Parse(cond)
			if err != nil {
				t.Errorf("%q: %v", cond, err)
				continue
			}
			got, err := Registry().Resolve(n, c.level)
			if err != nil {
				t.Errorf("%q: %v", cond, err)
				continue
			}
			if query.Print(got) != c.want {
				t.Errorf("%q prints %q, want %q", cond, query.Print(got), c.want)
			}
			for _, d := range []query.Dialect{query.Postgres, query.SQLite} {
				comp := query.Compiler{Registry: Registry(), Dialect: d}
				a, err := comp.Compile(got, c.level)
				if err != nil {
					t.Errorf("%q: %v", cond, err)
					continue
				}
				b, err := comp.Compile(want, c.level)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(a, b) {
					t.Errorf("%q compiled to %q %v, %q to %q %v", cond, a.Where, a.Args, c.want, b.Where, b.Args)
				}
			}
		}
	}
}

// TestKeyConditionReadsTheNearestLevel guards the column a key of a C-FIND
// or a QIDO-RS search is matched on once a field is held at two levels
// (a registry made here): a row of a level that holds the field compares
// its own column, with no "has"; one of a level below compares the nearest
// level above through "has" (an instance reads its series' created, never
// its study's); one of a level above reaches the topmost level below that
// holds it.
func TestKeyConditionReadsTheNearestLevel(t *testing.T) {
	r, err := query.NewRegistry([]query.Table{
		{Level: query.LevelStudy, Name: "k_study", Key: "study_id"},
		{Level: query.LevelSeries, Name: "k_series", Key: "series_id", Parents: map[query.Level]string{query.LevelStudy: "study_id"}},
		{Level: query.LevelInstance, Name: "k_instance", Key: "instance_id",
			Parents: map[query.Level]string{query.LevelStudy: "study_id", query.LevelSeries: "series_id"}},
	}, []query.Column{
		{Field: "created", Level: query.LevelStudy, Type: query.TypeNumber, Exact: "created", Index: query.IndexExact},
		{Field: "created", Level: query.LevelSeries, Type: query.TypeNumber, Exact: "created", Index: query.IndexExact},
		{Field: "InstanceNumber", Level: query.LevelInstance, Type: query.TypeNumber, Exact: "instance_number", Index: query.IndexExact},
	})
	if err != nil {
		t.Fatal(err)
	}
	leaf := &query.Leaf{Op: query.OpEqual, Values: []query.Value{{Kind: query.KindNumber, Text: "1"}}}
	for _, w := range []struct {
		field string
		level query.Level
		has   query.Level // "" for none
	}{
		{"created", query.LevelStudy, ""},
		{"created", query.LevelSeries, ""},
		{"created", query.LevelInstance, query.LevelSeries},
		{"InstanceNumber", query.LevelSeries, query.LevelInstance},
	} {
		f, err := query.ParseField(w.field)
		if err != nil {
			t.Fatal(err)
		}
		got := keyCondition(r, w.level, f, leaf)
		h, isHas := got.(*query.Has)
		switch {
		case w.has == "" && isHas:
			t.Errorf("%s at %s reaches %s through has, want its own column", w.field, w.level, h.Level)
		case w.has != "" && (!isHas || h.Level != w.has):
			t.Errorf("%s at %s gives %#v, want has %s", w.field, w.level, got, w.has)
		}
	}
}
