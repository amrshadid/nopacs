// SPDX-License-Identifier: Apache-2.0

package search

import "github.com/amrshadid/nopacs/internal/query"

// TopicField is the field a condition names a row's topics by: the short
// names a person attached to a patient, a study or a series. Each level holds
// its own, never inherited, so "topic" means the topics of the rows the
// condition is evaluated at, and those of another level are reached through
// "has" (has study (topic == "trial-x") from series).
const TopicField = "topic"

// topicColumns returns the topic column of each level: a values table per
// level (the tenant's patient_topics, study_topics and series_topics), keyed
// by the catalog row's id under the level's own name and indexed on (topic,
// id), so an equality, a list, a prefix, a pattern that starts with a literal
// and presence are each a probe of that index. A topic is a name of a-z, 0-9,
// ".", "_" and "-": it has no case, so it has no folded column, and a folded
// comparison is made exactly of the folded value (query.Column.Caseless).
func topicColumns() []query.Column {
	col := func(level query.Level, table, key string) query.Column {
		return query.Column{Field: TopicField, Level: level, Type: query.TypeText, Exact: "topic", Index: query.IndexExact,
			Values: table, ValuesKey: key, Caseless: true}
	}
	return []query.Column{
		col(query.LevelPatient, "patient_topics", "patient_id"),
		col(query.LevelStudy, "study_topics", "study_id"),
		col(query.LevelSeries, "series_topics", "series_id"),
	}
}
