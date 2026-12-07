// SPDX-License-Identifier: Apache-2.0

package search

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/query"
)

// The instance level of the registry: InstanceView with its parents, the
// columns each instance's row holds, and the catalog's own field of an
// instance, its SOP Instance UID (PS3.4 C.6.1.1.5, the unique key of the
// image level).

// InstanceSOPField is the catalog field of an instance's SOP Instance UID,
// as the archive holds it (remapped after de-identification).
const InstanceSOPField = "instance.sop_uid"

// instanceTable is the instance level's search table. Its parent columns
// for the study and the patient come through the view's outer joins, which
// SQLite does not reorder, so there a "has" of a study or a patient finds
// the instances through the instance table's own index of a series'
// instances (instance_search_by_series), after the series the series
// level's link finds (the catalog's index of a study's series), never a
// read of every instance.
func instanceTable() query.Table {
	link := query.Link{Table: InstanceTable, Key: InstanceKey, Parent: "series_id", Via: query.LevelSeries}
	return query.Table{Level: query.LevelInstance, Name: InstanceView, Key: InstanceKey,
		Parents: map[query.Level]string{
			query.LevelPatient: "parent_patient_id", query.LevelStudy: "parent_study_id", query.LevelSeries: "parent_series_id",
		},
		Through: map[query.Level]query.Link{query.LevelPatient: link, query.LevelStudy: link},
	}
}

// instanceRegistryColumns are the registry's columns of the instance level:
// the SOP Instance UID the table holds unique, then each attribute an
// instance's row holds, at the instance level. An attribute the table keeps
// no index of (attribute.unindexed) is registered with none, so a condition
// on it alone is refused as one no index serves, and it is searched beside
// a condition that narrows the rows first.
func instanceRegistryColumns() []query.Column {
	cols := []query.Column{
		{Field: InstanceSOPField, Level: query.LevelInstance, Type: query.TypeText, Exact: "sop_instance_uid", Index: query.IndexExact, UID: true},
	}
	for _, a := range instanceAttributes {
		index := a.index()
		if a.unindexed {
			index = 0
		}
		cols = append(cols, query.Column{
			Field: a.Keyword, Level: query.LevelInstance, Type: a.Type, Exact: a.Column(), Folded: a.FoldedColumn(),
			Index: index, Trigram: a.TrigramName(), Values: a.Values(), UID: a.UID,
		})
	}
	return cols
}

// instanceAliases name the instance's catalog field by its DICOM keyword.
// They are not Query/Retrieve keys of the series' search (cfindFields): an
// image-level C-FIND reads its keys from the catalog and the series'
// metadata file.
var instanceAliases = []query.Alias{
	{Field: "SOPInstanceUID", Target: InstanceSOPField},
}

// registryAliases returns the aliases a registry is built with: the
// series' (aliases) and the instance's.
func registryAliases() []query.Alias {
	return append(slices.Clone(aliases), instanceAliases...)
}
