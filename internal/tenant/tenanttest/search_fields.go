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
// search table holds of its scan (an attribute in the scan's row, one with
// several values in its values table), of its session and of its subject,
// those the scan's header lacks are absent, and a field that is not a search
// field or is held below the rows' level is refused.
func testSearchFields(e *penv) {
	fx := e.searchTenant(e.deidProfile())
	byPath := map[string]fixtureScan{}
	for _, f := range fx {
		byPath[f.path()] = f
	}
	fields := []string{"Modality", "SliceThickness", "ImageType", "OperatorsName", "Manufacturer", "session.date", "session.receiver", "subject.label", "calling_ae"}
	want := func(f fixtureScan, field string) []string {
		switch field {
		case "session.date":
			if f.date == "" {
				return nil
			}
			return []string{f.date}
		case "session.receiver":
			return []string{"recv-a"}
		case "subject.label":
			return []string{f.subject}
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
	q := tenant.SearchQuery{Level: query.LevelScan, Fields: fields, Page: master.Page{Limit: 3}, Now: T0}
	for {
		r, err := e.p.Search(e.ctx, q)
		e.ok("Search with fields", err)
		if len(r.Values) != len(r.Scans) {
			e.Fatalf("a page of %d scans holds %d value sets", len(r.Scans), len(r.Values))
		}
		for i, s := range r.Scans {
			f := byPath[s.SubjectLabel+"/"+s.SessionLabel+"/"+s.Label]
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
		e.Errorf("the pages hold %d scans, want %d", seen, len(fx))
	}

	// Without a field no values are answered.
	r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelScan, Page: master.Page{Limit: 3}, Now: T0})
	e.ok("Search without fields", err)
	if r.Values != nil {
		e.Errorf("a search that asked for no field answers values %v", r.Values)
	}

	// The sessions and subjects hold the fields of their own level and above.
	sessions, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSession, Fields: []string{"session.date", "subject.label"}, Page: master.Page{Limit: 100}, Now: T0})
	e.ok("Search sessions with fields", err)
	if len(sessions.Values) != len(sessions.Sessions) || len(sessions.Sessions) != 5 {
		e.Fatalf("the sessions are %d with %d value sets, want 5", len(sessions.Sessions), len(sessions.Values))
	}
	for i, s := range sessions.Sessions {
		if got := sessions.Values[i]["subject.label"]; !slices.Equal(got, []string{s.SubjectLabel}) {
			e.Errorf("subject.label of session %s/%s is %v", s.SubjectLabel, s.Label, got)
		}
		if got := sessions.Values[i]["session.date"]; (s.StudyDate == "") != (len(got) == 0) || (len(got) == 1 && got[0] != s.StudyDate) {
			e.Errorf("session.date of session %s/%s is %v, the catalog holds %q", s.SubjectLabel, s.Label, got, s.StudyDate)
		}
	}
	subjects, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSubject, Fields: []string{"subject.label"}, Page: master.Page{Limit: 100}, Now: T0})
	e.ok("Search subjects with fields", err)
	for i, s := range subjects.Subjects {
		if got := subjects.Values[i]["subject.label"]; !slices.Equal(got, []string{s.Label}) {
			e.Errorf("subject.label of subject %s is %v", s.Label, got)
		}
	}

	for _, c := range []struct {
		level  query.Level
		fields []string
		in     string
	}{
		{query.LevelSession, []string{"Modality"}, "below"},
		{query.LevelSubject, []string{"session.date"}, "below"},
		{query.LevelScan, []string{"PatientBirthDate"}, "not a search field"},
		{query.LevelScan, []string{"Modality ==="}, ""},
	} {
		_, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: c.level, Fields: c.fields, Page: master.Page{Limit: 3}, Now: T0})
		if fault.KindOf(err) != fault.Invalid {
			e.Errorf("a search of %s asking for %v answers %v, want Invalid", c.level, c.fields, err)
		}
	}
}

// archiveMixed archives a study like archiveStudy, with the scans named in
// plain recording no profile (archived as received) and the others recording
// the study's profile, so one session can hold both.
func (e *penv) archiveMixed(s studySpec, plain map[string]bool) {
	e.Helper()
	r, _, err := e.p.OpenReception(e.ctx, s.receiver, uidOf(1, s.study), e.id("rc"), at(s.at-5))
	e.ok("OpenReception", err)
	var files []tenant.ReceivedFile
	for i, sc := range s.scans {
		for k := range sc.instances {
			uid := instanceOf(s.study, i, k)
			files = append(files, tenant.ReceivedFile{
				ReceptionID: r.ID, SOPInstanceUID: uid, SeriesUID: seriesOf(s.study, i), StudyUID: r.StudyUID,
				SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1",
				Size: int64(500 + s.study*10 + i*3 + k), SHA256: sum(s.study*1000 + i*100 + k), Incoming: fmt.Sprintf("%s/%s.dcm", r.ID, uid),
				Caller: tenant.Caller{CallingAETitle: "SCANNER1", CalledAETitle: "ARCHIVE", Address: "192.0.2.7:51234"}, Association: "assoc1",
			})
		}
	}
	_, err = e.p.AddReceivedFiles(e.ctx, files, at(s.at-4), nil)
	e.ok("AddReceivedFiles", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quiet, At: at(s.at - 3)}, nil)
	e.ok("StepReception quiet", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Identify, At: at(s.at - 2),
		SubjectLabel: s.subject, SessionLabel: s.session, Storage: "store"}, nil)
	e.ok("StepReception identify", err)
	for i, sc := range s.scans {
		var part []tenant.ReceivedFile
		for _, f := range files {
			if f.SeriesUID == seriesOf(s.study, i) {
				part = append(part, f)
			}
		}
		profile := s.profile
		if plain[sc.label] {
			profile = tenant.ProfileRef{}
		}
		e.row = sc.row
		e.commitValuesWith(profile, r, label.Path{Subject: s.subject, Session: s.session, Scan: sc.label}, s.at+i,
			tenant.ScanValuesOf(s.date, sc.modality, sc.description, numberText(sc)), part)
		e.row = search.Row{}
	}
}

// testSearchHidesWhatASubjectTotals guards a search that hides the rows
// archived as received (SearchQuery.Hide) against what a subject's totals and
// a scan's session fields would give away: a subject none of whose sessions
// is seen is not listed; one with some is answered the sessions, instances
// and bytes of those alone; and a scan archived de-identified in a session
// that also holds a scan archived as received gets no value of its session.
// A search that hides nothing answers the whole.
func testSearchHidesWhatASubjectTotals(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	deid := e.deidProfile()
	row := func() search.Row { return search.Extract(dataSetOf(e, map[string]string{"Modality": "MR"}), "2.25.9") }
	scans := func(labels ...string) (out []scanSpec) {
		for _, l := range labels {
			out = append(out, scanSpec{label: l, instances: 2, row: row()})
		}
		return out
	}
	e.archiveMixed(studySpec{receiver: "recv-a", subject: "sub-only", session: "plain", study: 201, at: 10, date: "20240101", scans: scans("a")}, nil)
	e.archiveMixed(studySpec{receiver: "recv-a", subject: "sub-both", session: "deid", study: 202, at: 20, date: "20240202", profile: deid, scans: scans("b")}, nil)
	e.archiveMixed(studySpec{receiver: "recv-a", subject: "sub-both", session: "plain", study: 203, at: 30, date: "20240303", scans: scans("c", "c2")}, nil)
	e.archiveMixed(studySpec{receiver: "recv-a", subject: "sub-mixed", session: "mix", study: 204, at: 40, date: "20240404", profile: deid, scans: scans("d", "e")},
		map[string]bool{"e": true})

	subjects := func(hide bool) map[string]tenant.CatalogSubject {
		r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSubject, Hide: hide, Page: master.Page{Limit: 100}, Count: true, CountRows: 100, Now: T0})
		e.ok("Search subjects", err)
		out := map[string]tenant.CatalogSubject{}
		for _, s := range r.Subjects {
			out[s.Label] = s
		}
		if r.Total != int64(len(out)) {
			e.Errorf("a search of subjects (hiding %v) counts %d and lists %d", hide, r.Total, len(out))
		}
		return out
	}
	all, seen := subjects(false), subjects(true)
	if len(all) != 3 || all["sub-both"].Sessions != 2 || all["sub-both"].Instances != 6 {
		e.Fatalf("the subjects of a search hiding nothing are %v, want three, sub-both with 2 sessions and 6 instances", all)
	}
	if _, ok := seen["sub-only"]; ok || len(seen) != 1 {
		e.Errorf("the subjects a caller who may not learn originals finds are %v, want sub-both alone: the others hold nothing it may see", seen)
	}
	sessions, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSession, Hide: true, Page: master.Page{Limit: 100}, Now: T0})
	e.ok("Search sessions", err)
	if len(sessions.Sessions) != 1 {
		e.Fatalf("the sessions seen are %v, want sub-both/deid alone", sessionPaths(sessions.Sessions))
	}
	only := sessions.Sessions[0]
	if got := seen["sub-both"]; got.Sessions != 1 || got.Instances != only.Instances || got.Bytes != only.Bytes {
		e.Errorf("sub-both is answered %d sessions, %d instances and %d bytes, want those of its session seen: 1, %d and %d",
			got.Sessions, got.Instances, got.Bytes, only.Instances, only.Bytes)
	}

	fields := []string{"session.date", "session.receiver", "calling_ae", "called_ae", "subject.label"}
	valuesOf := func(hide bool) map[string]tenant.SearchValues {
		r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelScan, Fields: fields, Hide: hide, Page: master.Page{Limit: 100}, Now: T0})
		e.ok("Search scans with fields", err)
		out := map[string]tenant.SearchValues{}
		for i, s := range r.Scans {
			out[s.SubjectLabel+"/"+s.SessionLabel+"/"+s.Label] = r.Values[i]
		}
		return out
	}
	plain, hidden := valuesOf(false), valuesOf(true)
	if len(plain["sub-mixed/mix/d"]["session.date"]) != 1 || len(plain["sub-mixed/mix/d"]["session.receiver"]) != 1 {
		e.Fatalf("a search hiding nothing answers %v for a scan of the mixed session, want its session's date and receiver", plain["sub-mixed/mix/d"])
	}
	if _, ok := hidden["sub-mixed/mix/e"]; ok {
		e.Errorf("a search hiding originals answers the scan archived as received")
	}
	d := hidden["sub-mixed/mix/d"]
	for _, f := range []string{"session.date", "session.receiver", "calling_ae", "called_ae"} {
		if len(d[f]) != 0 {
			e.Errorf("%s of a scan in a session archived as received is %v for a caller who may not learn originals, want none", f, d[f])
		}
	}
	if !slices.Equal(d["subject.label"], []string{"sub-mixed"}) {
		e.Errorf("subject.label of that scan is %v, want sub-mixed: a label the archive gave", d["subject.label"])
	}
	if b := hidden["sub-both/deid/b"]; len(b["session.date"]) != 1 || len(b["session.receiver"]) != 1 {
		e.Errorf("the values of a scan in a session seen are %v, want its session's date and receiver", b)
	}
}
