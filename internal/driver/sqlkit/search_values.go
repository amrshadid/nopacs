// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// levelRank is a level's place from the top: patient 0, study 1, series 2,
// instance 3, and -1 for any other.
func levelRank(l query.Level) int {
	switch l {
	case query.LevelPatient:
		return 0
	case query.LevelStudy:
		return 1
	case query.LevelSeries:
		return 2
	case query.LevelInstance:
		return 3
	}
	return -1
}

// wantedField is a search field a caller asked the values of.
type wantedField struct {
	name string
	col  query.Column
}

// wantedFields checks the fields asked: each must be a field of the search
// tables, held at the rows' level or above it. A field named twice is read
// once.
func wantedFields(level query.Level, fields []string) ([]wantedField, error) {
	var out []wantedField
	seen := map[string]bool{}
	for _, text := range fields {
		f, err := query.ParseField(text)
		if err != nil {
			return nil, fault.Wrap(fault.Invalid, err, "fields: "+err.Error())
		}
		name := query.FieldString(f)
		col, ok := search.Registry().ColumnNear(f, level)
		if !ok {
			return nil, fault.New(fault.Invalid, "fields: "+name+" is not a search field")
		}
		if levelRank(col.Level) > levelRank(level) {
			return nil, fault.New(fault.Invalid, "fields: "+name+" is held at level "+string(col.Level)+", below "+string(level))
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, wantedField{name: name, col: col})
		}
	}
	return out, nil
}

// values reads the values the search tables hold of the fields asked, for
// the rows of a page: keys are their ids at level, in the page's order, and
// the answer holds one entry for each. A series' fields of its study or
// patient are read from that row, once for every series that shares it. With
// hide, a series' fields of its study are left out when the study is
// archived as received (a series archived de-identified may sit in a study
// whose date and AE titles were read from another series' original file), as
// the catalog withholds a study's values.
func (r SearchReader[T]) values(ctx context.Context, level query.Level, keys []int64, fields []string, hide bool) ([]tenant.SearchValues, error) {
	want, err := wantedFields(level, fields)
	if err != nil {
		return nil, err
	}
	out := make([]tenant.SearchValues, len(keys))
	for i := range out {
		out[i] = tenant.SearchValues{}
	}
	if len(keys) == 0 || len(want) == 0 {
		return out, nil
	}
	owners, err := r.ancestors(ctx, level, keys)
	if err != nil {
		return nil, err
	}
	for _, lv := range []query.Level{query.LevelPatient, query.LevelStudy, query.LevelSeries, query.LevelInstance} {
		var here []wantedField
		for _, w := range want {
			if w.col.Level == lv {
				here = append(here, w)
			}
		}
		if len(here) == 0 {
			continue
		}
		ids := slices.Clone(owners[lv])
		slices.Sort(ids)
		ids = slices.Compact(ids)
		if hide && lv == query.LevelStudy {
			if ids, err = r.notAsReceived(ctx, ids); err != nil {
				return nil, err
			}
		}
		found, err := r.valuesAt(ctx, lv, ids, here)
		if err != nil {
			return nil, err
		}
		for i, id := range owners[lv] {
			for field, vals := range found[id] {
				out[i][field] = vals
			}
		}
	}
	return out, nil
}

// notAsReceived returns the studies among ids that are not archived as
// received.
func (r SearchReader[T]) notAsReceived(ctx context.Context, ids []int64) ([]int64, error) {
	ids = slices.DeleteFunc(slices.Clone(ids), func(id int64) bool { return id == 0 })
	if len(ids) == 0 {
		return nil, nil
	}
	list, err := r.SQL.IDs(ids)
	if err != nil {
		return nil, err
	}
	b := &builder{c: r.SQL}
	b.where(r.SQL.InIDs("id", "%s"), list)
	b.cond = append(b.cond, "NOT as_received")
	var out []int64
	err = r.Run.Rows(ctx, "the studies cannot be read", b.one("id", "studies"), func(row Row) error {
		var id int64
		if err := row.Scan(&id); err != nil {
			return err
		}
		out = append(out, id)
		return nil
	})
	return out, err
}

// ancestors returns, for each level from the rows' own up, the id of each
// row's ancestor at that level, in the order of keys; 0 where there is none.
func (r SearchReader[T]) ancestors(ctx context.Context, level query.Level, keys []int64) (map[query.Level][]int64, error) {
	owners := map[query.Level][]int64{level: keys}
	if level == query.LevelPatient {
		return owners, nil
	}
	list, err := r.SQL.IDs(keys)
	if err != nil {
		return nil, err
	}
	b := &builder{c: r.SQL}
	var read CatalogRead
	switch level {
	case query.LevelInstance:
		b.where(r.SQL.InIDs(search.InstanceKey, "%s"), list)
		read = b.one(search.InstanceKey+", parent_series_id, parent_study_id, parent_patient_id", search.InstanceView)
	case query.LevelSeries:
		b.where(r.SQL.InIDs("series_id", "%s"), list)
		read = b.one("series_id, 0, parent_study_id, parent_patient_id", search.SeriesView)
	default:
		b.where(r.SQL.InIDs("id", "%s"), list)
		read = b.one("id, 0, 0, patient_id", "studies")
	}
	series, study, patient := map[int64]int64{}, map[int64]int64{}, map[int64]int64{}
	err = r.Run.Rows(ctx, "the search rows' parents cannot be read", read, func(row Row) error {
		var id int64
		var ser, ses, sub sql.NullInt64
		if err := row.Scan(&id, &ser, &ses, &sub); err != nil {
			return err
		}
		series[id], study[id], patient[id] = ser.Int64, ses.Int64, sub.Int64
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		if level == query.LevelInstance {
			owners[query.LevelSeries] = append(owners[query.LevelSeries], series[k])
		}
		if level != query.LevelStudy {
			owners[query.LevelStudy] = append(owners[query.LevelStudy], study[k])
		}
		owners[query.LevelPatient] = append(owners[query.LevelPatient], patient[k])
	}
	return owners, nil
}

// valuesAt reads the fields held at one level for the rows with these ids:
// the single-valued ones from the level's table in one statement, each
// multi-valued one from its values table.
func (r SearchReader[T]) valuesAt(ctx context.Context, level query.Level, ids []int64, want []wantedField) (map[int64]tenant.SearchValues, error) {
	out := map[int64]tenant.SearchValues{}
	ids = slices.DeleteFunc(slices.Clone(ids), func(id int64) bool { return id == 0 })
	if len(ids) == 0 {
		return out, nil
	}
	list, err := r.SQL.IDs(ids)
	if err != nil {
		return nil, err
	}
	table, _ := search.Registry().Table(level)
	add := func(id int64, field, v string) {
		if v == "" {
			return
		}
		if out[id] == nil {
			out[id] = tenant.SearchValues{}
		}
		out[id][field] = append(out[id][field], v)
	}
	var single []wantedField
	for _, w := range want {
		if w.col.Values == "" {
			single = append(single, w)
		}
	}
	if len(single) > 0 {
		cols := []string{table.Key}
		for _, w := range single {
			cols = append(cols, w.col.Exact)
		}
		b := &builder{c: r.SQL}
		b.where(r.SQL.InIDs(table.Key, "%s"), list)
		read := b.one(strings.Join(cols, ", "), table.Name)
		err := r.Run.Rows(ctx, "the search values cannot be read", read, func(row Row) error {
			var id int64
			texts := make([]sql.NullString, len(single))
			nums := make([]sql.NullFloat64, len(single))
			times := make([]DBTime, len(single))
			dest := []any{&id}
			for i, w := range single {
				switch w.col.Type {
				case query.TypeNumber:
					dest = append(dest, &nums[i])
				case query.TypeTimestamp:
					dest = append(dest, &times[i])
				default:
					dest = append(dest, &texts[i])
				}
			}
			if err := row.Scan(dest...); err != nil {
				return err
			}
			for i, w := range single {
				switch {
				case w.col.Type == query.TypeNumber:
					if nums[i].Valid {
						add(id, w.name, strconv.FormatFloat(nums[i].Float64, 'g', -1, 64))
					}
				case w.col.Type == query.TypeTimestamp:
					// The same text from either database (RFC 3339, UTC, to
					// the microsecond both keep); DBTime reads NULL as zero.
					if !times[i].T.IsZero() {
						add(id, w.name, times[i].T.Format(time.RFC3339Nano))
					}
				case texts[i].Valid:
					add(id, w.name, texts[i].String)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for _, w := range want {
		if w.col.Values == "" {
			continue
		}
		if w.col.ValuesKey != "" {
			// A table keyed under the level's own name (a row's topics) holds
			// a set of names, not a file's values in their order: they come in
			// order of name.
			b := &builder{c: r.SQL}
			b.where(r.SQL.InIDs(w.col.ValuesKey, "%s"), list)
			read := b.one(w.col.ValuesKey+", "+w.col.Exact, w.col.Values)
			read.SQL += " ORDER BY " + w.col.ValuesKey + ", " + w.col.Exact
			err := r.Run.Rows(ctx, "the search values cannot be read", read, func(row Row) error {
				var id int64
				var v string
				if err := row.Scan(&id, &v); err != nil {
					return err
				}
				add(id, w.name, v)
				return nil
			})
			if err != nil {
				return nil, err
			}
			continue
		}
		// Each row's place and group give the values back in the order the
		// file wrote them, each person's name whole (search.Assemble).
		b := &builder{c: r.SQL}
		b.where(r.SQL.InIDs(table.Key, "%s"), list)
		read := b.one(table.Key+", "+search.PlaceColumn+", "+search.GroupColumn+", "+w.col.Exact, w.col.Values)
		parts := map[int64][]search.Part{}
		err := r.Run.Rows(ctx, "the search values cannot be read", read, func(row Row) error {
			var id int64
			var p search.Part
			var v sql.NullString
			if err := row.Scan(&id, &p.Place, &p.Group, &v); err != nil {
				return err
			}
			if v.Valid {
				p.Text = v.String
				parts[id] = append(parts[id], p)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		for id, ps := range parts {
			if out[id] == nil {
				out[id] = tenant.SearchValues{}
			}
			out[id][w.name] = search.Assemble(ps)
		}
	}
	return out, nil
}
