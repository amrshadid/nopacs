// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"database/sql"
	"math"
	"slices"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The instance level of the search: each instance's row of the instance
// search table (search.InstanceTable), its place read from its series' row
// of the catalog, its size and archive time from its own.

// SearchInstanceRows implements tenant.Searching: the state the search
// attributes' table keeps under search.InstanceRows, ready when it keeps
// none (a tenant made before the instance rows has the state its migration
// wrote, so none is a tenant whose rows were never building).
func (r SearchReader[T]) SearchInstanceRows(ctx context.Context) (tenant.SearchAttributeState, error) {
	states, err := r.states(ctx)
	if err != nil {
		return tenant.SearchAttributeState{}, err
	}
	for _, s := range states {
		if s.Field == search.InstanceRows {
			return s, nil
		}
	}
	return tenant.SearchAttributeState{Field: search.InstanceRows, Ready: true}, nil
}

// instanceRowsReady refuses, as a precondition failure, a search that lists
// instances, or whose condition reaches them (has or every instance), while
// the instance rows are being built: an instance archived before the rows
// were kept has none yet, so it would match no condition, be in no count or
// facet, and a negation ("not has instance") would hold for its series.
func (r SearchReader[T]) instanceRowsReady(ctx context.Context, q tenant.SearchQuery) error {
	if q.Level != query.LevelInstance && !reachesInstances(q.Condition) {
		return nil
	}
	s, err := r.SearchInstanceRows(ctx)
	if err != nil {
		return err
	}
	if !s.Ready {
		return fault.New(fault.Precondition, "the instance rows are still being built for the instances already archived (a search backfill reads them); "+
			"search instances, or with has instance, when it ends")
	}
	return nil
}

// reachesInstances reports whether a condition holds a "has" or an "every"
// of instances.
func reachesInstances(n query.Node) bool {
	switch n := n.(type) {
	case *query.And:
		return slices.ContainsFunc(n.Children, reachesInstances)
	case *query.Or:
		return slices.ContainsFunc(n.Children, reachesInstances)
	case *query.Not:
		return reachesInstances(n.Child)
	case *query.Has:
		return n.Level == query.LevelInstance || reachesInstances(n.Child)
	}
	return false
}

// instanceReadColumns are what loadInstances reads of each instance: its
// row's id, its series' place, ids and UID from the catalog's series row
// (which keeps its patient's and study's labels and ids), its own UIDs and
// number from its search row, and its size and archive time from its
// catalog row.
const instanceReadColumns = `i.instance_id, s.patient_label, s.study_label, s.label, s.series_uid, s.ref, s.study_ref, s.patient_ref,
	i.sop_instance_uid, i.sop_class_uid, i.instance_number, c.size, c.held_at`

// instanceReadFrom is the join loadInstances reads: each instance's search
// row with its series' catalog row by its key, and its own catalog row by
// its key, outer, so a search row is answered whatever its catalog row.
const instanceReadFrom = search.InstanceTable + ` AS i JOIN series AS s ON s.id = i.series_id
	LEFT JOIN instances AS c ON c.series_id = i.series_id AND c.sop_instance_uid = i.sop_instance_uid`

// loadInstances reads the instances of the ids, in the order of the ids,
// into out, with the values of the fields asked. An instance a caller held
// to Hidden is answered is of a series it sees, whose labels, UIDs and ids
// are the archive's; the fields of its study when that study is archived as
// received are left out of its values (values).
func (r SearchReader[T]) loadInstances(ctx context.Context, ids []int64, fields []string, hide bool, out *tenant.SearchResult) error {
	list, err := r.SQL.IDs(ids)
	if err != nil {
		return err
	}
	b := &builder{c: r.SQL}
	b.where(r.SQL.InIDs("i.instance_id", "%s"), list)
	type instanceRow struct {
		id int64
		s  tenant.SearchInstance
	}
	got, err := rows(ctx, r.Run, "the instances cannot be read", b.one(instanceReadColumns, instanceReadFrom), func(row Row, x *instanceRow) error {
		var class sql.NullString
		var number sql.NullFloat64
		var size sql.NullInt64
		var held DBTime
		if err := row.Scan(&x.id, &x.s.PatientLabel, &x.s.StudyLabel, &x.s.SeriesLabel, &x.s.SeriesUID, &x.s.SeriesID, &x.s.StudyID,
			&x.s.PatientID, &x.s.SOPInstanceUID, &class, &number, &size, &held); err != nil {
			return err
		}
		x.s.SOPClassUID, x.s.Size, x.s.Archived = class.String, size.Int64, held.T
		// Instance Number is an IS value (PS3.5 6.2): an integer, kept as
		// a number; one that is not whole, or past an int64, is left out.
		if v := number.Float64; number.Valid && v == math.Trunc(v) && math.Abs(v) < 1<<62 {
			x.s.InstanceNumber, x.s.HasInstanceNumber = int64(v), true
		}
		return nil
	})
	if err != nil {
		return err
	}
	order := make(map[int64]int, len(ids))
	for i, id := range ids {
		order[id] = i
	}
	slices.SortFunc(got, func(a, b instanceRow) int { return order[a.id] - order[b.id] })
	keys := make([]int64, 0, len(got))
	for _, g := range got {
		out.Instances = append(out.Instances, g.s)
		keys = append(keys, g.id)
	}
	return r.addValues(ctx, query.LevelInstance, keys, fields, hide, out)
}
