// SPDX-License-Identifier: Apache-2.0

package search

import (
	"strings"

	"github.com/amrshadid/nopacs/internal/query"
)

// The statements that write instances' rows, in the "?" placeholders every
// SQL driver of this repository's transactions takes. Like the series'
// statements they hold only names that are constants of this package and
// placeholders; every value is a parameter. Each writes many instances at
// once: an archive commit writes up to a thousand, and a statement for each
// would cost a round trip each on a database reached over a network.

// InstanceBatch is the most instances one statement of InstanceUpsertSQL
// writes: ten parameters each, far below the bound of either database
// (32,766 on SQLite, 65,535 on Postgres), and few enough that the
// statement's text, which holds a place for each, stays short.
const InstanceBatch = 100

// ValueBatch is the most rows one statement of InsertInstanceValuesSQL
// writes, five parameters each.
const ValueBatch = 400

// instanceSingles are the attributes held in an instance's row, in column
// order.
func instanceSingles() []Attribute {
	var out []Attribute
	for _, a := range instanceAttributes {
		if !a.Multi {
			out = append(out, a)
		}
	}
	return out
}

// instanceColumns returns the columns the instance statements write after
// series_id and sop_instance_uid, in the order InstanceArgs gives their
// values.
func instanceColumns() []string {
	var cols []string
	for _, a := range instanceSingles() {
		cols = append(cols, a.Column())
		if a.Folded {
			cols = append(cols, a.FoldedColumn())
		}
	}
	return cols
}

// InstanceUpsertSQL returns the statement that writes the rows of n
// instances, taking the values InstanceArgs gives for each in turn, and
// answers each row's id and SOP Instance UID (InstanceKey,
// sop_instance_uid), in no order. A row the instance already has takes the
// values given whatever it held: an instance's row is always read from the
// instance's own current line, so the last write is the true one, and a
// row the catalog no longer lists, which no path leaves, is taken over
// rather than refusing the archive.
func InstanceUpsertSQL(n int) string {
	cols := append([]string{"series_id", "sop_instance_uid"}, instanceColumns()...)
	set := make([]string, 0, len(cols)-1)
	for _, c := range cols {
		if c != "sop_instance_uid" {
			set = append(set, c+" = excluded."+c)
		}
	}
	return instanceInsert(cols, n) + " ON CONFLICT (sop_instance_uid) DO UPDATE SET " + strings.Join(set, ", ") +
		" RETURNING " + InstanceKey + ", sop_instance_uid"
}

// InstanceInsertSQL is InstanceUpsertSQL for instances the archive adds,
// which hold no row yet: a row an instance already has is left as it is
// and not answered, so the caller writes those few as InstanceUpsertSQL
// does, and the rows answered, new, have no values to remove first.
func InstanceInsertSQL(n int) string {
	cols := append([]string{"series_id", "sop_instance_uid"}, instanceColumns()...)
	return instanceInsert(cols, n) + " ON CONFLICT (sop_instance_uid) DO NOTHING RETURNING " + InstanceKey + ", sop_instance_uid"
}

// instanceInsert returns the INSERT of n rows of cols into InstanceTable.
func instanceInsert(cols []string, n int) string {
	one := "(" + strings.TrimSuffix(strings.Repeat("?, ", len(cols)), ", ") + ")"
	return "INSERT INTO " + InstanceTable + " (" + strings.Join(cols, ", ") + ") VALUES " +
		strings.TrimSuffix(strings.Repeat(one+", ", n), ", ")
}

// InstanceArgs returns the values InstanceUpsertSQL takes for one instance:
// its series' id, its SOP Instance UID, then each attribute's value, a
// missing one NULL, a text followed by its folded form when the attribute
// has one, each cut to MaxText bytes as the series' row is.
func InstanceArgs(seriesID int64, sopInstanceUID string, r InstanceRow) []any {
	r = r.Normal()
	args := []any{seriesID, sopInstanceUID}
	for i, a := range instanceAttributes {
		if a.Multi {
			continue
		}
		c := r.Cells[i]
		switch {
		case a.Type == query.TypeNumber:
			if c.Number == nil {
				args = append(args, nil)
			} else {
				args = append(args, *c.Number)
			}
		case len(c.Texts) == 0:
			args = append(args, nil)
			if a.Folded {
				args = append(args, nil)
			}
		default:
			args = append(args, Cap(c.Texts[0]))
			if a.Folded {
				args = append(args, Cap(query.Fold(c.Texts[0])))
			}
		}
	}
	return args
}

// InstanceValues returns the rows the instance values tables hold for an
// instance's row: one for each value of each multi-valued attribute that is
// not empty, with its place, as Values gives a series' (Value.Table is the
// instance values table; InsertArgs takes the instance row's id).
func InstanceValues(r InstanceRow) []Value {
	return valuesOf(instanceAttributes, r.Normal().Cells)
}

// InstanceValueTables returns the names of the instance values tables, one
// for each multi-valued attribute of an instance's row, in column order.
func InstanceValueTables() []string {
	var out []string
	for _, a := range instanceAttributes {
		if a.Multi {
			out = append(out, a.Values())
		}
	}
	return out
}

// InsertInstanceValuesSQL returns the statement that writes n rows of the
// values table of v (each row's table is the same), taking the values
// InsertArgs gives for each in turn.
func InsertInstanceValuesSQL(v Value, n int) string {
	return "INSERT INTO " + v.Table + " (" + InstanceKey + ", " + PlaceColumn + ", " + GroupColumn + ", " + v.Column + ", " + v.Folded + ") VALUES " +
		strings.TrimSuffix(strings.Repeat("(?, ?, ?, ?, ?), ", n), ", ")
}

// DeleteInstanceValuesSQL returns one statement for each instance values
// table, each removing the rows of n instances, taking their row ids.
func DeleteInstanceValuesSQL(n int) []string {
	in := InstanceKey + " IN (" + strings.TrimSuffix(strings.Repeat("?, ", n), ", ") + ")"
	var out []string
	for _, t := range InstanceValueTables() {
		out = append(out, "DELETE FROM "+t+" WHERE "+in)
	}
	return out
}

// InstanceTables returns the names of the tables that hold instances'
// search values, each values table first and the instances' rows last: the
// order a delete hides them in, since a values table is reached through the
// rows' ids (InstanceScope).
func InstanceTables() []string {
	return append(InstanceValueTables(), InstanceTable)
}

// InstanceScope returns the condition that selects the rows of table, one
// of InstanceTables, that belong to the instances whose rows where selects
// in InstanceTable: where itself for InstanceTable, the rows reached by
// their ids for a values table. where is a condition on InstanceTable's
// columns, a constant of the caller, its values parameters.
func InstanceScope(table, where string) string {
	if table == InstanceTable {
		return where
	}
	return InstanceKey + " IN (SELECT " + InstanceKey + " FROM " + InstanceTable + " WHERE " + where + ")"
}
