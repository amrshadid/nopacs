// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// addTopics gives the rows of a page just loaded, whose ids at level are keys
// in the page's order, their own topics (tenant.SearchResult.Topics): one
// read of the level's table of topics for the whole page, in order of its
// primary key (row id, topic), never one a row. A page of instances has none.
// The rows were found by the search, so a masked caller's page holds only
// rows it may see, and their topics are names, never values read from a file.
func (r SearchReader[T]) addTopics(ctx context.Context, level query.Level, keys []int64, out *tenant.SearchResult) error {
	tt, ok := topicTables[string(level)]
	if !ok || len(keys) == 0 {
		return nil
	}
	list, err := r.SQL.IDs(keys)
	if err != nil {
		return err
	}
	b := &builder{c: r.SQL}
	b.where(r.SQL.InIDs(tt.idCol, "%s"), list)
	read := b.one(tt.idCol+", topic", tt.table)
	read.SQL += " ORDER BY " + tt.idCol + ", topic"
	byID := make(map[int64][]string, len(keys))
	err = r.Run.Rows(ctx, "the topics of the search's rows cannot be read", read, func(row Row) error {
		var id int64
		var name string
		if err := row.Scan(&id, &name); err != nil {
			return err
		}
		byID[id] = append(byID[id], name)
		return nil
	})
	if err != nil {
		return err
	}
	out.Topics = make([][]string, len(keys))
	for i, k := range keys {
		out.Topics[i] = byID[k]
	}
	return nil
}
