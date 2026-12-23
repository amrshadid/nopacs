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
	topics, err := r.topicsOf(ctx, string(level), keys)
	if err != nil || topics == nil {
		return err
	}
	out.Topics = topics
	return nil
}

// topicsOf returns, for the rows of a page whose ids at level (a topic
// level: patient, study or series) are keys, each row's topics in order of
// name, one entry a row in the order of keys, with one read of the level's
// table of topics for the whole page. It returns nil for a level that has
// no topics (an instance) or an empty page. The listing and the search
// both fill their rows through it.
func (c CatalogReader[T]) topicsOf(ctx context.Context, level string, keys []int64) ([][]string, error) {
	tt, ok := topicTables[level]
	if !ok || len(keys) == 0 {
		return nil, nil
	}
	list, err := c.SQL.IDs(keys)
	if err != nil {
		return nil, err
	}
	b := &builder{c: c.SQL}
	b.where(c.SQL.InIDs(tt.idCol, "%s"), list)
	read := b.one(tt.idCol+", topic", tt.table)
	read.SQL += " ORDER BY " + tt.idCol + ", topic"
	byID := make(map[int64][]string, len(keys))
	err = c.Run.Rows(ctx, "the topics of the page's rows cannot be read", read, func(row Row) error {
		var id int64
		var name string
		if err := row.Scan(&id, &name); err != nil {
			return err
		}
		byID[id] = append(byID[id], name)
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([][]string, len(keys))
	for i, k := range keys {
		out[i] = byID[k]
	}
	return out, nil
}
