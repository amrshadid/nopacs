// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testSearchFields guards the values a search answers beside its rows when
// asked for fields: each row of a page, at every page, has the values the
// search table holds of its series (an attribute in the series' row, one with
// several values in its values table), of its study and of its patient,
// those the series' header lacks are absent, and a field that is not a search
// field or is held below the rows' level is refused.
func testSearchFields(e *penv) {
	fx := e.searchTenant(e.deidProfile())
	byPath := map[string]fixtureSeries{}
	for _, f := range fx {
		byPath[f.path()] = f
	}
	fields := []string{"Modality", "SliceThickness", "ImageType", "OperatorsName", "Manufacturer", "study.date", "study.receiver", "patient.label", "calling_ae"}
	want := func(f fixtureSeries, field string) []string {
		switch field {
		case "study.date":
			if f.date == "" {
				return nil
			}
			return []string{f.date}
		case "study.receiver":
			return []string{"recv-a"}
		case "patient.label":
			return []string{f.patient}
		case "calling_ae":
			return nil
		}
		cell, ok := search.Extract(f.ds, "2.25.9").Cell(field)
		if !ok {
			e.Fatalf("no cell for %s", field)
		}
		if cell.Number != nil {
			return []string{strconv.FormatFloat(*cell.Number, 'g', -1, 64)}
		}
		return cell.Texts
	}
	seen := 0
	q := tenant.SearchQuery{Level: query.LevelSeries, Fields: fields, Page: master.Page{Limit: 3}, Now: T0}
	for {
		r, err := e.p.Search(e.ctx, q)
		e.ok("Search with fields", err)
		if len(r.Values) != len(r.Series) {
			e.Fatalf("a page of %d series holds %d value sets", len(r.Series), len(r.Values))
		}
		for i, s := range r.Series {
			f := byPath[s.PatientLabel+"/"+s.StudyLabel+"/"+s.Label]
			for _, field := range fields {
				if got, w := r.Values[i][field], want(f, field); !slices.Equal(got, w) {
					e.Errorf("%s of %s is %v, want %v", field, f.path(), got, w)
				}
			}
			seen++
		}
		if r.Next == "" {
			break
		}
		q.Page.Cursor = r.Next
	}
	if seen != len(fx) {
		e.Errorf("the pages hold %d series, want %d", seen, len(fx))
	}

	// Without a field no values are answered.
	r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, Page: master.Page{Limit: 3}, Now: T0})
	e.ok("Search without fields", err)
	if r.Values != nil {
		e.Errorf("a search that asked for no field answers values %v", r.Values)
	}

	// The studies and patients hold the fields of their own level and above.
	studies, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelStudy, Fields: []string{"study.date", "patient.label"}, Page: master.Page{Limit: 100}, Now: T0})
	e.ok("Search studies with fields", err)
	if len(studies.Values) != len(studies.Studies) || len(studies.Studies) != 5 {
		e.Fatalf("the studies are %d with %d value sets, want 5", len(studies.Studies), len(studies.Values))
	}
	for i, s := range studies.Studies {
		if got := studies.Values[i]["patient.label"]; !slices.Equal(got, []string{s.PatientLabel}) {
			e.Errorf("patient.label of study %s/%s is %v", s.PatientLabel, s.Label, got)
		}
		if got := studies.Values[i]["study.date"]; (s.StudyDate == "") != (len(got) == 0) || (len(got) == 1 && got[0] != s.StudyDate) {
			e.Errorf("study.date of study %s/%s is %v, the catalog holds %q", s.PatientLabel, s.Label, got, s.StudyDate)
		}
	}
	patients, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelPatient, Fields: []string{"patient.label"}, Page: master.Page{Limit: 100}, Now: T0})
	e.ok("Search patients with fields", err)
	for i, s := range patients.Patients {
		if got := patients.Values[i]["patient.label"]; !slices.Equal(got, []string{s.Label}) {
			e.Errorf("patient.label of patient %s is %v", s.Label, got)
		}
	}

	for _, c := range []struct {
		level  query.Level
		fields []string
		in     string
	}{
		{query.LevelStudy, []string{"Modality"}, "below"},
		{query.LevelPatient, []string{"study.date"}, "below"},
		{query.LevelSeries, []string{"PatientBirthDate"}, "not a search field"},
		{query.LevelSeries, []string{"Modality ==="}, ""},
	} {
		_, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: c.level, Fields: c.fields, Page: master.Page{Limit: 3}, Now: T0})
		if fault.KindOf(err) != fault.Invalid {
			e.Errorf("a search of %s asking for %v answers %v, want Invalid", c.level, c.fields, err)
		}
	}
}

// archiveMixed archives a study like archiveStudy, with the series named in
// plain recording no profile (archived as received) and the others recording
// the study's profile, so one study can hold both.
func (e *penv) archiveMixed(s studySpec, plain map[string]bool) {
	e.Helper()
	r, _, err := e.p.OpenReception(e.ctx, s.receiver, uidOf(1, s.studyUID), e.id("rc"), at(s.at-5))
	e.ok("OpenReception", err)
	var files []tenant.ReceivedFile
	for i, sc := range s.seriesList {
		for k := range sc.instances {
			uid := instanceOf(s.studyUID, i, k)
			files = append(files, tenant.ReceivedFile{
				ReceptionID: r.ID, SOPInstanceUID: uid, SeriesUID: seriesOf(s.studyUID, i), StudyUID: r.StudyUID,
				SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1",
				Size: int64(500 + s.studyUID*10 + i*3 + k), SHA256: sum(s.studyUID*1000 + i*100 + k), Incoming: fmt.Sprintf("%s/%s.dcm", r.ID, uid),
				Caller: tenant.Caller{CallingAETitle: "SCANNER1", CalledAETitle: "ARCHIVE", Address: "192.0.2.7:51234"}, Association: "assoc1",
			})
		}
	}
	_, err = e.p.AddReceivedFiles(e.ctx, files, at(s.at-4), nil)
	e.ok("AddReceivedFiles", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quiet, At: at(s.at - 3)}, nil)
	e.ok("StepReception quiet", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Identify, At: at(s.at - 2),
		PatientLabel: s.patient, StudyLabel: s.study, Storage: "store"}, nil)
	e.ok("StepReception identify", err)
	for i, sc := range s.seriesList {
		var part []tenant.ReceivedFile
		for _, f := range files {
			if f.SeriesUID == seriesOf(s.studyUID, i) {
				part = append(part, f)
			}
		}
		profile := s.profile
		if plain[sc.label] {
			profile = tenant.ProfileRef{}
		}
		e.row = sc.row
		e.commitValuesWith(profile, r, label.Path{Patient: s.patient, Study: s.study, Series: sc.label}, s.at+i,
			tenant.SeriesValuesOf(s.date, sc.modality, sc.description, numberText(sc)), part)
		e.row = search.Row{}
	}
}

// testSearchHidesWhatASubjectTotals guards a search that hides the rows
// archived as received (SearchQuery.Hide) against what a patient's totals and
// a series' study fields would give away: a patient none of whose studies
// is seen is not listed; one with some is answered the studies, instances
// and bytes of those alone; and a series archived de-identified in a study
// that also holds a series archived as received gets no value of its study.
// A search that hides nothing answers the whole.
func testSearchHidesWhatASubjectTotals(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	deid := e.deidProfile()
	row := func() search.Row { return search.Extract(dataSetOf(e, map[string]string{"Modality": "MR"}), "2.25.9") }
	seriesList := func(labels ...string) (out []seriesSpec) {
		for _, l := range labels {
			out = append(out, seriesSpec{label: l, instances: 2, row: row()})
		}
		return out
	}
	e.archiveMixed(studySpec{receiver: "recv-a", patient: "pat-only", study: "plain", studyUID: 201, at: 10, date: "20240101", seriesList: seriesList("a")}, nil)
	e.archiveMixed(studySpec{receiver: "recv-a", patient: "pat-both", study: "deid", studyUID: 202, at: 20, date: "20240202", profile: deid, seriesList: seriesList("b")}, nil)
	e.archiveMixed(studySpec{receiver: "recv-a", patient: "pat-both", study: "plain", studyUID: 203, at: 30, date: "20240303", seriesList: seriesList("c", "c2")}, nil)
	e.archiveMixed(studySpec{receiver: "recv-a", patient: "pat-mixed", study: "mix", studyUID: 204, at: 40, date: "20240404", profile: deid, seriesList: seriesList("d", "e")},
		map[string]bool{"e": true})

	patients := func(hide bool) map[string]tenant.CatalogPatient {
		r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelPatient, Hide: hide, Page: master.Page{Limit: 100}, Count: true, CountRows: 100, Now: T0})
		e.ok("Search patients", err)
		out := map[string]tenant.CatalogPatient{}
		for _, s := range r.Patients {
			out[s.Label] = s
		}
		if r.Total != int64(len(out)) {
			e.Errorf("a search of patients (hiding %v) counts %d and lists %d", hide, r.Total, len(out))
		}
		return out
	}
	all, seen := patients(false), patients(true)
	if len(all) != 3 || all["pat-both"].Studies != 2 || all["pat-both"].Instances != 6 {
		e.Fatalf("the patients of a search hiding nothing are %v, want three, pat-both with 2 studies and 6 instances", all)
	}
	if _, ok := seen["pat-only"]; ok || len(seen) != 1 {
		e.Errorf("the patients a caller who may not learn originals finds are %v, want pat-both alone: the others hold nothing it may see", seen)
	}
	studies, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelStudy, Hide: true, Page: master.Page{Limit: 100}, Now: T0})
	e.ok("Search studies", err)
	if len(studies.Studies) != 1 {
		e.Fatalf("the studies seen are %v, want pat-both/deid alone", studyPaths(studies.Studies))
	}
	only := studies.Studies[0]
	if got := seen["pat-both"]; got.Studies != 1 || got.Instances != only.Instances || got.Bytes != only.Bytes {
		e.Errorf("pat-both is answered %d studies, %d instances and %d bytes, want those of its study seen: 1, %d and %d",
			got.Studies, got.Instances, got.Bytes, only.Instances, only.Bytes)
	}

	fields := []string{"study.date", "study.receiver", "calling_ae", "called_ae", "patient.label"}
	valuesOf := func(hide bool) map[string]tenant.SearchValues {
		r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, Fields: fields, Hide: hide, Page: master.Page{Limit: 100}, Now: T0})
		e.ok("Search series with fields", err)
		out := map[string]tenant.SearchValues{}
		for i, s := range r.Series {
			out[s.PatientLabel+"/"+s.StudyLabel+"/"+s.Label] = r.Values[i]
		}
		return out
	}
	plain, hidden := valuesOf(false), valuesOf(true)
	if len(plain["pat-mixed/mix/d"]["study.date"]) != 1 || len(plain["pat-mixed/mix/d"]["study.receiver"]) != 1 {
		e.Fatalf("a search hiding nothing answers %v for a series of the mixed study, want its study's date and receiver", plain["pat-mixed/mix/d"])
	}
	if _, ok := hidden["pat-mixed/mix/e"]; ok {
		e.Errorf("a search hiding originals answers the series archived as received")
	}
	d := hidden["pat-mixed/mix/d"]
	for _, f := range []string{"study.date", "study.receiver", "calling_ae", "called_ae"} {
		if len(d[f]) != 0 {
			e.Errorf("%s of a series in a study archived as received is %v for a caller who may not learn originals, want none", f, d[f])
		}
	}
	if !slices.Equal(d["patient.label"], []string{"pat-mixed"}) {
		e.Errorf("patient.label of that series is %v, want pat-mixed: a label the archive gave", d["patient.label"])
	}
	if b := hidden["pat-both/deid/b"]; len(b["study.date"]) != 1 || len(b["study.receiver"]) != 1 {
		e.Errorf("the values of a series in a study seen are %v, want its study's date and receiver", b)
	}
}
