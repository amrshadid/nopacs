// SPDX-License-Identifier: Apache-2.0

package query

import (
	"database/sql"
	"errors"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// orderRegistry is a registry with a series table holding a text field with
// a folded column, a number, an exact text field with no index, a date-time,
// a catalog text field that keeps an absent value as empty text, a UID and a
// multi-valued field; a study table; and an alias of each kind.
func orderRegistry(t *testing.T) *Registry {
	t.Helper()
	r, err := NewRegistry([]Table{
		{Level: LevelStudy, Name: "order_study", Key: "study_id"},
		{Level: LevelSeries, Name: "order_search", Key: "row_id", Parents: map[Level]string{LevelStudy: "study_id"}},
	}, []Column{
		{Field: "Modality", Level: LevelSeries, Type: TypeText, Exact: "modality", Folded: "modality_folded", Index: IndexExact | IndexFolded},
		{Field: "(0018,0050)", Level: LevelSeries, Type: TypeNumber, Exact: "thickness", Index: IndexExact},
		{Field: "Manufacturer", Level: LevelSeries, Type: TypeText, Exact: "maker"},
		{Field: "AcquisitionDateTime", Level: LevelSeries, Type: TypeDateTime, Exact: "acquired", Index: IndexExact},
		{Field: "calling_ae", Level: LevelSeries, Type: TypeText, Exact: "calling_ae", Index: IndexExact, EmptyAbsent: true},
		{Field: "series.series_uid", Level: LevelSeries, Type: TypeText, Exact: "series_uid", Index: IndexExact, UID: true},
		{Field: "ImageType", Level: LevelSeries, Type: TypeText, Exact: "image_type", Folded: "image_type_folded",
			Index: IndexExact | IndexFolded, Values: "order_search_image_type"},
		{Field: "study.date", Level: LevelStudy, Type: TypeDate, Exact: "study_date", Index: IndexExact, EmptyAbsent: true},
	},
		Alias{Field: "SeriesInstanceUID", Target: "series.series_uid"},
		Alias{Field: "StudyDate", Target: "study.date"},
		Alias{Field: "ModalitiesInStudy", Target: "Modality", At: LevelStudy},
	)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestParseOrderReadsAndPrints guards the order's text: each field in any
// of its spellings, an optional direction in any case, commas, spaces, and a private
// tag whose creator holds a comma; Print writes the canonical form and Parse
// of it gives the same order.
func TestParseOrderReadsAndPrints(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"study.date desc", "study.date desc"},
		{"Modality", "Modality"},
		{"Modality asc", "Modality"},
		{"Modality ASC", "Modality"},
		{"study.date DESC", "study.date desc"},
		{"Modality Desc, SeriesNumber aSc", "Modality desc, SeriesNumber"},
		{"  SeriesNumber ,AcquisitionDateTime   desc ", "SeriesNumber, AcquisitionDateTime desc"},
		{"(0018,0050) desc, Modality asc, calling_ae desc", "SliceThickness desc, Modality, calling_ae desc"},
		{`(0029,"A, B",10) desc, StudyDate`, `(0029,"A, B",10) desc, StudyDate`},
	} {
		o, err := ParseOrder(c.text)
		if err != nil {
			t.Errorf("ParseOrder(%q): %v", c.text, err)
			continue
		}
		if got := PrintOrder(o); got != c.want {
			t.Errorf("ParseOrder(%q) prints %q, want %q", c.text, got, c.want)
		}
		again, err := ParseOrder(PrintOrder(o))
		if err != nil || !slices.EqualFunc(again, o, func(a, b OrderField) bool {
			return FieldString(a.Field) == FieldString(b.Field) && a.Descending == b.Descending
		}) {
			t.Errorf("ParseOrder(PrintOrder(%q)) = %v, %v; want the same order", c.text, again, err)
		}
	}
	for _, empty := range []string{"", "   "} {
		if o, err := ParseOrder(empty); err != nil || o != nil {
			t.Errorf("ParseOrder(%q) = %v, %v; want no order", empty, o, err)
		}
	}
}

// TestParseOrderRefusals guards that an order that cannot be read is
// refused, naming the field it stopped at and why: a word that is not a
// direction (a direction is read in any case), a
// missing field, a second direction, an operator, and a fourth field.
func TestParseOrderRefusals(t *testing.T) {
	for _, c := range []struct {
		text  string
		wants []string
	}{
		{"Modality up", []string{"Modality", `"up" is not a direction`}},
		{"Modality DOWN", []string{"Modality", `"DOWN" is not a direction`}},
		{"Modality DESC ASC", []string{"Modality", "expected asc, desc"}},
		{"Modality,", []string{"a field is missing"}},
		{",Modality", []string{"a field is missing"}},
		{"Modality,,SliceThickness", []string{"a field is missing"}},
		{"Modality desc asc", []string{"Modality", "expected asc, desc"}},
		{`Modality == "MR"`, []string{"Modality", "expected asc, desc"}},
		{"Modality, SliceThickness, calling_ae, StudyDate desc", []string{"StudyDate", "at most 3 fields"}},
		{strings.Repeat("a", MaxLength+1), []string{"longer than"}},
	} {
		_, err := ParseOrder(c.text)
		if err == nil {
			t.Errorf("ParseOrder(%q) is accepted", c.text)
			continue
		}
		for _, w := range c.wants {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("ParseOrder(%q): %v; want it to say %q", c.text, err, w)
			}
		}
	}
}

// TestResolveOrderRefusals guards the sortable check by level: each refusal
// names the field as it was written and the reason, and is an ErrInvalid
// (an ErrUnknownField for a field the registry does not hold).
func TestResolveOrderRefusals(t *testing.T) {
	r := orderRegistry(t)
	for _, c := range []struct {
		text    string
		level   Level
		unknown bool
		wants   []string
	}{
		{"PatientWeight", LevelSeries, true, []string{"PatientWeight", "not a search attribute"}},
		{"Modality", LevelStudy, false, []string{"Modality", "held at level series; a study cannot be sorted by it"}},
		{"study.date desc", LevelSeries, false, []string{"study.date", "held at level study; a series cannot be sorted by it"}},
		{"StudyDate", LevelSeries, false, []string{"StudyDate", "held at level study"}},
		{"ImageType", LevelSeries, false, []string{"ImageType", "multi-valued"}},
		{"ModalitiesInStudy", LevelStudy, false, []string{"ModalitiesInStudy", "a value of other rows", "sort by Modality"}},
		{"ModalitiesInStudy", LevelSeries, false, []string{"ModalitiesInStudy", "a value of other rows"}},
		{"Modality, Modality desc", LevelSeries, false, []string{"Modality", "named twice"}},
		{"series.series_uid, SeriesInstanceUID desc", LevelSeries, false, []string{"SeriesInstanceUID", "already sorts by as series.series_uid"}},
		{"Modality", LevelInstance, false, []string{"no search table at level instance"}},
	} {
		o, err := ParseOrder(c.text)
		if err != nil {
			t.Fatal(err)
		}
		_, err = r.ResolveOrder(o, c.level)
		if err == nil {
			t.Errorf("%q at %s is accepted", c.text, c.level)
			continue
		}
		want := ErrInvalid
		if c.unknown {
			want = ErrUnknownField
		}
		if !errors.Is(err, want) {
			t.Errorf("%q at %s: %v is not %v", c.text, c.level, err, want)
		}
		for _, w := range c.wants {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%q at %s: %v; want it to say %q", c.text, c.level, err, w)
			}
		}
		if _, err := r.Sort(o, c.level, "t0"); err == nil {
			t.Errorf("Sort of %q at %s is accepted", c.text, c.level)
		}
	}
	// An order given field by field (the contract's form) is held to the
	// same bound as one written as text.
	four := []OrderField{{Field: mustField(t, "Modality")}, {Field: mustField(t, "(0018,0050)")},
		{Field: mustField(t, "Manufacturer")}, {Field: mustField(t, "calling_ae")}}
	if _, err := r.ResolveOrder(four, LevelSeries); err == nil || !errors.Is(err, ErrInvalid) ||
		!strings.Contains(err.Error(), "calling_ae") || !strings.Contains(err.Error(), "at most 3 fields") {
		t.Errorf("four fields: %v; want calling_ae refused as past the bound", err)
	}
	if _, err := r.Sort(nil, LevelSeries, "t0; DROP"); err == nil {
		t.Error("an alias that is not a plain identifier is accepted")
	}
}

// TestResolveOrderWritesTheRegistryField guards that an alias is replaced
// by its target, so the printed order (a page token's binding, an audit
// entry) is the same whichever name was used, and that the given order is
// left as it is.
func TestResolveOrderWritesTheRegistryField(t *testing.T) {
	r := orderRegistry(t)
	o, err := ParseOrder("SeriesInstanceUID desc, (0018,0050)")
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.ResolveOrder(o, LevelSeries)
	if err != nil {
		t.Fatal(err)
	}
	if p := PrintOrder(got); p != "series.series_uid desc, SliceThickness" {
		t.Errorf("resolved order prints %q", p)
	}
	if p := PrintOrder(o); p != "SeriesInstanceUID desc, SliceThickness" {
		t.Errorf("the given order was changed: %q", p)
	}
	sd, err := ParseOrder("StudyDate desc")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.ResolveOrder(sd, LevelStudy); err != nil || PrintOrder(got) != "study.date desc" {
		t.Errorf("StudyDate at study level: %v, %v", PrintOrder(got), err)
	}
}

// TestSortSQL guards the text of a compiled order on both placeholder forms:
// the folded column for a text field that has one, NULLIF for a column that
// keeps an absent value as empty text, NULLS LAST written on every key, the
// id last and the first key's way, and the keyset condition with its values bound in
// the order the text holds them (an absent value as its own branch).
func TestSortSQL(t *testing.T) {
	r := orderRegistry(t)
	o, err := ParseOrder("Modality desc, calling_ae")
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.Sort(o, LevelSeries, "t0")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(s.Values(), ", "); got != "t0.modality_folded, NULLIF(t0.calling_ae, '')" {
		t.Errorf("Values = %s", got)
	}
	if got, want := s.OrderBy(), "t0.modality_folded DESC NULLS LAST, NULLIF(t0.calling_ae, '') NULLS LAST, t0.row_id DESC"; got != want {
		t.Errorf("OrderBy = %s\nwant      %s", got, want)
	}
	for _, c := range []struct {
		d      Dialect
		values []any
		want   string
		args   []any
	}{
		{Postgres, []any{"mr", "AE1"},
			"(t0.modality_folded < $1 OR t0.modality_folded IS NULL OR (t0.modality_folded = $2 AND " +
				"(NULLIF(t0.calling_ae, '') > $3 OR NULLIF(t0.calling_ae, '') IS NULL OR (NULLIF(t0.calling_ae, '') = $4 AND t0.row_id < $5))))",
			[]any{"mr", "mr", "AE1", "AE1", int64(42)}},
		{SQLite, []any{"mr", ""},
			"(t0.modality_folded < ? OR t0.modality_folded IS NULL OR (t0.modality_folded = ? AND " +
				"(NULLIF(t0.calling_ae, '') IS NULL AND t0.row_id < ?)))",
			[]any{"mr", "mr", int64(42)}},
		{SQLite, []any{nil, nil},
			"(t0.modality_folded IS NULL AND (NULLIF(t0.calling_ae, '') IS NULL AND t0.row_id < ?))",
			[]any{int64(42)}},
	} {
		var args []any
		got, err := s.After(c.values, 42, func(v any) string { args = append(args, v); return c.d.Placeholder(len(args)) })
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want || !slices.Equal(args, c.args) {
			t.Errorf("After(%v) = %s %v\nwant          %s %v", c.values, got, args, c.want, c.args)
		}
	}
	none, err := r.Sort(nil, LevelSeries, "t0")
	if err != nil {
		t.Fatal(err)
	}
	if none.OrderBy() != "t0.row_id" || len(none.Values()) != 0 {
		t.Errorf("no order: OrderBy %q, Values %v", none.OrderBy(), none.Values())
	}
	if got, _ := none.After(nil, 7, func(any) string { return "?" }); got != "t0.row_id > ?" {
		t.Errorf("no order: After = %s", got)
	}
}

// TestSortAfterRefusals guards that values a page token holds that do not
// fit the order (another count, another kind) are refused, naming the
// field, rather than bound.
func TestSortAfterRefusals(t *testing.T) {
	r := orderRegistry(t)
	o, err := ParseOrder("(0018,0050), Modality")
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.Sort(o, LevelSeries, "t0")
	if err != nil {
		t.Fatal(err)
	}
	bind := func(any) string { return "?" }
	for _, c := range []struct {
		values []any
		want   string
	}{
		{[]any{1.5}, "holds 1 sort values for an order of 2"},
		{[]any{"thick", "mr"}, "SliceThickness: a page token holds a value that is not a number"},
		{[]any{1.5, 3.0}, "Modality: a page token holds a value that is not text"},
	} {
		if _, err := s.After(c.values, 1, bind); err == nil || !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("After(%v): %v; want %q", c.values, err, c.want)
		}
	}
	if _, err := s.After([]any{int64(2), nil}, 1, bind); err != nil {
		t.Errorf("an int64 number: %v", err)
	}
}

// orderRow is one row of the ordered walk's table; nil is NULL.
type orderRow struct {
	id        int64
	modality  *string
	thickness *float64
	maker     *string
	acquired  *string
	ae        *string // "" is absent too (EmptyAbsent)
}

// orderRows returns rows with nulls, empty text and ties in every column,
// text differing only by case and accents, and ids in no order.
func orderRows() []orderRow {
	rng := rand.New(rand.NewPCG(18, 4)) //nolint:gosec // G404: a fixed seed, so a failure is reproduced; nothing secret is drawn.
	str := func(vs ...string) *string {
		v := vs[rng.IntN(len(vs))]
		if v == "-" {
			return nil
		}
		return &v
	}
	var out []orderRow
	for i := range 64 {
		r := orderRow{id: int64(1 + (i*37)%101)}
		r.modality = str("MR", "mr", "Mr", "CT", "ct", "PT", "-", "-")
		if k := rng.IntN(5); k > 0 {
			v := []float64{0, 1, 2.5, 2.5, 5}[k]
			r.thickness = &v
		}
		r.maker = str("GE", "ge", "SIEMENS", "Ägfa", "agfa", "-")
		r.acquired = str("20240101120000", "20240101120000.5", "20231231235959", "-")
		r.ae = str("", "", "AE1", "AE2", "ae1", "-")
		out = append(out, r)
	}
	return out
}

// sortKeyOf returns the value a row sorts by for a field, as the reference
// reads it: folded text for Modality, empty calling_ae as absent.
func sortKeyOf(r orderRow, field string) any {
	switch field {
	case "Modality":
		if r.modality != nil {
			return Fold(*r.modality)
		}
	case "SliceThickness":
		if r.thickness != nil {
			return *r.thickness
		}
	case "Manufacturer":
		if r.maker != nil {
			return *r.maker
		}
	case "AcquisitionDateTime":
		if r.acquired != nil {
			return *r.acquired
		}
	case "calling_ae":
		if r.ae != nil && *r.ae != "" {
			return *r.ae
		}
	}
	return nil
}

// referenceOrder sorts the rows in Go: each key in its direction, an absent
// value last either way, then the id the first key's way.
func referenceOrder(rows []orderRow, o []OrderField) []int64 {
	sorted := slices.Clone(rows)
	slices.SortFunc(sorted, func(a, b orderRow) int {
		for _, f := range o {
			x, y := sortKeyOf(a, FieldString(f.Field)), sortKeyOf(b, FieldString(f.Field))
			switch {
			case x == nil && y == nil:
				continue
			case x == nil:
				return 1
			case y == nil:
				return -1
			}
			c := 0
			if xs, ok := x.(string); ok {
				c = strings.Compare(xs, y.(string))
			} else if xf, yf := x.(float64), y.(float64); xf != yf {
				c = 1
				if xf < yf {
					c = -1
				}
			}
			if f.Descending {
				c = -c
			}
			if c != 0 {
				return c
			}
		}
		if len(o) > 0 && o[0].Descending {
			return int(b.id - a.id)
		}
		return int(a.id - b.id)
	})
	ids := make([]int64, len(sorted))
	for i, r := range sorted {
		ids[i] = r.id
	}
	return ids
}

// walkOrders are the orders the walk checks: each field alone both ways,
// then pairs and triples mixing directions, nulls and ties, and none.
var walkOrders = []string{
	"", "Modality", "Modality desc", "SliceThickness", "SliceThickness desc", "Manufacturer", "Manufacturer desc",
	"AcquisitionDateTime", "AcquisitionDateTime desc", "calling_ae", "calling_ae desc",
	"Modality, SliceThickness desc", "SliceThickness desc, Modality", "calling_ae desc, Manufacturer",
	"AcquisitionDateTime, calling_ae", "Modality desc, SliceThickness, Manufacturer desc",
	"calling_ae, AcquisitionDateTime desc, Modality", "Manufacturer, SliceThickness, calling_ae desc",
}

// fillOrder creates and fills the walk's table.
func fillOrder(t *testing.T, db *sql.DB, d Dialect, text string, rows []orderRow) {
	t.Helper()
	if _, err := db.Exec(`CREATE TABLE order_search (row_id INTEGER PRIMARY KEY, study_id INTEGER, modality` + text +
		`, modality_folded` + text + `, thickness DOUBLE PRECISION, maker` + text + `, acquired` + text + `, calling_ae` + text + `)`); err != nil {
		t.Fatal(err)
	}
	ph := make([]string, 7)
	for i := range ph {
		ph[i] = d.Placeholder(i + 1)
	}
	insert := `INSERT INTO order_search (row_id, modality, modality_folded, thickness, maker, acquired, calling_ae) VALUES (` + strings.Join(ph, ", ") + `)` // #nosec G202 -- the test's names and placeholders.
	for _, r := range rows {
		var folded *string
		if r.modality != nil {
			f := Fold(*r.modality)
			folded = &f
		}
		if _, err := db.Exec(insert, r.id, r.modality, folded, r.thickness, r.maker, r.acquired, r.ae); err != nil {
			t.Fatal(err)
		}
	}
}

// walk reads every page of an ordered search of the table, page rows at a
// time, each page started by the keyset condition after the last row read,
// and returns the ids in the order read.
func walk(t *testing.T, db *sql.DB, d Dialect, s Sort, page, most int) []int64 {
	t.Helper()
	var out []int64
	var last []any
	var lastID int64
	for len(out) <= most {
		var args []any
		where := "1 = 1"
		if last != nil {
			var err error
			if where, err = s.After(last, lastID, func(v any) string { args = append(args, v); return d.Placeholder(len(args)) }); err != nil {
				t.Fatal(err)
			}
		}
		q := "SELECT " + strings.Join(append([]string{s.ID}, s.Values()...), ", ") + " FROM order_search t0 WHERE " + where +
			" ORDER BY " + s.OrderBy() + " LIMIT " + strconv.Itoa(page) // #nosec G202 -- the compiled order's text: registry names and placeholders.
		rows, err := db.Query(q, args...)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		n := 0
		for rows.Next() {
			vals := make([]any, len(s.Keys))
			dest := []any{&lastID}
			for i := range vals {
				dest = append(dest, &vals[i])
			}
			if err := rows.Scan(dest...); err != nil {
				t.Fatal(err)
			}
			out = append(out, lastID)
			last = vals
			n++
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
		if n < page {
			return out
		}
	}
	t.Fatalf("the walk read more than %d rows: it repeats", most)
	return nil
}

// checkWalks walks every order with pages of 1, 2 and 7 rows, and the whole
// list in one page, and compares each with the reference sort: no row is
// read twice, none is lost, and the order is the reference's.
func checkWalks(t *testing.T, db *sql.DB, d Dialect, rows []orderRow) {
	r := orderRegistry(t)
	for _, text := range walkOrders {
		o, err := ParseOrder(text)
		if err != nil {
			t.Fatal(err)
		}
		s, err := r.Sort(o, LevelSeries, "t0")
		if err != nil {
			t.Fatal(err)
		}
		want := referenceOrder(rows, o)
		for _, page := range []int{1, 2, 7, len(rows) + 1} {
			if got := walk(t, db, d, s, page, len(rows)); !slices.Equal(got, want) {
				t.Errorf("order %q by pages of %d:\n got %v\nwant %v", text, page, got, want)
			}
		}
	}
}

// TestSQLiteSortWalk guards the compiled order and keyset condition against
// SQLite itself (modernc, BINARY text): a walk by pages equals a sort in Go
// with absent values last and ties broken by id.
func TestSQLiteSortWalk(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	rows := orderRows()
	fillOrder(t, db, SQLite, " TEXT", rows)
	checkWalks(t, db, SQLite, rows)
}

// TestPostgresSortWalk is the same check against Postgres (COLLATE "C"
// text, whose default puts NULL first when descending), in a schema of its
// own dropped after, when NOPACS_TEST_POSTGRES names a server.
func TestPostgresSortWalk(t *testing.T) {
	dsn := os.Getenv("NOPACS_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("NOPACS_TEST_POSTGRES is not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	name := "order_test_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if _, err := db.Exec(`CREATE SCHEMA ` + name); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = db.Exec(`DROP SCHEMA ` + name + ` CASCADE`) }()
	if _, err := db.Exec(`SET search_path TO ` + name); err != nil {
		t.Fatal(err)
	}
	rows := orderRows()
	fillOrder(t, db, Postgres, ` TEXT COLLATE "C"`, rows)
	checkWalks(t, db, Postgres, rows)
}
