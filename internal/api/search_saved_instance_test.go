// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"slices"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestSavedSearchOfInstances guards a saved search at the instance level: it
// is kept (the table's level check allows it), read back and listed as a
// search of instances, and its run answers the instances the same search
// asked whole answers, each as a row of instances rather than of series.
func TestSavedSearchOfInstances(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	reader := d.f.as(d.f.lab1Reader)
	const cond = `has series (Modality == "CT")`
	whole, _, _ := searchInstances(t, reader, cond, "", 100)
	if len(whole) == 0 {
		t.Fatal("the fixture holds no instance of a CT series")
	}
	saved := mustCall[*v1.SaveSearchResponse](t, "SaveSearch", call(reader.search.SaveSearch, &v1.SaveSearchRequest{Tenant: "lab1", Name: "ct-files",
		Level: instanceLevel, Query: cond, Order: []*v1.SearchOrder{{Field: "InstanceNumber"}}}))
	if saved.GetSavedSearch().GetLevel() != instanceLevel {
		t.Errorf("the saved search's level is %v, want instance", saved.GetSavedSearch().GetLevel())
	}
	got := mustCall[*v1.GetSavedSearchResponse](t, "GetSavedSearch", getReq("ct-files")(reader))
	if got.GetSavedSearch().GetLevel() != instanceLevel || got.GetSavedSearch().GetQuery() != cond {
		t.Errorf("the saved search reads back as %v, want the instance level and %q", got.GetSavedSearch(), cond)
	}
	ran := mustCall[*v1.SearchResponse](t, "run", runReq("ct-files")(reader))
	var uids []string
	for _, i := range ran.GetInstances() {
		uids = append(uids, i.GetSopInstanceUid())
	}
	slices.Sort(uids)
	if !slices.Equal(uids, whole) || len(ran.GetSeries()) != 0 {
		t.Errorf("the run answers instances %v and %d series, want the search asked whole: %v", uids, len(ran.GetSeries()), whole)
	}
}
