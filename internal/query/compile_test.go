// SPDX-License-Identifier: Apache-2.0

package query

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// testRegistry is a registry of the shape a search table takes: a table
// per level, text with an exact and a folded column, numbers, dates,
// times, a trigram index on two text fields, a private attribute and a
// field with no index.
func testRegistry(t *testing.T) *Registry {
	t.Helper()
	return registryThrough(t, nil)
}

// linkedRegistry is testRegistry with the series' table reaching its study
// and its patient through a link (Table.Through): its own study_id column,
// and the study's patient_id for a patient.
func linkedRegistry(t *testing.T) *Registry {
	t.Helper()
	l := Link{Table: "series_search", Key: "series_id", Parent: "study_id", Via: LevelStudy}
	return registryThrough(t, map[Level]Link{LevelStudy: l, LevelPatient: l})
}

// registryThrough returns testRegistry's tables and columns, the series'
// table with the links through given.
func registryThrough(t *testing.T, through map[Level]Link) *Registry {
	t.Helper()
	r, err := NewRegistry([]Table{
		{Level: LevelPatient, Name: "patient_search", Key: "patient_id"},
		{Level: LevelStudy, Name: "study_search", Key: "study_id", Parents: map[Level]string{LevelPatient: "patient_id"}},
		{Level: LevelSeries, Name: "series_search", Key: "series_id", Row: "rowid", Parents: map[Level]string{LevelPatient: "patient_id", LevelStudy: "study_id"},
			Through: through},
	}, []Column{
		{Field: "SeriesDescription", Level: LevelSeries, Type: TypeText, Exact: "series_description", Folded: "series_description_folded",
			Index: IndexExact | IndexFolded | IndexTrigram, Trigram: "series_search_description_fts"},
		{Field: "Modality", Level: LevelSeries, Type: TypeText, Exact: "modality", Folded: "modality_folded", Index: IndexExact | IndexFolded},
		{Field: "(0018,0050)", Level: LevelSeries, Type: TypeNumber, Exact: "slice_thickness", Index: IndexExact},
		{Field: "ProtocolName", Level: LevelSeries, Type: TypeText, Exact: "protocol_name", Folded: "protocol_name_folded",
			Index: IndexFolded | IndexTrigram, Trigram: "series_search_protocol_fts"},
		{Field: "Manufacturer", Level: LevelSeries, Type: TypeText, Exact: "manufacturer"},
		{Field: "AcquisitionDateTime", Level: LevelSeries, Type: TypeDateTime, Exact: "acquisition_datetime", Index: IndexExact},
		{Field: `(0029,"SIEMENS CSA HEADER",10)`, Level: LevelSeries, Type: TypeText, Exact: "csa_0029_10", Index: IndexExact},
		{Field: "study.date", Level: LevelStudy, Type: TypeDate, Exact: "study_date", Index: IndexExact, EmptyAbsent: true},
		{Field: "StudyTime", Level: LevelStudy, Type: TypeTime, Exact: "study_time", Index: IndexExact},
		{Field: "calling_ae", Level: LevelStudy, Type: TypeText, Exact: "calling_ae", Index: IndexExact},
		{Field: "patient.label", Level: LevelPatient, Type: TypeText, Exact: "label", Folded: "label_folded", Index: IndexExact | IndexFolded},
		{Field: "ImageType", Level: LevelSeries, Type: TypeText, Exact: "image_type", Folded: "image_type_folded",
			Index: IndexExact | IndexFolded, Values: "series_search_image_type"},
		{Field: "OperatorsName", Level: LevelSeries, Type: TypeText, Exact: "operators_name", Folded: "operators_name_folded",
			Index: IndexExact | IndexFolded, Values: "series_search_operators_name"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// compiled is one condition's expected SQL on both dialects.
type compiled struct {
	cond     string
	level    Level
	pg, lite string
	args     []any
	liteArgs []any // when SQLite binds other values; nil: args
}

// TestCompileOperators guards the SQL of each operator on both dialects:
// the text holds only registry names, fixed fragments and placeholders,
// and every value is a parameter, folded when the leaf folds.
func TestCompileOperators(t *testing.T) {
	now := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	cases := []compiled{
		{cond: `Modality == "MR"`, pg: `t0.modality = $1`, lite: `t0.modality = ?`, args: []any{"MR"}},
		{cond: `Modality = "Mr "`, pg: `t0.modality_folded = $1`, lite: `t0.modality_folded = ?`, args: []any{"mr"}},
		{cond: `Modality in ("CT", "MR")`, pg: `t0.modality IN ($1, $2)`, lite: `t0.modality IN (?, ?)`, args: []any{"CT", "MR"}},
		{cond: `Modality nocase in ("CT", "MR")`, pg: `t0.modality_folded IN ($1, $2)`, lite: `t0.modality_folded IN (?, ?)`, args: []any{"ct", "mr"}},
		{cond: `SliceThickness < 1.5`, pg: `t0.slice_thickness < $1`, lite: `t0.slice_thickness < ?`, args: []any{1.5}},
		{cond: `SliceThickness <= 1.5`, pg: `t0.slice_thickness <= $1`, lite: `t0.slice_thickness <= ?`, args: []any{1.5}},
		{cond: `SliceThickness > 1.5`, pg: `t0.slice_thickness > $1`, lite: `t0.slice_thickness > ?`, args: []any{1.5}},
		{cond: `SliceThickness >= 1.5`, pg: `t0.slice_thickness >= $1`, lite: `t0.slice_thickness >= ?`, args: []any{1.5}},
		{cond: `SliceThickness = 1`, pg: `t0.slice_thickness = $1`, lite: `t0.slice_thickness = ?`, args: []any{1.0}},
		{cond: `SliceThickness between 0.5 and 1`, pg: `t0.slice_thickness BETWEEN $1 AND $2`, lite: `t0.slice_thickness BETWEEN ? AND ?`, args: []any{0.5, 1.0}},
		{cond: `SliceThickness present`, pg: `t0.slice_thickness IS NOT NULL`, lite: `t0.slice_thickness IS NOT NULL`},
		{cond: `SliceThickness absent`, pg: `t0.slice_thickness IS NULL`, lite: `t0.slice_thickness IS NULL`},
		{cond: `AcquisitionDateTime >= 2024-01-31T10:00`, pg: `t0.acquisition_datetime >= $1`, lite: `t0.acquisition_datetime >= ?`, args: []any{"20240131100000"}},
		{cond: `study.date between 2024-01-01 and 2024-12-31`, level: LevelStudy, pg: `(t0.study_date BETWEEN $1 AND $2 AND t0.study_date <> '')`, lite: `(t0.study_date BETWEEN ? AND ? AND t0.study_date <> '')`, args: []any{"20240101", "20241231"}},
		{cond: `study.date last 30 days`, level: LevelStudy, pg: `(t0.study_date >= $1 AND t0.study_date <> '')`, lite: `(t0.study_date >= ? AND t0.study_date <> '')`, args: []any{"20261027"}},
		{cond: `StudyTime < 12:00`, level: LevelStudy, pg: `t0.study_time < $1`, lite: `t0.study_time < ?`, args: []any{"120000"}},
		{cond: `SeriesDescription prefix "T1_%"`, pg: `t0.series_description LIKE $1 ESCAPE '\'`,
			lite: `(t0.series_description >= ? AND t0.series_description < ?)`,
			args: []any{`T1\_\%%`}, liteArgs: []any{`T1_%`, `T1_&`}},
		{cond: `SeriesDescription nocase prefix "T1_"`, pg: `t0.series_description_folded LIKE $1 ESCAPE '\'`,
			lite: `(t0.series_description_folded >= ? AND t0.series_description_folded < ?)`,
			args: []any{`t1\_%`}, liteArgs: []any{`t1_`, "t1`"}},
		{cond: `SeriesDescription prefix "[T"`, pg: `t0.series_description LIKE $1 ESCAPE '\'`,
			lite: `(t0.series_description >= ? AND t0.series_description < ?)`,
			args: []any{`[T%`}, liteArgs: []any{`[T`, `[U`}},
		{cond: `SeriesDescription like "T1*"`, pg: `t0.series_description LIKE $1 ESCAPE '\'`,
			lite: `(t0.series_description >= ? AND t0.series_description < ?)`,
			args: []any{`T1%`}, liteArgs: []any{`T1`, `T2`}},
		{cond: `SeriesDescription like "T1"`, pg: `t0.series_description = $1`, lite: `t0.series_description = ?`, args: []any{"T1"}},
		{cond: `SeriesDescription nocase like "*mprage*"`, pg: `t0.series_description_folded LIKE $1 ESCAPE '\'`,
			lite: `t0.rowid IN (SELECT rowid FROM series_search_description_fts WHERE series_description_folded GLOB ?)`,
			args: []any{`%mprage%`}, liteArgs: []any{`*mprage*`}},
		{cond: `SeriesDescription like "*MPR?GE"`,
			pg:   `(t0.series_description_folded LIKE $1 ESCAPE '\' AND t0.series_description LIKE $2 ESCAPE '\')`,
			lite: `(t0.rowid IN (SELECT rowid FROM series_search_description_fts WHERE series_description_folded GLOB ?) AND t0.series_description GLOB ?)`,
			args: []any{`%mpr%ge`, `%MPR_GE`}, liteArgs: []any{`*mpr*ge`, `*MPR?GE`}},
		// A pattern that starts with a literal and holds a "?" is found by the
		// btree's range of that literal and kept by the pattern, with no
		// trigram structure: Modality has none.
		{cond: `Modality like "M?"`,
			pg:   `(t0.modality LIKE $1 ESCAPE '\' AND t0.modality LIKE $2 ESCAPE '\')`,
			lite: `((t0.modality >= ? AND t0.modality < ?) AND t0.modality GLOB ?)`,
			args: []any{`M%`, `M_`}, liteArgs: []any{`M`, `N`, `M?`}},
		{cond: `Modality nocase like "M?*"`,
			pg:   `(t0.modality_folded LIKE $1 ESCAPE '\' AND t0.modality_folded LIKE $2 ESCAPE '\')`,
			lite: `((t0.modality_folded >= ? AND t0.modality_folded < ?) AND t0.modality_folded GLOB ?)`,
			args: []any{`m%`, `m_%`}, liteArgs: []any{`m`, `n`, `m?*`}},
		{cond: `ImageType like "OR?GINAL"`,
			pg:   `t0.series_id IN (SELECT t0v.series_id FROM series_search_image_type t0v WHERE (t0v.image_type LIKE $1 ESCAPE '\' AND t0v.image_type LIKE $2 ESCAPE '\'))`,
			lite: `t0.series_id IN (SELECT t0v.series_id FROM series_search_image_type t0v WHERE ((t0v.image_type >= ? AND t0v.image_type < ?) AND t0v.image_type GLOB ?))`,
			args: []any{`OR%`, `OR_GINAL`}, liteArgs: []any{`OR`, `OS`, `OR?GINAL`}},
		// On a column with a trigram index too, a pattern without three
		// characters in a row the index can use is served by its start.
		{cond: `SeriesDescription like "T?"`,
			pg:   `(t0.series_description LIKE $1 ESCAPE '\' AND t0.series_description LIKE $2 ESCAPE '\')`,
			lite: `((t0.series_description >= ? AND t0.series_description < ?) AND t0.series_description GLOB ?)`,
			args: []any{`T%`, `T_`}, liteArgs: []any{`T`, `U`, `T?`}},
		{cond: `StudyTime == 10:15:00.250`, level: LevelStudy, pg: `t0.study_time = $1`, lite: `t0.study_time = ?`, args: []any{"101500.25"}},
		{cond: `AcquisitionDateTime < 2024-01-31T10:00:00.5`, pg: `t0.acquisition_datetime < $1`, lite: `t0.acquisition_datetime < ?`, args: []any{"20240131100000.5"}},
		{cond: `SeriesDescription contains "MPRAGE"`, pg: `t0.series_description_folded LIKE $1 ESCAPE '\'`,
			lite: `(t0.rowid IN (SELECT rowid FROM series_search_description_fts WHERE series_search_description_fts MATCH ?) AND instr(t0.series_description_folded, ?) > 0)`,
			args: []any{`%mprage%`}, liteArgs: []any{`"mprage"`, "mprage"}},
		{cond: `SeriesDescription contains "a\"bcd%e"`, pg: `t0.series_description_folded LIKE $1 ESCAPE '\'`,
			lite: `(t0.rowid IN (SELECT rowid FROM series_search_description_fts WHERE series_search_description_fts MATCH ?) AND instr(t0.series_description_folded, ?) > 0)`,
			args: []any{`%a"bcd\%e%`}, liteArgs: []any{`"a""bcd%e"`, `a"bcd%e`}},
		{cond: `ProtocolName words "T1W sag"`,
			pg: `(t0.protocol_name_folded LIKE $1 ESCAPE '\' AND t0.protocol_name_folded LIKE $2 ESCAPE '\')`,
			lite: `((t0.rowid IN (SELECT rowid FROM series_search_protocol_fts WHERE series_search_protocol_fts MATCH ?) AND instr(t0.protocol_name_folded, ?) > 0) AND ` +
				`(t0.rowid IN (SELECT rowid FROM series_search_protocol_fts WHERE series_search_protocol_fts MATCH ?) AND instr(t0.protocol_name_folded, ?) > 0))`,
			args: []any{`%t1w%`, `%sag%`}, liteArgs: []any{`"t1w"`, "t1w", `"sag"`, "sag"}},
		{cond: `ProtocolName present`, pg: `t0.protocol_name_folded IS NOT NULL`, lite: `t0.protocol_name_folded IS NOT NULL`},
		{cond: `ImageType == "AXIAL"`,
			pg:   `t0.series_id IN (SELECT t0v.series_id FROM series_search_image_type t0v WHERE t0v.image_type = $1)`,
			lite: `t0.series_id IN (SELECT t0v.series_id FROM series_search_image_type t0v WHERE t0v.image_type = ?)`, args: []any{"AXIAL"}},
		{cond: `OperatorsName = "Doe^Jane" and Modality == "MR"`,
			pg:   `(t0.series_id IN (SELECT t0v.series_id FROM series_search_operators_name t0v WHERE t0v.operators_name_folded = $1) AND t0.modality = $2)`,
			lite: `(t0.series_id IN (SELECT t0v.series_id FROM series_search_operators_name t0v WHERE t0v.operators_name_folded = ?) AND t0.modality = ?)`,
			args: []any{"doe^jane", "MR"}},
		{cond: `(0029,"SIEMENS CSA HEADER",10) == "x"`, pg: `t0.csa_0029_10 = $1`, lite: `t0.csa_0029_10 = ?`, args: []any{"x"}},
		{cond: `Modality == "MR" and not Manufacturer == "GE"`,
			pg:   `(t0.modality = $1 AND NOT COALESCE(t0.manufacturer = $2, FALSE))`,
			lite: `(t0.modality = ? AND NOT COALESCE(t0.manufacturer = ?, FALSE))`, args: []any{"MR", "GE"}},
		{cond: `Modality == "MR" or SliceThickness < 1`,
			pg: `(t0.modality = $1 OR t0.slice_thickness < $2)`, lite: `(t0.modality = ? OR t0.slice_thickness < ?)`, args: []any{"MR", 1.0}},
		{cond: `has series (Modality == "MR" and SliceThickness <= 1)`, level: LevelStudy,
			pg:   `t0.study_id IN (SELECT t1.study_id FROM series_search t1 WHERE (t1.modality = $1 AND t1.slice_thickness <= $2))`,
			lite: `t0.study_id IN (SELECT t1.study_id FROM series_search t1 WHERE (t1.modality = ? AND t1.slice_thickness <= ?))`,
			args: []any{"MR", 1.0}},
		{cond: `every series (Modality == "MR")`, level: LevelStudy,
			pg: `(t0.study_id IN (SELECT t1.study_id FROM series_search t1 WHERE t1.modality = $1) AND NOT EXISTS (SELECT 1 FROM series_search t1 WHERE t1.study_id = t0.study_id AND NOT COALESCE(t1.modality = $1, FALSE)))`,
			// The child is written once: Postgres reads its $1 again, SQLite is given its
			// value again for the second "?".
			lite: `(t0.study_id IN (SELECT t1.study_id FROM series_search t1 WHERE t1.modality = ?) AND NOT EXISTS (SELECT 1 FROM series_search t1 WHERE t1.study_id = t0.study_id AND NOT COALESCE(t1.modality = ?, FALSE)))`,
			args: []any{"MR"}, liteArgs: []any{"MR", "MR"}},
		{cond: `has study (study.date >= 2024-01-01) and Modality == "MR"`,
			pg:   `(t0.study_id IN (SELECT t1.study_id FROM study_search t1 WHERE (t1.study_date >= $1 AND t1.study_date <> '')) AND t0.modality = $2)`,
			lite: `(t0.study_id IN (SELECT t1.study_id FROM study_search t1 WHERE (t1.study_date >= ? AND t1.study_date <> '')) AND t0.modality = ?)`,
			args: []any{"20240101", "MR"}},
		{cond: `has study (has series (Modality == "CT"))`, level: LevelPatient,
			pg:   `t0.patient_id IN (SELECT t1.patient_id FROM study_search t1 WHERE t1.study_id IN (SELECT t2.study_id FROM series_search t2 WHERE t2.modality = $1))`,
			lite: `t0.patient_id IN (SELECT t1.patient_id FROM study_search t1 WHERE t1.study_id IN (SELECT t2.study_id FROM series_search t2 WHERE t2.modality = ?))`,
			args: []any{"CT"}},
	}
	reg := testRegistry(t)
	for _, c := range cases {
		level := c.level
		if level == "" {
			level = LevelSeries
		}
		n := mustParse(t, c.cond)
		for _, d := range []struct {
			name    string
			dialect Dialect
			want    string
			args    []any
		}{{"postgres", Postgres, c.pg, c.args}, {"sqlite", SQLite, c.lite, c.liteArgs}} {
			if d.args == nil {
				d.args = c.args
			}
			got, err := Compiler{Registry: reg, Dialect: d.dialect, Now: now}.Compile(n, level)
			if err != nil {
				t.Errorf("%s: %q: %v", d.name, c.cond, err)
				continue
			}
			if got.Where != d.want {
				t.Errorf("%s: %q\n got %s\nwant %s", d.name, c.cond, got.Where, d.want)
			}
			if !reflect.DeepEqual(got.Args, d.args) {
				t.Errorf("%s: %q: args %#v, want %#v", d.name, c.cond, got.Args, d.args)
			}
			table := map[Level]string{LevelPatient: "patient_search", LevelStudy: "study_search", LevelSeries: "series_search"}[level]
			if got.From != table+" t0" || got.Alias != "t0" {
				t.Errorf("%s: From %q", d.name, got.From)
			}
		}
	}
}

// TestCompileServedRule guards the refusals of a search no index serves:
// a leaf without the index its operator needs, an "or" with one such
// child, a "not" alone, a short contains, a pattern without three letters
// in a row, a regular expression; each names the field to index. An "and"
// with one served child is taken.
func TestCompileServedRule(t *testing.T) {
	reg := testRegistry(t)
	c := Compiler{Registry: reg, Dialect: Postgres}
	refused := map[string]string{
		`Manufacturer == "GE"`:                          "Manufacturer",
		`Manufacturer present`:                          "Manufacturer",
		`ProtocolName == "x"`:                           "ProtocolName",
		`Modality == "MR" or Manufacturer == "GE"`:      "Manufacturer",
		`not Modality == "MR"`:                          "",
		`SeriesDescription contains "t1"`:               "SeriesDescription",
		`SeriesDescription contains "é1"`:               "SeriesDescription",
		`ProtocolName words "t1 sagittal"`:              "ProtocolName",
		`SeriesDescription like "*t1*"`:                 "SeriesDescription",
		`SeriesDescription like "*"`:                    "SeriesDescription",
		`Modality nocase like "*mr*"`:                   "Modality",
		`SeriesDescription matches "^T1"`:               "SeriesDescription",
		`Manufacturer == "GE" and not Modality == "MR"`: "Manufacturer",
		`has series (Manufacturer == "GE")`:             "Manufacturer",
		`SeriesDescription prefix ""`:                   "SeriesDescription",
		`SeriesDescription nocase prefix " "`:           "SeriesDescription",
		`ImageType absent`:                              "ImageType",
		`SeriesDescription contains "a-b-c"`:            "SeriesDescription",
		`SeriesDescription like "*a-b*c-d*"`:            "SeriesDescription",
		`Modality like "?R"`:                            "Modality",
		`Manufacturer like "G?"`:                        "Manufacturer",
		`ProtocolName words "t1w s-g"`:                  "ProtocolName",
	}
	for cond, field := range refused {
		level := LevelSeries
		if strings.HasPrefix(cond, "has") {
			level = LevelStudy
		}
		_, err := c.Compile(mustParse(t, cond), level)
		var ns *NotServedError
		if !errors.As(err, &ns) || ns.Field != field {
			t.Errorf("%q: %v, want a *NotServedError naming %q", cond, err, field)
		}
	}
	for _, cond := range []string{
		`Modality == "MR" and Manufacturer == "GE"`,
		`Manufacturer == "GE" and (Modality == "MR" or SliceThickness < 1)`,
		`SeriesDescription contains "t1x"`,
		`SeriesDescription like "*mpr*"`,
		`Modality == "MR" and not SeriesDescription contains "loc"`,
		`ImageType absent and Modality == "MR"`,
		`SeriesDescription contains "a-bcd"`,
		`Modality like "MR?"`,
		`Modality nocase like "m?*"`,
		`has patient (patient.label like "pat-?")`,
	} {
		if _, err := c.Compile(mustParse(t, cond), LevelSeries); err != nil {
			t.Errorf("%q was refused: %v", cond, err)
		}
	}
}

// TestCompileTrigramRunPerDialect guards what each database's trigram
// index serves: pg_trgm makes trigrams only from runs of letters and
// digits, so a term or pattern without three of them in a row is refused
// on Postgres, while the FTS5 trigram tokenizer indexes any three
// characters and SQLite takes it. A term of fewer than three characters
// is refused on both.
func TestCompileTrigramRunPerDialect(t *testing.T) {
	reg := testRegistry(t)
	for cond, takes := range map[string]struct{ pg, lite bool }{
		`SeriesDescription contains "a-b-c"`:  {false, true},
		`SeriesDescription like "*a-b*c-d*"`:  {false, true},
		`ProtocolName words "t1w s-g"`:        {false, true},
		`SeriesDescription contains "a-b"`:    {false, true},
		`SeriesDescription contains "山田太"`:    {true, true},
		`SeriesDescription like "*a-b*cde*"`:  {true, true},
		`SeriesDescription contains "ab"`:     {false, false},
		`SeriesDescription like "*ab*cd*"`:    {false, false},
		`SeriesDescription contains "  ab  "`: {false, false},
	} {
		n := mustParse(t, cond)
		for _, d := range []struct {
			name    string
			dialect Dialect
			want    bool
		}{{"postgres", Postgres, takes.pg}, {"sqlite", SQLite, takes.lite}} {
			_, err := Compiler{Registry: reg, Dialect: d.dialect}.Compile(n, LevelSeries)
			var ns *NotServedError
			if (err == nil) != d.want || err != nil && !errors.As(err, &ns) {
				t.Errorf("%s: %q: %v, want taken %v", d.name, cond, err, d.want)
			}
		}
	}
}

// TestCompileFieldRefusals guards the fields a search cannot compare: one
// not in the registry, one of another level, values of another kind, and
// folding a column with no folded form.
func TestCompileFieldRefusals(t *testing.T) {
	c := Compiler{Registry: testRegistry(t), Dialect: SQLite}
	if _, err := c.Compile(mustParse(t, `PatientName == "x"`), LevelSeries); !errors.Is(err, ErrUnknownField) {
		t.Errorf("an unknown field gave %v", err)
	}
	for _, cond := range []string{
		`study.date >= 2024-01-01`,
		`SliceThickness == "1"`,
		`Modality = 3`,
		`Manufacturer = "ge"`,
		`AcquisitionDateTime >= 2024-01-01`,
	} {
		if _, err := c.Compile(mustParse(t, cond), LevelSeries); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q gave %v, want an error wrapping ErrInvalid", cond, err)
		}
	}
	if _, err := c.Compile(mustParse(t, `has patient (patient.label present)`), LevelPatient); !errors.Is(err, ErrInvalid) {
		t.Errorf("has at its own level gave %v", err)
	}
	if _, err := c.Compile(mustParse(t, `Modality present`), LevelInstance); err == nil {
		t.Errorf("a level with no table was taken")
	}
	got, err := c.Compile(nil, LevelSeries)
	if err != nil || got.Where != "1 = 1" || len(got.Args) != 0 {
		t.Errorf("no condition gave %+v, %v", got, err)
	}
}

// TestCompileInjectionStaysParameter guards that no text of a condition
// reaches the SQL: values meant to break out of a string literal or a
// LIKE pattern are parameters, and the SQL is the same whatever they are.
func TestCompileInjectionStaysParameter(t *testing.T) {
	c := Compiler{Registry: testRegistry(t), Dialect: Postgres}
	base, err := c.Compile(mustParse(t, `SeriesDescription == "plain" or SeriesDescription contains "plain"`), LevelSeries)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{`'; DROP TABLE series_search; --`, `x' OR '1'='1 plain`, `%_\ plain`, `") OR 1=1 -- plain`, `$1 $2 plain`} {
		got, err := c.Compile(mustParse(t, `SeriesDescription == `+quote(v)+` or SeriesDescription contains `+quote(v)), LevelSeries)
		if err != nil {
			t.Fatal(err)
		}
		if got.Where != base.Where {
			t.Errorf("the value %q changed the SQL: %s", v, got.Where)
		}
		if got.Args[0] != v {
			t.Errorf("the value %q is not its parameter: %#v", v, got.Args)
		}
	}
}

// TestNewRegistryRefusals guards the registry's checks: every name a plain
// identifier, each field once and parsed, a table for its level, folding
// only of text.
func TestNewRegistryRefusals(t *testing.T) {
	tables := []Table{{Level: LevelSeries, Name: "series_search", Key: "series_id"}}
	col := Column{Field: "Modality", Level: LevelSeries, Type: TypeText, Exact: "modality", Index: IndexExact}
	bad := map[string]struct {
		tables []Table
		cols   []Column
	}{
		"quoted table":   {[]Table{{Level: LevelSeries, Name: `series"; DROP`, Key: "id"}}, nil},
		"upper column":   {tables, []Column{{Field: "Modality", Level: LevelSeries, Type: TypeText, Exact: "Modality"}}},
		"twice":          {tables, []Column{col, col}},
		"bad field":      {tables, []Column{{Field: "NoSuchKeyword", Level: LevelSeries, Type: TypeText, Exact: "x"}}},
		"no table":       {tables, []Column{{Field: "Modality", Level: LevelStudy, Type: TypeText, Exact: "x"}}},
		"folded number":  {tables, []Column{{Field: "Rows", Level: LevelSeries, Type: TypeNumber, Exact: "r", Folded: "rf"}}},
		"trigram unfold": {tables, []Column{{Field: "Modality", Level: LevelSeries, Type: TypeText, Exact: "m", Index: IndexTrigram}}},
		"parent below":   {[]Table{{Level: LevelStudy, Name: "s", Key: "id", Parents: map[Level]string{LevelSeries: "series_id"}}}, nil},
		"two tables":     {[]Table{tables[0], tables[0]}, nil},
		"no type":        {tables, []Column{{Field: "Modality", Level: LevelSeries, Exact: "m"}}},
		"values key without values": {tables, []Column{{Field: "Modality", Level: LevelSeries, Type: TypeText, Exact: "m", Index: IndexExact,
			ValuesKey: "series_id"}}},
		"values key quoted": {tables, []Column{{Field: "Modality", Level: LevelSeries, Type: TypeText, Exact: "m", Index: IndexExact,
			Values: "v", ValuesKey: `id"; DROP`}}},
		"caseless folded": {tables, []Column{{Field: "Modality", Level: LevelSeries, Type: TypeText, Exact: "m", Folded: "mf",
			Index: IndexExact | IndexFolded, Caseless: true}}},
		"caseless number":    {tables, []Column{{Field: "Rows", Level: LevelSeries, Type: TypeNumber, Exact: "r", Index: IndexExact, Caseless: true}}},
		"caseless unindexed": {tables, []Column{{Field: "Modality", Level: LevelSeries, Type: TypeText, Exact: "m", Caseless: true}}},
		"link without parent": {[]Table{{Level: LevelStudy, Name: "s", Key: "id",
			Through: map[Level]Link{LevelPatient: {Table: "l", Key: "id", Parent: "p", Via: LevelPatient}}}}, nil},
		"link via below": {[]Table{{Level: LevelStudy, Name: "s", Key: "id", Parents: map[Level]string{LevelPatient: "patient_id"},
			Through: map[Level]Link{LevelPatient: {Table: "l", Key: "id", Parent: "p", Via: LevelSeries}}}}, nil},
		"link quoted": {[]Table{{Level: LevelStudy, Name: "s", Key: "id", Parents: map[Level]string{LevelPatient: "patient_id"},
			Through: map[Level]Link{LevelPatient: {Table: `l"; DROP`, Key: "id", Parent: "p", Via: LevelPatient}}}}, nil},
		"link via no parent": {[]Table{{Level: LevelPatient, Name: "p", Key: "id"}, {Level: LevelStudy, Name: "s", Key: "id"},
			{Level: LevelSeries, Name: "c", Key: "id", Parents: map[Level]string{LevelPatient: "patient_id"},
				Through: map[Level]Link{LevelPatient: {Table: "l", Key: "id", Parent: "study_id", Via: LevelStudy}}}}, nil},
	}
	for name, b := range bad {
		if _, err := NewRegistry(b.tables, b.cols); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// TestCompileThrough guards the SQL of a "has" up to a level the table is
// linked to (Table.Through): the row's key among the link's keys for the
// parents that match, through the Via level's table for a level above it;
// the correlated half of "every" still probes the parent column, a "has"
// down the levels is not changed, and on Postgres, which reorders outer
// joins, the parent column is read as before.
func TestCompileThrough(t *testing.T) {
	c := Compiler{Registry: linkedRegistry(t), Dialect: SQLite, Now: time.Now()}
	for _, k := range []struct {
		cond  string
		level Level
		want  string
	}{
		{`has study (study.date >= 2024-01-01)`, LevelSeries,
			`t0.series_id IN (SELECT t1l.series_id FROM series_search t1l WHERE t1l.study_id IN (SELECT t1.study_id FROM study_search t1 WHERE (t1.study_date >= ? AND t1.study_date <> '')))`},
		{`has patient (patient.label == "SUBJ-1")`, LevelSeries,
			`t0.series_id IN (SELECT t1l.series_id FROM series_search t1l WHERE t1l.study_id IN (SELECT t1m.study_id FROM study_search t1m WHERE t1m.patient_id IN (SELECT t1.patient_id FROM patient_search t1 WHERE t1.label = ?)))`},
		{`every patient (patient.label == "SUBJ-1")`, LevelSeries,
			`(t0.series_id IN (SELECT t1l.series_id FROM series_search t1l WHERE t1l.study_id IN (SELECT t1m.study_id FROM study_search t1m WHERE t1m.patient_id IN (SELECT t1.patient_id FROM patient_search t1 WHERE t1.label = ?))) AND ` +
				`NOT EXISTS (SELECT 1 FROM patient_search t1 WHERE t1.patient_id = t0.patient_id AND NOT COALESCE(t1.label = ?, FALSE)))`},
		{`has patient (patient.label == "SUBJ-1")`, LevelStudy,
			`t0.patient_id IN (SELECT t1.patient_id FROM patient_search t1 WHERE t1.label = ?)`},
		{`has series (Modality == "CT")`, LevelStudy,
			`t0.study_id IN (SELECT t1.study_id FROM series_search t1 WHERE t1.modality = ?)`},
	} {
		q, err := c.Compile(mustParse(t, k.cond), k.level)
		if err != nil {
			t.Fatalf("%q: %v", k.cond, err)
		}
		if q.Where != k.want {
			t.Errorf("%q at %s:\n got %s\nwant %s", k.cond, k.level, q.Where, k.want)
		}
	}
	// Postgres reorders outer joins, so its "has" reads the parent column.
	pg := Compiler{Registry: linkedRegistry(t), Dialect: Postgres, Now: time.Now()}
	q, err := pg.Compile(mustParse(t, `has patient (patient.label == "SUBJ-1")`), LevelSeries)
	if err != nil {
		t.Fatal(err)
	}
	if want := `t0.patient_id IN (SELECT t1.patient_id FROM patient_search t1 WHERE t1.label = $1)`; q.Where != want {
		t.Errorf("Postgres:\n got %s\nwant %s", q.Where, want)
	}
}

// TestEscapes guards the translation of literals and patterns into LIKE.
func TestEscapes(t *testing.T) {
	if got := EscapeLike(`a%b_c\d`); got != `a\%b\_c\\d` {
		t.Errorf("EscapeLike = %q", got)
	}
	if got := GlobToLike(`T1*_?%\`); got != `T1%\__\%\\` {
		t.Errorf("GlobToLike = %q", got)
	}
}

// TestCompileCaselessValuesKey guards a field of many values kept in a table
// whose key column is named other than the level's (Column.ValuesKey), its
// values lowercase only (Column.Caseless): the row's key is matched against
// that column; "=" compares the value folded to lowercase with the exact
// column, as no folded column is kept, while "==" compares it as written;
// and "has" from another level reaches it by the same column.
func TestCompileCaselessValuesKey(t *testing.T) {
	r, err := NewRegistry([]Table{
		{Level: LevelPatient, Name: "patients", Key: "id"},
		{Level: LevelSeries, Name: "series_search", Key: "series_id", Parents: map[Level]string{LevelPatient: "patient_id"}},
	}, []Column{
		{Field: "patient.label", Level: LevelPatient, Type: TypeText, Exact: "label", Index: IndexExact},
		{Field: "Modality", Level: LevelSeries, Type: TypeText, Exact: "modality", Index: IndexExact},
		{Field: "topic", Level: LevelPatient, Type: TypeText, Exact: "topic", Index: IndexExact, Values: "patient_topics", ValuesKey: "patient_id",
			Caseless: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []Dialect{Postgres, SQLite} {
		c := Compiler{Registry: r, Dialect: d}
		for cond, want := range map[string]struct {
			level Level
			where string
			args  []any
		}{
			`topic = "Trial-X"`:  {LevelPatient, `t0.id IN (SELECT t0v.patient_id FROM patient_topics t0v WHERE t0v.topic = ` + d.Placeholder(1) + `)`, []any{"trial-x"}},
			`topic == "Trial-X"`: {LevelPatient, `t0.id IN (SELECT t0v.patient_id FROM patient_topics t0v WHERE t0v.topic = ` + d.Placeholder(1) + `)`, []any{"Trial-X"}},
		} {
			got, err := c.Compile(mustParse(t, cond), want.level)
			if err != nil {
				t.Fatalf("%s: %v", cond, err)
			}
			if got.Where != want.where || !reflect.DeepEqual(got.Args, want.args) {
				t.Errorf("%s on %v compiled to %q %v, want %q %v", cond, d, got.Where, got.Args, want.where, want.args)
			}
		}
		got, err := c.Compile(mustParse(t, `Modality == "MR" and has patient (topic = "Trial-X")`), LevelSeries)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got.Where, "SELECT t1v.patient_id FROM patient_topics t1v WHERE t1v.topic = ") || !reflect.DeepEqual(got.Args, []any{"MR", "trial-x"}) {
			t.Errorf("a has of a patient's topic on %v compiled to %q %v", d, got.Where, got.Args)
		}
	}
}
