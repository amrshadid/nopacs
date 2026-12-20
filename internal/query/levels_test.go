// SPDX-License-Identifier: Apache-2.0

package query

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// levelsRegistry is a registry in which fields are held at more than one
// level: Image Type at the series (the series row's, read from one of its
// files) and at the instance (each instance's own), and the time a row was
// first archived at the study and at the series, each in its level's table.
// Instance Number is held at the instance alone and Modality at the series
// alone.
func levelsRegistry(t *testing.T) *Registry {
	t.Helper()
	r, err := NewRegistry([]Table{
		{Level: LevelStudy, Name: "lv_study", Key: "study_id"},
		{Level: LevelSeries, Name: "lv_series", Key: "series_id", Parents: map[Level]string{LevelStudy: "study_id"}},
		{Level: LevelInstance, Name: "lv_instance", Key: "instance_id", Parents: map[Level]string{LevelStudy: "study_id", LevelSeries: "series_id"}},
	}, []Column{
		{Field: "Modality", Level: LevelSeries, Type: TypeText, Exact: "modality", Index: IndexExact},
		{Field: "ImageType", Level: LevelSeries, Type: TypeText, Exact: "image_type", Folded: "image_type_folded",
			Index: IndexExact | IndexFolded, Values: "lv_series_image_type"},
		{Field: "ImageType", Level: LevelInstance, Type: TypeText, Exact: "image_type", Folded: "image_type_folded",
			Index: IndexExact | IndexFolded, Values: "lv_instance_image_type"},
		{Field: "InstanceNumber", Level: LevelInstance, Type: TypeNumber, Exact: "instance_number", Index: IndexExact},
		{Field: "created", Level: LevelStudy, Type: TypeNumber, Exact: "created", Index: IndexExact},
		{Field: "created", Level: LevelSeries, Type: TypeNumber, Exact: "created", Index: IndexExact},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// levelsDB makes levelsRegistry's tables in SQLite and fills them: study 1
// (archived at 300) holds series 1 (at 100), whose row says ORIGINAL and
// whose instances 11 and 12 are ORIGINAL and LOCALIZER; study 2 (at 200)
// holds series 2 (at 50), DERIVED, with instance 21, DERIVED. The series
// row's Image Type and its instances' differ, so a search that read the
// wrong level's column answers other rows.
func levelsDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`CREATE TABLE lv_study (study_id INTEGER PRIMARY KEY, created INTEGER NOT NULL)`,
		`CREATE TABLE lv_series (series_id INTEGER PRIMARY KEY, study_id INTEGER NOT NULL, modality TEXT, created INTEGER NOT NULL)`,
		`CREATE TABLE lv_instance (instance_id INTEGER PRIMARY KEY, study_id INTEGER NOT NULL, series_id INTEGER NOT NULL, instance_number REAL)`,
		`CREATE TABLE lv_series_image_type (series_id INTEGER NOT NULL, image_type TEXT, image_type_folded TEXT)`,
		`CREATE TABLE lv_instance_image_type (instance_id INTEGER NOT NULL, image_type TEXT, image_type_folded TEXT)`,
		`INSERT INTO lv_study VALUES (1, 300), (2, 200)`,
		`INSERT INTO lv_series VALUES (1, 1, 'MR', 100), (2, 2, 'CT', 50)`,
		`INSERT INTO lv_instance VALUES (11, 1, 1, 1), (12, 1, 1, 2), (21, 2, 2, 1)`,
		`INSERT INTO lv_series_image_type VALUES (1, 'ORIGINAL', 'original'), (2, 'DERIVED', 'derived')`,
		`INSERT INTO lv_instance_image_type VALUES (11, 'ORIGINAL', 'original'), (12, 'LOCALIZER', 'localizer'), (21, 'DERIVED', 'derived')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	return db
}

// TestColumnNearReadsTheNearestLevel guards the column a row of a level reads
// of a field held at two levels: its own level's where it holds one; else
// the nearest level above (an instance reads the series' created, not the
// study's, the topmost); else the topmost of the levels below (a study reads
// the series' Image Type, which "has" reaches); none for a field the
// registry lacks.
func TestColumnNearReadsTheNearestLevel(t *testing.T) {
	r := levelsRegistry(t)
	for _, w := range []struct {
		field string
		level Level
		want  Level
	}{
		{"ImageType", LevelInstance, LevelInstance},
		{"ImageType", LevelSeries, LevelSeries},
		{"ImageType", LevelStudy, LevelSeries},
		{"created", LevelStudy, LevelStudy},
		{"created", LevelSeries, LevelSeries},
		{"created", LevelInstance, LevelSeries},
		{"InstanceNumber", LevelSeries, LevelInstance},
		{"Modality", LevelInstance, LevelSeries},
	} {
		f, err := ParseField(w.field)
		if err != nil {
			t.Fatal(err)
		}
		c, ok := r.ColumnNear(f, w.level)
		if !ok || c.Level != w.want {
			t.Errorf("%s read by a row of %s is the column of %s (%v), want %s", w.field, w.level, c.Level, ok, w.want)
		}
	}
	if _, ok := r.ColumnNear(Field{Path: []Step{{Tag: 0x00100010}}}, LevelSeries); ok {
		t.Error("a field the registry lacks has a column")
	}
}

// TestFieldAtTwoLevelsResolvesByLevel guards the registry keyed by field and
// level: a field held at two levels is compared, inside and outside "has",
// on the column of the level the comparison is evaluated at, and the rows
// SQLite answers are those of that level's values (Image Type LOCALIZER is
// an instance's, never the series row's); an order by a field held at two
// levels sorts each level's rows by their own column; Column of the field
// alone is its topmost level's, and Levels lists every level that holds it.
func TestFieldAtTwoLevelsResolvesByLevel(t *testing.T) {
	r := levelsRegistry(t)
	db := levelsDB(t)
	c := Compiler{Registry: r, Dialect: SQLite, Now: time.Now()}
	for _, w := range []struct {
		cond  string
		level Level
		reads string
		want  []int
	}{
		{`ImageType == "LOCALIZER"`, LevelSeries, "lv_series_image_type", nil},
		{`ImageType == "LOCALIZER"`, LevelInstance, "lv_instance_image_type", []int{12}},
		{`ImageType == "ORIGINAL"`, LevelSeries, "lv_series_image_type", []int{1}},
		{`ImageType == "ORIGINAL"`, LevelInstance, "lv_instance_image_type", []int{11}},
		{`has instance (ImageType == "LOCALIZER")`, LevelSeries, "lv_instance_image_type", []int{1}},
		{`has series (ImageType == "ORIGINAL")`, LevelInstance, "lv_series_image_type", []int{11, 12}},
		{`ImageType == "ORIGINAL" and has series (ImageType == "ORIGINAL")`, LevelInstance, "", []int{11}},
		{`has instance (ImageType == "LOCALIZER")`, LevelStudy, "lv_instance_image_type", []int{1}},
		{`created == 100`, LevelSeries, "lv_series", []int{1}},
		{`created == 100`, LevelStudy, "lv_study", nil},
		{`created >= 250`, LevelStudy, "lv_study", []int{1}},
		{`created >= 250`, LevelSeries, "lv_series", nil},
		{`has series (created < 75)`, LevelStudy, "lv_series", []int{2}},
	} {
		q, err := c.Compile(mustParse(t, w.cond), w.level)
		if err != nil {
			t.Errorf("%s at %s: %v", w.cond, w.level, err)
			continue
		}
		if w.reads != "" && !strings.Contains(q.From+" "+q.Where, w.reads) {
			t.Errorf("%s at %s reads no %s: FROM %s WHERE %s", w.cond, w.level, w.reads, q.From, q.Where)
		}
		key := map[Level]string{LevelStudy: "study_id", LevelSeries: "series_id", LevelInstance: "instance_id"}[w.level]
		if got := answer(t, db, q, key); !reflect.DeepEqual(got, w.want) {
			t.Errorf("%s at %s answered %v, want %v\nWHERE %s", w.cond, w.level, got, w.want, q.Where)
		}
	}

	f := mustField(t, "created")
	for _, o := range []struct {
		order string
		level Level
		table string
		want  []int
	}{
		{"created desc", LevelStudy, "lv_study", []int{1, 2}},
		{"created", LevelStudy, "lv_study", []int{2, 1}},
		{"created", LevelSeries, "lv_series", []int{2, 1}},
		{"InstanceNumber desc", LevelInstance, "lv_instance", []int{12, 21, 11}},
	} {
		order, err := ParseOrder(o.order)
		if err != nil {
			t.Fatal(err)
		}
		s, err := r.Sort(order, o.level, "t0")
		if err != nil {
			t.Errorf("%s at %s: %v", o.order, o.level, err)
			continue
		}
		key := map[Level]string{LevelStudy: "study_id", LevelSeries: "series_id", LevelInstance: "instance_id"}[o.level]
		rows, err := db.Query("SELECT t0." + key + " FROM " + o.table + " t0 ORDER BY " + s.OrderBy()) // #nosec G202 -- registry names and fixed text.
		if err != nil {
			t.Fatal(err)
		}
		var got []int
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			got = append(got, id)
		}
		_ = rows.Close()
		if !reflect.DeepEqual(got, o.want) {
			t.Errorf("%s at %s sorted %v, want %v (ORDER BY %s)", o.order, o.level, got, o.want, s.OrderBy())
		}
	}

	top, ok := r.Column(mustField(t, "ImageType"))
	if !ok || top.Level != LevelSeries || top.Values != "lv_series_image_type" {
		t.Errorf("Column(ImageType) = %+v, %v; want the series' column", top, ok)
	}
	if at, ok := r.ColumnAt(mustField(t, "ImageType"), LevelInstance); !ok || at.Values != "lv_instance_image_type" {
		t.Errorf("ColumnAt(ImageType, instance) = %+v, %v; want the instance's column", at, ok)
	}
	if _, ok := r.ColumnAt(f, LevelInstance); ok {
		t.Error("ColumnAt(created, instance) found a column the instance level does not hold")
	}
	if got := r.Levels(f); !reflect.DeepEqual(got, []Level{LevelStudy, LevelSeries}) {
		t.Errorf("Levels(created) = %v, want study then series", got)
	}
}

// TestFieldAtOtherLevelsIsRefused guards the refusals of a field the level
// compared or sorted does not hold: a comparison names every level that
// holds it and the "has" to write; an order names the levels; a
// multi-valued field held at two levels sorts at neither; a field no level
// holds stays unknown.
func TestFieldAtOtherLevelsIsRefused(t *testing.T) {
	r := levelsRegistry(t)
	c := Compiler{Registry: r, Dialect: Postgres, Now: time.Now()}
	for cond, want := range map[string]string{
		`InstanceNumber == 1`: "query: InstanceNumber: it is held at level instance; compare it inside has instance (...)",
		`ImageType == "X"`:    "query: ImageType: it is held at level series and instance; compare it inside has series (...)",
		`Modality == "MR"`:    "query: Modality: it is held at level series; compare it inside has series (...)",
	} {
		_, err := c.Compile(mustParse(t, cond), LevelStudy)
		if !errors.Is(err, ErrInvalid) || err.Error() != want {
			t.Errorf("%s at study: %v, want %q", cond, err, want)
		}
	}
	if _, err := c.Compile(mustParse(t, `PatientName == "x"`), LevelInstance); !errors.Is(err, ErrUnknownField) {
		t.Errorf("an unknown field gave %v", err)
	}
	for _, o := range []struct {
		order string
		level Level
		want  string
	}{
		{"InstanceNumber", LevelSeries, "query: InstanceNumber: it is held at level instance; a series cannot be sorted by it"},
		{"created", LevelInstance, "query: created: it is held at level study and series; an instance cannot be sorted by it"},
		{"ImageType", LevelInstance, "query: ImageType: it is multi-valued, so a row has no single value to sort by"},
		{"ImageType", LevelSeries, "query: ImageType: it is multi-valued, so a row has no single value to sort by"},
	} {
		order, err := ParseOrder(o.order)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.ResolveOrder(order, o.level); !errors.Is(err, ErrInvalid) || err.Error() != o.want {
			t.Errorf("order %s at %s: %v, want %q", o.order, o.level, err, o.want)
		}
	}
}

// TestNewRegistryLevelRules guards what the registry takes of a field at
// several levels: a column at each is taken; the same field twice at one
// level is refused; a field of another type at another level is refused,
// since a value is read by its field's kind before its level is known; an
// alias kept to a level is refused when its target is held at several, as
// its "has" would have no one level to reach; an alias of such a field kept
// to no level is taken.
func TestNewRegistryLevelRules(t *testing.T) {
	tables := []Table{
		{Level: LevelStudy, Name: "st", Key: "study_id"},
		{Level: LevelSeries, Name: "se", Key: "series_id", Parents: map[Level]string{LevelStudy: "study_id"}},
		{Level: LevelInstance, Name: "ins", Key: "instance_id", Parents: map[Level]string{LevelSeries: "series_id"}},
	}
	series := Column{Field: "SOPClassUID", Level: LevelSeries, Type: TypeText, Exact: "sop_class", Index: IndexExact}
	instance := series
	instance.Level = LevelInstance
	if _, err := NewRegistry(tables, []Column{series, instance}, Alias{Field: "(0008,0016)", Target: "SOPClassUID"}); err == nil {
		t.Error("an alias of a field at two levels, given by its own tag, was taken")
	}
	if _, err := NewRegistry(tables, []Column{series, instance}, Alias{Field: "AffectedSOPClassUID", Target: "SOPClassUID"}); err != nil {
		t.Errorf("a field at two levels with an alias kept to no level: %v", err)
	}
	number := instance
	number.Type = TypeNumber
	for name, b := range map[string]struct {
		cols    []Column
		aliases []Alias
		want    string
	}{
		"twice at one level": {[]Column{series, series}, nil, "registered twice at level series"},
		"two types":          {[]Column{series, number}, nil, "of another type at level instance than at series"},
		"alias at, two levels": {[]Column{series, instance}, []Alias{{Field: "AffectedSOPClassUID", Target: "SOPClassUID", At: LevelStudy}},
			"held at several levels"},
	} {
		_, err := NewRegistry(tables, b.cols, b.aliases...)
		if err == nil || !strings.Contains(err.Error(), b.want) {
			t.Errorf("%s: %v, want an error saying %q", name, err, b.want)
		}
	}
}
