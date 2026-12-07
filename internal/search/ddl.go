// SPDX-License-Identifier: Apache-2.0

package search

import (
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/query"
)

// Dialect names a database the search tables are made in.
type Dialect int

// The databases.
const (
	// Postgres is PostgreSQL with pg_trgm.
	Postgres Dialect = iota + 1
	// SQLite is SQLite with FTS5 and its trigram tokenizer.
	SQLite
)

// HiddenPrefix begins the name of the table a delete moves a search table's
// rows to, under the correction's id (the catalog's own hidden_ tables).
const HiddenPrefix = "hidden_"

// Tables returns the names of the tables that hold a series' search values:
// the series' row table, then the values table of each multi-valued
// attribute, then the table of the tenant's extra attributes (ExtraTable).
// A delete hides, an undo restores, and a purge removes, the rows of each of
// them by series_id.
func Tables() []string {
	out := []string{SeriesTable}
	for _, a := range attributes {
		if a.Multi {
			out = append(out, a.Values())
		}
	}
	return append(out, ExtraTable)
}

// OrderIndex is an index that gives the rows of a level in the order of one
// field and then the row's id, read forward or backward: a search sorted by
// that field alone, with no condition or one on that field only, walks it,
// and a page costs the same whatever the tenant's size.
type OrderIndex struct {
	// Field is the field, as query.FieldString writes it.
	Field string
	// Level is the level whose rows the index orders: the field's column
	// at that level (a field may be held at several).
	Level query.Level
	// Table is the table the index is on, and Name the index's name on
	// Postgres.
	Table, Name string
	// Column is the column the index begins with: the column the field
	// sorts by (its folded column when it has one).
	Column string
	// Key is the row's id the index ends with.
	Key string
	// Unique says no two rows hold the same value: a unique index orders
	// the rows by the column alone, which is their order by the column and
	// then the id.
	Unique bool
	// Held says every row holds a value (a column NOT NULL that keeps no
	// absent value as empty text): a walk has no rows without one to read,
	// and a condition of no value would read the table whole on SQLite,
	// which does not know it holds for no row.
	Held bool
	// Rebuilt says the tenant schema's order migration (OrderDDL) made the
	// index again on Postgres as (Column, Key): a Postgres btree on Column
	// alone keeps the rows of one value in no order of id. SQLite's index on
	// a column ends with the rowid, which is Key, so it serves as it is.
	Rebuilt bool
}

// OrderIndexes returns the indexes that give a level's rows in the order of
// one field: every single-valued attribute of the series' row (by its folded
// column when it has one), the catalog's study date, calling and called AE
// titles, study label, Study Instance UID and patient label, and the
// catalog's created moment of each patient, study and series. A field not listed
// sorts only a search that matches a bounded number of rows (the database
// sorts them): an attribute with several values has no single value to sort
// by, and the series' label and UID are read through the view's join, which
// an index of the search table cannot order. The series' created is read
// through that join too, but its index is the catalog's (created, id): its
// column breaks ties by the catalog's id the view holds (catalog_id,
// query.Column.JoinKey), and a walk of the index is joined to the search
// row by its key. Every series' search row has its catalog row (the
// catalog writes, hides and removes both in one transaction), so the
// series' created is held as the catalog holds it, NOT NULL.
func OrderIndexes() []OrderIndex {
	out := []OrderIndex{
		{Field: "patient.label", Level: query.LevelPatient, Table: "patients", Name: "patients_folded_key", Column: "folded", Key: "id", Unique: true, Held: true},
		{Field: "patient.created", Level: query.LevelPatient, Table: "patients", Name: "patients_by_created", Column: "created", Key: "id", Held: true},
		{Field: "study.date", Level: query.LevelStudy, Table: "studies", Name: "studies_by_study_date", Column: "study_date", Key: "id"},
		{Field: "calling_ae", Level: query.LevelStudy, Table: "studies", Name: "studies_by_calling_ae", Column: "calling_ae", Key: "id"},
		{Field: "called_ae", Level: query.LevelStudy, Table: "studies", Name: "studies_by_called_ae", Column: "called_ae", Key: "id"},
		{Field: "study.label", Level: query.LevelStudy, Table: "studies", Name: "studies_by_folded_label", Column: "folded", Key: "id", Rebuilt: true, Held: true},
		{Field: "study.study_uid", Level: query.LevelStudy, Table: "studies", Name: "studies_study_uid_key", Column: "study_uid", Key: "id", Unique: true, Held: true},
		{Field: "study.created", Level: query.LevelStudy, Table: "studies", Name: "studies_by_created", Column: "created", Key: "id", Held: true},
		{Field: "series.created", Level: query.LevelSeries, Table: "series", Name: "series_by_created", Column: "created", Key: "id", Held: true},
	}
	for _, a := range singles() {
		col := a.Column()
		if a.Folded {
			col = a.FoldedColumn()
		}
		out = append(out, OrderIndex{Field: a.Keyword, Level: query.LevelSeries, Table: SeriesTable, Name: SeriesTable + "_" + col, Column: col,
			Key: "series_id", Rebuilt: true})
	}
	return out
}

// IndexOrder returns the index that gives the rows of a level in the order
// of a field, written as query.FieldString writes it, and whether it has
// one: a field held at several levels has an index, or none, at each.
func IndexOrder(field string, level query.Level) (OrderIndex, bool) {
	for _, o := range OrderIndexes() {
		if o.Field == field && o.Level == level {
			return o, true
		}
	}
	return OrderIndex{}, false
}

// OrderDDL returns the text of the tenant schema's order migration for one
// database: in both, every text a series' row (and its hidden copy) keeps
// longer than MaxText bytes is cut as Cap cuts it (capTexts), so a row
// written before the cut sorts and resumes as a new one does; the series'
// view is made again with the catalog's created (seriesView); on Postgres
// each index OrderIndexes marks Rebuilt is made again as (column, id), under
// its own name, so a search sorted by its field walks it in either direction
// without a sort; on SQLite no index changes, since every index there
// already ends with the rowid, and the file says so. It is
// what migrations/tenant/0002_search_order.sql holds, and a test of each
// driver compares the two.
func OrderDDL(d Dialect) string {
	var b strings.Builder
	b.WriteString("-- A text a search row keeps whole is cut to " + strconv.Itoa(MaxText) + " bytes at the start of a UTF-8 character, as\n")
	b.WriteString("-- the archive now writes it: a longer value is not one the standard allows, and kept whole\n")
	b.WriteString("-- it would pass the bound of the page token of every search sorted by its field.\n")
	for _, table := range []string{SeriesTable, HiddenPrefix + SeriesTable} {
		b.WriteString(capTexts(d, table))
	}
	b.WriteString("--\n")
	b.WriteString("-- A search of series reads the moment each was first archived through its view, so a search\n")
	b.WriteString("-- sorted by it walks the catalog's series_by_created and joins the series' row by its key.\n")
	b.WriteString("DROP VIEW " + SeriesView + ";\n")
	b.WriteString(seriesView(d, true))
	b.WriteString("--\n")
	b.WriteString("-- The indexes a search sorted by one field walks: each gives the rows in the order of the\n")
	b.WriteString("-- field's column and then the row's id, read forward for an ascending order and backward\n")
	b.WriteString("-- for a descending one, so a page costs the same whatever the tenant's size.\n")
	if d != Postgres {
		b.WriteString("--\n")
		b.WriteString("-- SQLite needs none made: an index on a column ends with the rowid, which is the row's id\n")
		b.WriteString("-- (series_search.series_id, studies.id, patients.id), so the indexes of the baseline serve.\n")
		return b.String()
	}
	b.WriteString("--\n")
	b.WriteString("-- A Postgres btree on the column alone keeps the rows of one value in no order of id, so\n")
	b.WriteString("-- each is made again as (column, id) under its own name; it serves every comparison the\n")
	b.WriteString("-- one-column index served.\n")
	for _, o := range OrderIndexes() {
		if !o.Rebuilt {
			continue
		}
		b.WriteString("DROP INDEX " + o.Name + ";\n")
		b.WriteString("CREATE INDEX " + o.Name + " ON " + o.Table + " (" + o.Column + ", " + o.Key + ");\n")
	}
	return b.String()
}

// capTexts returns the statement that cuts every text column of a series'
// row in table (each single-valued text attribute's exact and folded
// columns) longer than MaxText bytes as Cap does: to MaxText bytes, moved
// back over at most three continuation bytes (10xxxxxx) so the cut falls at
// the start of a character. One statement, so the table is read once.
func capTexts(d Dialect, table string) string {
	var cols []string
	for _, a := range singles() {
		if a.Type == query.TypeNumber || a.Type == query.TypeDate || a.Type == query.TypeTime || a.Type == query.TypeDateTime {
			continue
		}
		cols = append(cols, a.Column())
		if a.Folded {
			cols = append(cols, a.FoldedColumn())
		}
	}
	n := strconv.Itoa(MaxText)
	var set, where []string
	for _, c := range cols {
		var bytes, length, cut string
		if d == Postgres {
			bytes = "convert_to(" + c + ", 'UTF8')"
			length = "octet_length(" + c + ")"
			// get_byte counts from 0: byte i+1 of the value.
			starts := func(i int) string { return "get_byte(" + bytes + ", " + strconv.Itoa(i) + ") NOT BETWEEN 128 AND 191" }
			cut = "convert_from(substring(" + bytes + " FROM 1 FOR " + cutAt(starts) + "), 'UTF8')"
		} else {
			bytes = "CAST(" + c + " AS BLOB)"
			length = "length(" + bytes + ")"
			// substr counts from 1: byte i+1 of the value is at i+1.
			starts := func(i int) string {
				return "hex(substr(" + bytes + ", " + strconv.Itoa(i+1) + ", 1)) NOT BETWEEN '80' AND 'BF'"
			}
			cut = "CAST(substr(" + bytes + ", 1, " + cutAt(starts) + ") AS TEXT)"
		}
		set = append(set, c+" = CASE WHEN "+length+" > "+n+" THEN "+cut+" ELSE "+c+" END")
		where = append(where, length+" > "+n)
	}
	return "UPDATE " + table + " SET\n    " + strings.Join(set, ",\n    ") + "\n  WHERE " + strings.Join(where, "\n     OR ") + ";\n"
}

// cutAt returns the SQL of the length Cap keeps of a value longer than
// MaxText: MaxText when the byte after it starts a character, else one less
// for each continuation byte before it, at most three. starts(i) is the SQL
// that holds when the value's byte at offset i (from 0) starts a character.
func cutAt(starts func(i int) string) string {
	return "CASE WHEN " + starts(MaxText) + " THEN " + strconv.Itoa(MaxText) +
		" WHEN " + starts(MaxText-1) + " THEN " + strconv.Itoa(MaxText-1) +
		" WHEN " + starts(MaxText-2) + " THEN " + strconv.Itoa(MaxText-2) +
		" ELSE " + strconv.Itoa(MaxText-3) + " END"
}

// seriesView returns the statement that makes SeriesView: the series' row
// with the series' UID and labels and its study and patient from the
// catalog, and with created the moment the catalog first archived the
// series and catalog_id the catalog's id of the series (series_id through
// the join, what a sort by created breaks ties by), which the tenant
// schema's order migration adds (OrderDDL). The columns are those the
// baseline's view holds, in its order, the two added after them all.
func seriesView(d Dialect, created bool) string {
	var cols []string
	for _, def := range columnDefs(d) {
		cols = append(cols, "ss."+strings.Fields(def)[0])
	}
	last := strings.Join(cols, ", ")
	if created {
		last += ", s.created AS created, s.id AS catalog_id"
	}
	return "CREATE VIEW " + SeriesView + " AS SELECT ss.series_id, s.study_id AS parent_study_id, se.patient_id AS parent_patient_id, s.series_uid AS series_uid,\n" +
		"    s.label AS label, s.folded AS label_folded,\n" +
		"    " + last + "\n" +
		"    FROM " + SeriesTable + " AS ss LEFT JOIN series AS s ON s.id = ss.series_id LEFT JOIN studies AS se ON se.id = s.study_id;\n"
}

// sqlType returns the column type of an attribute's exact column.
func sqlType(d Dialect, t query.ColumnType) string {
	switch {
	case t == query.TypeNumber && d == Postgres:
		return "double precision"
	case t == query.TypeNumber:
		return "REAL"
	case d == Postgres:
		return `text COLLATE "C"`
	}
	return "TEXT"
}

// columnDefs returns the definitions of the series row's columns after its
// key: the source and each single-valued attribute's columns.
func columnDefs(d Dialect) []string {
	src := "source_uid TEXT NOT NULL"
	if d == Postgres {
		src = `source_uid text COLLATE "C" NOT NULL`
	}
	defs := []string{src}
	for _, a := range attributes {
		if a.Multi {
			continue
		}
		defs = append(defs, a.Column()+" "+sqlType(d, a.Type))
		if a.Folded {
			defs = append(defs, a.FoldedColumn()+" "+sqlType(d, query.TypeText))
		}
	}
	return defs
}

// DDL returns the statements that make the search tables, their indexes and
// what keeps them whole, for one database: the series' row table and the
// values table of each multi-valued attribute, a btree index on each exact
// and each folded column, the trigram index of each declared attribute, the
// view searches read, the tables a delete hides rows into, and the list of
// attributes with whether each is ready to search. The text is what the
// tenant schema's migration holds; a test makes the tables from it and
// compares them with the registry, so an attribute added to the registry
// without its migration fails there.
func DDL(d Dialect) string {
	var b strings.Builder
	w := func(format string, args ...string) {
		s := format
		for _, a := range args {
			s = strings.Replace(s, "%s", a, 1)
		}
		b.WriteString(s)
		b.WriteString("\n")
	}
	w("-- The search tables: what a search over a tenant's series reads, kept in step with the")
	w("-- catalog by the transactions that write it. A series' row holds one typed column for each")
	w("-- attribute a search can name (its exact value and, for text, its folded value, made in Go")
	w("-- by the function a condition's values are folded with), a btree index on each, and a")
	w("-- trigram index on the text a search may look inside. An attribute with several values")
	w("-- holds a row for each in a table of its own. Studies and patients are searched in the")
	w("-- catalog's own tables.")
	w("--")
	w("-- Adding an attribute means: ADD COLUMN (and its folded column), its index, a row in")
	w("-- search_attributes in state 'building', the backfill job that fills the column for the")
	w("-- series already archived (which sets the row 'ready'), then ANALYZE.")
	w("")
	key, ints, strict, keyCol := "series_id INTEGER NOT NULL PRIMARY KEY", "INTEGER", ") STRICT;", "series_id INTEGER NOT NULL"
	if d == Postgres {
		key, ints, strict, keyCol = "series_id bigint NOT NULL PRIMARY KEY", "bigint", ");", "series_id bigint NOT NULL"
	}
	w("CREATE TABLE %s (", SeriesTable)
	w("    %s,", key)
	defs := columnDefs(d)
	for i, def := range defs {
		sep := ","
		if i == len(defs)-1 {
			sep = ""
		}
		w("    %s%s", def, sep)
	}
	w("%s", strict)
	w("")
	for _, a := range attributes {
		if a.Multi {
			continue
		}
		w("CREATE INDEX %s ON %s (%s);", SeriesTable+"_"+a.Column(), SeriesTable, a.Column())
		if a.Folded {
			w("CREATE INDEX %s ON %s (%s);", SeriesTable+"_"+a.FoldedColumn(), SeriesTable, a.FoldedColumn())
		}
	}
	w("")
	w("-- A values table keeps each value's place among the attribute's values and, for a")
	w("-- person's name, the component group the row holds (0 alphabetic, 1 ideographic,")
	w("-- 2 phonetic), so a reader gets the values back in the order the file wrote them and")
	w("-- each name whole.")
	for _, a := range attributes {
		if !a.Multi {
			continue
		}
		w("CREATE TABLE %s (", a.Values())
		w("    %s,", keyCol)
		w("    %s %s NOT NULL,", PlaceColumn, ints)
		w("    %s %s NOT NULL,", GroupColumn, ints)
		w("    %s %s,", a.Column(), sqlType(d, query.TypeText))
		w("    %s %s", a.FoldedColumn(), sqlType(d, query.TypeText))
		w("%s", strict)
		w("CREATE INDEX %s ON %s (%s);", a.Values()+"_by_series", a.Values(), "series_id, "+PlaceColumn+", "+GroupColumn)
		w("CREATE INDEX %s ON %s (%s);", a.Values()+"_by_value", a.Values(), a.Column())
		w("CREATE INDEX %s ON %s (%s);", a.Values()+"_by_folded", a.Values(), a.FoldedColumn())
		w("")
	}
	switch d {
	case Postgres:
		w("DO $$")
		w("DECLARE ns text;")
		w("BEGIN")
		w("    CREATE EXTENSION IF NOT EXISTS pg_trgm;")
		w("    SELECT n.nspname INTO ns FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'pg_trgm';")
		for _, a := range attributes {
			if a.Trigram {
				w("    EXECUTE format('CREATE INDEX %s ON %s USING gin (%s %I.gin_trgm_ops)', ns);",
					a.TrigramName(), SeriesTable, a.FoldedColumn())
			}
		}
		w("END $$;")
	case SQLite:
		var ins, del, upd []string
		for _, a := range attributes {
			if !a.Trigram {
				continue
			}
			t, c := a.TrigramName(), a.FoldedColumn()
			w("CREATE VIRTUAL TABLE %s USING fts5(%s, content='%s', content_rowid='series_id', tokenize='trigram');", t, c, SeriesTable)
			ins = append(ins, "    INSERT INTO "+t+"(rowid, "+c+") VALUES (new.series_id, new."+c+");")
			del = append(del, "    INSERT INTO "+t+"("+t+", rowid, "+c+") VALUES ('delete', old.series_id, old."+c+");")
		}
		upd = append(upd, del...)
		upd = append(upd, ins...)
		w("")
		w("-- The trigram tables are external-content tables over the series' row: a trigger keeps")
		w("-- each in step with every write, whoever makes it.")
		w("CREATE TRIGGER %s_after_insert AFTER INSERT ON %s BEGIN", SeriesTable, SeriesTable)
		w("%s", strings.Join(ins, "\n"))
		w("END;")
		w("CREATE TRIGGER %s_after_delete AFTER DELETE ON %s BEGIN", SeriesTable, SeriesTable)
		w("%s", strings.Join(del, "\n"))
		w("END;")
		w("CREATE TRIGGER %s_after_update AFTER UPDATE ON %s BEGIN", SeriesTable, SeriesTable)
		w("%s", strings.Join(upd, "\n"))
		w("END;")
	}
	w("")
	w("-- What a search over series reads: the series' row with the study and patient the")
	w("-- catalog holds it under now, so a move or a merge changes no row of the search table.")
	w("-- Both joins are on a primary key and a search that names neither column does not")
	w("-- make them.")
	b.WriteString(seriesView(d, false))
	w("")
	w("CREATE INDEX studies_by_calling_ae ON studies (calling_ae, id);")
	w("CREATE INDEX studies_by_called_ae ON studies (called_ae, id);")
	w("")
	w("-- A label is searched exactly, folded, by a prefix or by a pattern that starts with a")
	w("-- literal, at any level: the catalog's own label indexes begin with the parent's label,")
	w("-- so each level's label and folded label have one of their own.")
	w("CREATE INDEX patients_by_exact_label ON patients (label);")
	w("CREATE INDEX studies_by_exact_label ON studies (label);")
	w("CREATE INDEX studies_by_folded_label ON studies (folded);")
	w("CREATE INDEX series_by_exact_label ON series (label);")
	w("CREATE INDEX series_by_folded_label ON series (folded);")
	w("")
	hidden := func(table string, def []string) {
		w("CREATE TABLE %s (", HiddenPrefix+table)
		if d == Postgres {
			w(`    correction_id text COLLATE "C" NOT NULL,`)
		} else {
			w("    correction_id TEXT NOT NULL,")
		}
		for i, c := range def {
			sep := ","
			if i == len(def)-1 {
				sep = ""
			}
			w("    %s%s", c, sep)
		}
		w("%s", strict)
		w("CREATE INDEX %s ON %s (correction_id, series_id);", HiddenPrefix+table+"_by_correction", HiddenPrefix+table)
	}
	hidden(SeriesTable, append([]string{"series_id " + ints + " NOT NULL"}, defs...))
	for _, a := range attributes {
		if a.Multi {
			hidden(a.Values(), []string{"series_id " + ints + " NOT NULL", PlaceColumn + " " + ints + " NOT NULL", GroupColumn + " " + ints + " NOT NULL",
				a.Column() + " " + sqlType(d, query.TypeText), a.FoldedColumn() + " " + sqlType(d, query.TypeText)})
		}
	}
	w("")
	w("-- The edits a correction made to a series' row, as the row was before, so an undo")
	w("-- gives the values back.")
	if d == Postgres {
		w("CREATE TABLE correction_search (correction_id text COLLATE \"C\" NOT NULL, series_uid text COLLATE \"C\" NOT NULL, prior text NOT NULL, PRIMARY KEY (correction_id, series_uid));")
	} else {
		w("CREATE TABLE correction_search (correction_id TEXT NOT NULL, series_uid TEXT NOT NULL, prior TEXT NOT NULL, PRIMARY KEY (correction_id, series_uid)) STRICT, WITHOUT ROWID;")
	}
	w("")
	w("-- Each attribute a search can name, and whether its column is filled for every series: a")
	w("-- search on an attribute still being filled is refused, since it would answer from a")
	w("-- part of the series. A tenant with no series has every attribute ready.")
	if d == Postgres {
		w(`CREATE TABLE search_attributes (field text COLLATE "C" NOT NULL PRIMARY KEY, state text COLLATE "C" NOT NULL CHECK (state IN ('ready', 'building')));`)
	} else {
		w("CREATE TABLE search_attributes (field TEXT NOT NULL PRIMARY KEY, state TEXT NOT NULL CHECK (state IN ('ready', 'building'))) STRICT, WITHOUT ROWID;")
	}
	for _, a := range attributes {
		w("INSERT INTO search_attributes (field, state) SELECT '%s', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;", a.Keyword)
	}
	return b.String()
}
