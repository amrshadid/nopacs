// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testArchivedUIDs guards the look-up a reception that joins a result to an
// archived study asks for: each archived study, series and instance UID is
// answered at its level with its study, a row archived as received says so
// at every level, a UID only received (not committed) or held nowhere is not
// answered, and a look-up past the bound is refused; and the port's rule
// over the answer keeps the de-identified UIDs only.
func testArchivedUIDs(e *penv) {
	e.createStorage("store")
	e.createReceiver("recv-a", "store", 11112)
	v, _ := e.create(newVersion("research", "one"), 1)
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-1", study: "stu-1", studyUID: 1, at: 10, date: "20200105", profile: v.Ref(),
		seriesList: []seriesSpec{{label: "ser-a", modality: "MR", instances: 2}}})
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-2", study: "stu-1", studyUID: 2, at: 20, date: "20210301",
		seriesList: []seriesSpec{{label: "ser-b", modality: "CT", instances: 1}}})

	deidStudy, deidSeries, deidInst := uidOf(1, 1), seriesOf(1, 0), instanceOf(1, 0, 1)
	plainStudy, plainSeries, plainInst := uidOf(1, 2), seriesOf(2, 0), instanceOf(2, 0, 0)
	unknown := "2.25.424242"
	got, err := e.p.ArchivedUIDs(e.ctx, []string{deidStudy, deidSeries, deidInst, plainStudy, plainSeries, plainInst, unknown})
	e.ok("ArchivedUIDs", err)
	want := []tenant.ArchivedUID{
		{UID: deidStudy, Level: tenant.UIDStudy, StudyUID: deidStudy},
		{UID: deidSeries, Level: tenant.UIDSeries, StudyUID: deidStudy},
		{UID: deidInst, Level: tenant.UIDInstance, StudyUID: deidStudy},
		{UID: plainStudy, Level: tenant.UIDStudy, StudyUID: plainStudy, AsReceived: true},
		{UID: plainSeries, Level: tenant.UIDSeries, StudyUID: plainStudy, AsReceived: true},
		{UID: plainInst, Level: tenant.UIDInstance, StudyUID: plainStudy, AsReceived: true},
	}
	key := func(a tenant.ArchivedUID) string { return a.UID }
	slices.SortFunc(got, func(a, b tenant.ArchivedUID) int { return compareText(key(a), key(b)) })
	slices.SortFunc(want, func(a, b tenant.ArchivedUID) int { return compareText(key(a), key(b)) })
	if !slices.Equal(got, want) {
		e.Errorf("ArchivedUIDs answered %+v, want %+v", got, want)
	}

	// The port's rule over the answer: a result of the de-identified study
	// keeps its study and the archived series and instance it references,
	// and nothing of another study; one of the study archived as received,
	// or one naming an archived instance as its own, is refused; one naming
	// as its own an instance archived as received joins, the instance's UID
	// not kept.
	j := tenant.JoinArchived(deidStudy, "2.25.78", got)
	if j.Cause != "" || !j.Kept[deidStudy] || !j.Kept[deidSeries] || !j.Kept[deidInst] || j.Kept[plainInst] || j.Kept[plainStudy] {
		e.Errorf("a result of the de-identified study joins as %+v", j)
	}
	if j := tenant.JoinArchived(plainStudy, "2.25.78", got); j.Cause != tenant.JoinRefusedStudyAsReceived {
		e.Errorf("a result of the study archived as received joins as %+v", j)
	}
	if j := tenant.JoinArchived(deidStudy, deidInst, got); j.Cause != tenant.JoinRefusedInstanceExists {
		e.Errorf("a result replaying an archived SOP Instance UID joins as %+v", j)
	}
	if j := tenant.JoinArchived(deidStudy, plainInst, got); j.Cause != "" || j.Kept[plainInst] {
		e.Errorf("a result naming an instance archived as received as its own joins as %+v", j)
	}
	if j := tenant.JoinArchived(unknown, "2.25.78", got); j.Cause != tenant.JoinRefusedStudyUnknown {
		e.Errorf("a result of an unknown study joins as %+v", j)
	}

	none, err := e.p.ArchivedUIDs(e.ctx, nil)
	e.ok("ArchivedUIDs of none", err)
	if len(none) != 0 {
		e.Errorf("ArchivedUIDs of none answered %v", none)
	}
	many := make([]string, tenant.MaxArchivedLookup+1)
	for i := range many {
		many[i] = uidOf(9, i)
	}
	_, err = e.p.ArchivedUIDs(e.ctx, many)
	e.wantKind("ArchivedUIDs over the bound", err, fault.Invalid)
	_, err = e.p.ArchivedUIDs(e.ctx, []string{"not a uid"})
	e.wantKind("ArchivedUIDs of a malformed UID", err, fault.Invalid)
}

// compareText orders two strings by their bytes.
func compareText(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
