// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testSeenByMasked guards the read of the rows a masked caller may see, by
// stable id, many at once: a series and a study archived de-identified are
// answered, and a patient with such a study, though another of its studies
// was archived as received; a series and a study archived as received, a
// patient whose studies all were, and an id the catalog does not hold are
// left out; the answer agrees with what a masked read of each row's topics
// answers; and no id, a text that is not an id, and more than MaxSeenIDs
// are Invalid.
func testSeenByMasked(e *cenv) {
	e.createReceiver("recv-a", "store", 11112)
	v, _ := e.create(newVersion("research", "one"), 1)
	deid := v.Ref()
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-d", study: "stu-d", studyUID: 1, at: 10, profile: deid,
		seriesList: []seriesSpec{{label: "ser-d", modality: "MR", instances: 1}}})
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-d", study: "stu-x", studyUID: 3, at: 15,
		seriesList: []seriesSpec{{label: "ser-x", modality: "MR", instances: 1}}})
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-r", study: "stu-r", studyUID: 2, at: 20,
		seriesList: []seriesSpec{{label: "ser-r", modality: "MR", instances: 1}}})
	paths := []label.Path{
		{Patient: "pat-d"}, {Patient: "pat-d", Study: "stu-d"}, {Patient: "pat-d", Study: "stu-d", Series: "ser-d"},
		{Patient: "pat-d", Study: "stu-x"}, {Patient: "pat-d", Study: "stu-x", Series: "ser-x"},
		{Patient: "pat-r"}, {Patient: "pat-r", Study: "stu-r"}, {Patient: "pat-r", Study: "stu-r", Series: "ser-r"},
	}
	idOf := map[label.Path]string{}
	var ids []string
	for _, p := range paths {
		row, err := e.p.TopicsOf(e.ctx, p, false)
		e.ok(fmt.Sprintf("TopicsOf %v", p), err)
		id := row.IDs.Series
		switch tenant.TopicLevelOf(p) {
		case tenant.TopicPatient:
			id = row.IDs.Patient
		case tenant.TopicStudy:
			id = row.IDs.Study
		}
		idOf[p] = id
		ids = append(ids, id)
	}
	gone := tenant.NewSeriesID()
	seen, err := e.p.SeenByMasked(e.ctx, append(slices.Clone(ids), gone))
	e.ok("SeenByMasked", err)
	var got []string
	for _, p := range paths {
		if seen[idOf[p]] {
			got = append(got, strings.TrimRight(p.Patient+"/"+p.Study+"/"+p.Series, "/"))
		}
		// The answer is the masked read's own: a row seen reads, one hidden
		// is not found.
		_, err := e.p.TopicsOf(e.ctx, p, true)
		if seen[idOf[p]] != (err == nil) {
			e.Errorf("%v: seen %v, but a masked read of its topics answers %v", p, seen[idOf[p]], err)
		}
	}
	want := []string{"pat-d", "pat-d/stu-d", "pat-d/stu-d/ser-d"}
	if !slices.Equal(got, want) || seen[gone] || len(seen) != len(want) {
		e.Errorf("the rows seen are %v (%d answered, the id of no row %v), want %v", got, len(seen), seen[gone], want)
	}
	_, err = e.p.SeenByMasked(e.ctx, nil)
	e.wantKind("SeenByMasked of no id", err, fault.Invalid)
	_, err = e.p.SeenByMasked(e.ctx, []string{"pat-d"})
	e.wantKind("SeenByMasked of a label", err, fault.Invalid)
	many := make([]string, tenant.MaxSeenIDs+1)
	for i := range many {
		many[i] = ids[0]
	}
	_, err = e.p.SeenByMasked(e.ctx, many)
	e.wantKind("SeenByMasked of too many ids", err, fault.Invalid)
}
