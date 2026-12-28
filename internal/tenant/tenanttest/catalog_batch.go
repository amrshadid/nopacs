// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"
	"strconv"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testCatalogBatch guards the batched reads by stable id: each answers the
// rows of the ids it is given as the single reads do, leaves out an id no row
// holds, refuses a text that is not an id of its level and more than
// MaxCatalogBatch ids, and answers each series' attributes and each study's
// description from the search rows with the row's mark of files archived as
// received.
func testCatalogBatch(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	v, _ := e.create(newVersion("research", "one"), 1)
	deid := v.Ref()
	row := func(study, i int, vals map[string]string) search.Row {
		return search.Extract(dataSetOf(e, vals), instanceOf(study, i, 0))
	}
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-1", study: "stu-1", studyUID: 1, at: 10, profile: deid, seriesList: []seriesSpec{
		{label: "bare", instances: 1, row: row(1, 0, map[string]string{"Modality": "MR"})},
		{label: "full", instances: 1, row: row(1, 1, map[string]string{"Modality": "MR", "StudyDescription": "Brain study",
			"ProtocolName": "t1_mprage", "BodyPartExamined": "HEAD", "Manufacturer": "Acme", "ImageType": `ORIGINAL\PRIMARY\M`,
			"MagneticFieldStrength": "3", "SliceThickness": "1.2", "RepetitionTime": "2300", "EchoTime": "0"})}}})
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-2", study: "stu-2", studyUID: 2, at: 20, seriesList: []seriesSpec{
		{label: "plain", instances: 1, row: row(2, 0, map[string]string{"Modality": "CT"})}}})

	one, err := e.p.CatalogStudy(e.ctx, "pat-1", "stu-1")
	e.ok("CatalogStudy", err)
	two, err := e.p.CatalogStudy(e.ctx, "pat-2", "stu-2")
	e.ok("CatalogStudy", err)
	gone := tenant.NewStudyID()
	studies, err := e.p.CatalogStudiesByID(e.ctx, []string{two.ID, gone, one.ID})
	e.ok("CatalogStudiesByID", err)
	if len(studies) != 2 {
		e.Fatalf("%d studies by id, want the 2 held", len(studies))
	}
	for _, s := range studies {
		want := one
		if s.ID == two.ID {
			want = two
		}
		if s.Label != want.Label || s.StudyUID != want.StudyUID || !slices.Equal(s.Modalities, want.Modalities) ||
			s.VisitIndex != want.VisitIndex || s.AsReceived != want.AsReceived || s.Instances != want.Instances {
			e.Errorf("the study by id is %+v, by labels %+v", s, want)
		}
	}
	descriptions, err := e.p.CatalogStudyDescriptions(e.ctx, []string{one.ID, two.ID, gone})
	e.ok("CatalogStudyDescriptions", err)
	if len(descriptions) != 2 || descriptions[one.ID] != (tenant.StudyDescription{Text: "Brain study"}) ||
		descriptions[two.ID] != (tenant.StudyDescription{AsReceived: true}) {
		e.Errorf("the descriptions are %+v", descriptions)
	}

	p1, err := e.p.CatalogPatient(e.ctx, "pat-1")
	e.ok("CatalogPatient", err)
	p2, err := e.p.CatalogPatient(e.ctx, "pat-2")
	e.ok("CatalogPatient", err)
	absent := tenant.NewPatientID()
	patients, err := e.p.CatalogPatientsByID(e.ctx, []string{p2.ID, absent, p1.ID})
	e.ok("CatalogPatientsByID", err)
	slices.SortFunc(patients, func(a, b tenant.CatalogPatient) int { return a.Created.Compare(b.Created) })
	if len(patients) != 2 || patients[0] != p1 || patients[1] != p2 {
		e.Errorf("the patients by id are %+v, want %+v and %+v", patients, p1, p2)
	}
	clean, err := e.p.PatientsWithoutOriginals(e.ctx, []string{p1.ID, p2.ID, absent})
	e.ok("PatientsWithoutOriginals", err)
	if len(clean) != 1 || !clean[p1.ID] {
		e.Errorf("the patients without originals are %v, want %s alone", clean, p1.ID)
	}

	bare, err := e.p.CatalogSeries(e.ctx, label.Path{Patient: "pat-1", Study: "stu-1", Series: "bare"})
	e.ok("CatalogSeries", err)
	full, err := e.p.CatalogSeries(e.ctx, label.Path{Patient: "pat-1", Study: "stu-1", Series: "full"})
	e.ok("CatalogSeries", err)
	plain, err := e.p.CatalogSeries(e.ctx, label.Path{Patient: "pat-2", Study: "stu-2", Series: "plain"})
	e.ok("CatalogSeries", err)
	got, err := e.p.CatalogSeriesAttributes(e.ctx, []string{bare.ID, full.ID, plain.ID, tenant.NewSeriesID()})
	e.ok("CatalogSeriesAttributes", err)
	if len(got) != 3 {
		e.Fatalf("%d series have attributes, want the 3 held", len(got))
	}
	f := got[full.ID]
	if f.ProtocolName != "t1_mprage" || f.BodyPartExamined != "HEAD" || f.Manufacturer != "Acme" || f.AsReceived ||
		!slices.Equal(f.ImageType, []string{"ORIGINAL", "PRIMARY", "M"}) || numberOf(f.MagneticFieldStrength) != "3" ||
		numberOf(f.SliceThickness) != "1.2" || numberOf(f.RepetitionTime) != "2300" || numberOf(f.EchoTime) != "0" {
		e.Errorf("the full series' attributes are %+v", f)
	}
	b := got[bare.ID]
	if b.ProtocolName != "" || b.ImageType != nil || b.MagneticFieldStrength != nil || b.EchoTime != nil || b.AsReceived {
		e.Errorf("a series whose file holds none of them answers %+v", b)
	}
	if !got[plain.ID].AsReceived {
		e.Error("a series archived as received is not marked")
	}

	over := make([]string, tenant.MaxCatalogBatch+1)
	for i := range over {
		over[i] = tenant.NewStudyID()
	}
	for what, read := range map[string]func([]string) error{
		"CatalogPatientsByID":      func(ids []string) error { _, err := e.p.CatalogPatientsByID(e.ctx, ids); return err },
		"PatientsWithoutOriginals": func(ids []string) error { _, err := e.p.PatientsWithoutOriginals(e.ctx, ids); return err },
		"CatalogStudiesByID":       func(ids []string) error { _, err := e.p.CatalogStudiesByID(e.ctx, ids); return err },
		"CatalogStudyDescriptions": func(ids []string) error { _, err := e.p.CatalogStudyDescriptions(e.ctx, ids); return err },
		"CatalogSeriesAttributes":  func(ids []string) error { _, err := e.p.CatalogSeriesAttributes(e.ctx, ids); return err },
	} {
		e.ok(what+" of none", read(nil))
		e.wantKind(what+" of a text that is no id", read([]string{"stu-1"}), fault.Invalid)
		e.wantKind(what+" of too many ids", read(over), fault.Invalid)
	}
}

// numberOf writes an attribute's number, "" for none.
func numberOf(n *float64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatFloat(*n, 'g', -1, 64)
}
