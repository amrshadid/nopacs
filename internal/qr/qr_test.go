// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// identifier makes a C-FIND identifier of the level and keys, each a tag
// and its value as text.
func identifier(t *testing.T, level string, keys map[uint32]string) *dataset.Dataset {
	t.Helper()
	ds := dataset.NewDataset()
	_ = ds.Add(dataelem.NewDataElement(tag.Tag(0x00080052), dataelem.CS, level))
	for k, v := range keys {
		if err := ds.Add(dataelem.NewDataElement(tag.Tag(k), dataelem.VR(tag.Tag(k).GetVR()), v)); err != nil {
			t.Fatal(err)
		}
	}
	return ds
}

// TestConditionPartsMapKeysOntoTheSearch guards the mapping of a C-FIND's
// keys onto the search: Patient ID on the patient's label, exact and found
// by its folded index; a list of Study Instance UIDs on the study's UID;
// Modalities in Study as a series of the modality; a date range on the
// study's date; a series-level attribute reached through "has" from a
// study; a key no search field holds, and a universal key, left out.
func TestConditionPartsMapKeysOntoTheSearch(t *testing.T) {
	ds := identifier(t, "STUDY", map[uint32]string{
		0x00100020: "SUBJ-1", 0x0020000D: `1.2.3\1.2.4`, 0x00080061: "MR", 0x00080020: "20240101-20240131",
		0x00080050: "ACC*", 0x00081030: "", 0x00080090: "Z*",
	})
	keys, _, err := keysOf(ds, Agreed{})
	if err != nil {
		t.Fatal(err)
	}
	parts, err := conditionParts(query.LevelStudy, keys, func(uint32) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range parts {
		got[p.field] = query.Print(p.node)
	}
	want := map[string]string{
		// A label has an exact index of its own, so Patient ID's single
		// value matching (PS3.4 C.2.2.2.1) is the exact comparison alone.
		"patient.label":   `has patient (patient.label == "SUBJ-1")`,
		"study.study_uid": `study.study_uid in ("1.2.3", "1.2.4")`,
		"Modality":        `has series (Modality == "MR")`,
		"study.date":      `study.date between 2024-01-01 and 2024-01-31`,
		"AccessionNumber": `has series (AccessionNumber like "ACC*")`,
	}
	if len(got) != len(want) {
		t.Errorf("parts %v, want %v", got, want)
	}
	for f, w := range want {
		if got[f] != w {
			t.Errorf("%s: %s, want %s", f, got[f], w)
		}
	}
}

// TestConditionPartsRefuseABadValue guards that a value its attribute's VR
// cannot take is the refusal A900, naming the key and not the value.
func TestConditionPartsRefuseABadValue(t *testing.T) {
	keys, _, err := keysOf(identifier(t, "STUDY", map[uint32]string{0x00080020: "SECRETVALUE"}), Agreed{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = conditionParts(query.LevelStudy, keys, func(uint32) bool { return true })
	var r *Refusal
	if !errors.As(err, &r) || r.Status != StatusIdentifierDoesNotMatch || !strings.Contains(r.Comment, "StudyDate") || strings.Contains(r.Comment, "SECRET") {
		t.Fatalf("got %v, want A900 naming StudyDate without its value", err)
	}
}

// TestStateOf guards how a retrieve's job ends: canceled on its
// requestor's cancel, failed when its receiver stopped or nothing went,
// partial when some failed or never went, done when every instance went.
func TestStateOf(t *testing.T) {
	cases := []struct {
		planned, sent, refused int64
		canceled, stopped      bool
		state                  tenant.JobState
		reason                 string
	}{
		{3, 3, 0, false, false, tenant.JobDone, ""},
		{3, 2, 1, false, false, tenant.JobPartial, ""},
		{3, 2, 0, false, false, tenant.JobPartial, tenant.JobReasonQRNotSent},
		{3, 0, 3, false, false, tenant.JobFailed, tenant.JobReasonQRNotSent},
		{3, 1, 0, true, false, tenant.JobCanceled, tenant.JobReasonCanceled},
		{3, 1, 0, true, true, tenant.JobFailed, tenant.JobReasonQRStopped},
	}
	for _, c := range cases {
		state, reason := stateOf(c.planned, c.sent, c.refused, c.canceled, c.stopped)
		if state != c.state || reason != c.reason {
			t.Errorf("%+v: %s %q", c, state, reason)
		}
	}
}

// TestEntryHoldsTagsNotValues guards a Query/Retrieve operation's audit
// entry: the receiver, the caller's AE title and address, the level, model
// and key tags, no key and no value of the identifier.
func TestEntryHoldsTagsNotValues(t *testing.T) {
	s, err := New(Config{Tenant: "lab", Store: func() (tenant.Pipeline, error) { return nil, errors.New("none") },
		Stores: func(tenant.Pipeline) *checkedread.Stores { return nil }, Settings: func(tenant.Pipeline) Settings { return nil },
		NewID: func() string { return "e1" }})
	if err != nil {
		t.Fatal(err)
	}
	r := Request{Receiver: tenant.Receiver{Name: "scanner"}, Model: matching.StudyRoot,
		Identifier: identifier(t, "STUDY", map[uint32]string{0x00100020: "SUBJ-SECRET", 0x00100010: "DOE^JANE"})}
	r.Caller.CallingAE = "VIEWER"
	e := s.entry(r, opFind, matching.LevelStudy, master.OutcomeDone, "", map[string]string{detailMatches: "2"})
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	if e.Method != "dimse.CFind" || e.Object != "scanner" || e.KeyID != "" || e.Details[detailCallingAE] != "VIEWER" ||
		e.Details[detailKeys] != "00080052,00100010,00100020" || e.Details[detailLevel] != "STUDY" || e.Details[detailModel] != "study_root" {
		t.Errorf("entry %+v", e)
	}
	b, _ := json.Marshal(e)
	if strings.Contains(string(b), "SECRET") || strings.Contains(string(b), "DOE") {
		t.Errorf("the entry holds a value of the identifier: %s", b)
	}
}

// TestRequestBlockIsClosed guards who may ask: a caller the block does not
// list, a service or a model it does not turn on, and a receiver with no
// block, are each refused "not permitted" before anything is read.
func TestRequestBlockIsClosed(t *testing.T) {
	q := &tenant.QueryRetrieve{Find: true, StudyRoot: true, Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER"}})}
	r := Request{Receiver: tenant.Receiver{DIMSE: tenant.DIMSEReceiver{QueryRetrieve: q}}, Model: matching.StudyRoot}
	r.Caller.CallingAE = "VIEWER"
	if _, _, err := r.block(opFind); err != nil {
		t.Fatalf("the listed caller's C-FIND: %v", err)
	}
	refused := func(what string, r Request, op string) {
		t.Helper()
		_, _, err := r.block(op)
		var rf *Refusal
		if !errors.As(err, &rf) || rf.Status != StatusUnableToProcess || rf.Comment != commentNotPermitted {
			t.Errorf("%s: %v, want not permitted", what, err)
		}
	}
	other := r
	other.Caller.CallingAE = "MODALITY"
	refused("another caller", other, opFind)
	refused("a move the block does not turn on", r, opMove)
	patient := r
	patient.Model = matching.PatientRoot
	refused("a model the block does not turn on", patient, opFind)
	none := r
	none.Receiver.DIMSE.QueryRetrieve = nil
	refused("a receiver with no block", none, opFind)
}

// TestLineAndPersonNamesReadTheMetadata guards what is read from a series'
// metadata file: an instance's SOP class, Instance Number (written as a
// number or a string) and stored transfer syntax; and a person's name with
// its component groups joined by "=", which the search tables keep apart.
func TestLineAndPersonNamesReadTheMetadata(t *testing.T) {
	in := sidecar.Instance{TransferSyntax: "1.2.840.10008.1.2.1", Dataset: json.RawMessage(`{"00080016":{"vr":"UI","Value":["1.2.840.10008.5.1.4.1.1.4"]},` +
		`"00200013":{"vr":"IS","Value":[7]},"00100010":{"vr":"PN","Value":[{"Alphabetic":"Smith^Ann","Ideographic":"Smith^Anne"}]}}`)}
	l := lineOf(in)
	if l.sopClass != "1.2.840.10008.5.1.4.1.1.4" || l.instanceNumber != "7" || l.syntax != "1.2.840.10008.1.2.1" {
		t.Errorf("line %+v", l)
	}
	if s := firstText([]json.RawMessage{json.RawMessage(`"12"`)}); s != "12" {
		t.Errorf("a number written as a string reads %q", s)
	}
	if lineOf(sidecar.Instance{TransferSyntax: "1.2.840.10008.1.2"}).sopClass != "" {
		t.Error("a line without its data set reads a SOP class")
	}
}

// fakeStore is the tenant database a retrieve's run is given: its jobs
// only, recorded, the rest of the port left to the embedded interface.
type fakeStore struct {
	tenant.Pipeline
	tenant.Events
	// events are the events appended.
	events  []tenant.EventRecord
	mu      sync.Mutex
	started []tenant.QRJobStart
	// progress are the writes of retrieves' progress.
	progress []tenant.QRJobProgress
	ended    []tenant.QRJobEnd
	audits   []master.AuditEntry
	// series is how many series Search finds; searches counts its calls.
	seriesList, searches int
	// studies is how many studies a search of studies finds, each with
	// one series that a search of series finds by its Study Instance UID;
	// seriesSearches counts the searches of series.
	studies, seriesSearches int
	// conditions are the conditions searched, printed.
	conditions []string
	// maxMatches is qr.max-matches; zero is 100.
	maxMatches int
	// headerLimit is receiver.header-limit; zero is 256 MiB.
	headerLimit int64
	// running are the retrieves running, by receiver; receivers the
	// receivers the tenant has; failedFor the receivers FailQRJobs failed
	// the retrieves of.
	running   map[string][]tenant.QRJob
	receivers map[string]tenant.Receiver
	failedFor []string
}

// FailQRJobs fails the receiver's running retrieves, keeping the entry of
// each.
func (f *fakeStore) FailQRJobs(_ context.Context, receiver, _ string, _ time.Time, entry func(tenant.QRJob) master.AuditEntry) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	jobs := f.running[receiver]
	for _, j := range jobs {
		j.Job.State = tenant.JobFailed
		f.audits = append(f.audits, entry(j))
	}
	delete(f.running, receiver)
	f.failedFor = append(f.failedFor, receiver)
	return int64(len(jobs)), nil
}

// AppendEvents keeps the events the server reports.
func (f *fakeStore) AppendEvents(_ context.Context, events []tenant.EventAppend) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range events {
		f.events = append(f.events, e.Event)
	}
	return len(events), nil
}

// QRJobReceivers answers the receivers with a retrieve running.
func (f *fakeStore) QRJobReceivers(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.running)), nil
}

// Receiver answers the receiver of that name, NotFound for none.
func (f *fakeStore) Receiver(_ context.Context, name string) (tenant.Receiver, error) {
	r, ok := f.receivers[name]
	if !ok {
		return r, fault.New(fault.NotFound, "no receiver")
	}
	return r, nil
}

func (f *fakeStore) StartQRJob(_ context.Context, s tenant.QRJobStart) (tenant.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, s)
	return tenant.Job{ID: s.ID, Kind: s.Kind, State: tenant.JobRunning}, s.Validate()
}

// Search answers a search of series from f.series, page by page, counting the
// pages read. A condition past the bounds of one is refused, as a database
// refuses it (query.Check).
func (f *fakeStore) Search(_ context.Context, q tenant.SearchQuery) (tenant.SearchResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searches++
	f.conditions = append(f.conditions, query.Print(q.Condition))
	if q.Condition != nil {
		if err := query.Check(q.Condition); err != nil {
			return tenant.SearchResult{}, fault.Wrap(fault.Invalid, err, err.Error())
		}
	}
	from := 0
	if q.Page.Cursor != "" {
		from, _ = strconv.Atoi(q.Page.Cursor)
	}
	var out tenant.SearchResult
	if q.Level == query.LevelSeries {
		f.seriesSearches++
	}
	if f.studies > 0 {
		return f.studyRows(q, from), nil
	}
	for i := from; i < f.seriesList && i < from+q.Page.Limit; i++ {
		out.Series = append(out.Series, tenant.CatalogSeries{Label: "ser-" + strconv.Itoa(i)})
		out.Values = append(out.Values, tenant.SearchValues{})
	}
	if from+q.Page.Limit < f.seriesList {
		out.Next = strconv.Itoa(from + q.Page.Limit)
	}
	return out, nil
}

// studyRows answers a search of studies with f.studies studies, and
// one of series with the series of each study whose Study Instance UID the
// condition or the query names.
func (f *fakeStore) studyRows(q tenant.SearchQuery, from int) tenant.SearchResult {
	var out tenant.SearchResult
	cond := query.Print(q.Condition)
	n := 0
	for i := 0; i < f.studies; i++ {
		uid := "1.2.3." + strconv.Itoa(i+1)
		if q.Level == query.LevelStudy {
			if i >= from && i < from+q.Page.Limit {
				out.Studies = append(out.Studies, tenant.CatalogStudy{StudyUID: uid, PatientLabel: "S1", Series: 1})
			}
			continue
		}
		if q.StudyUID != uid && !strings.Contains(cond, `"`+uid+`"`) {
			continue
		}
		if n >= from && n < from+q.Page.Limit {
			out.Series = append(out.Series, tenant.CatalogSeries{PatientLabel: "S1", Label: "ser-" + strconv.Itoa(i)})
			out.Values = append(out.Values, tenant.SearchValues{"study.study_uid": {uid}, "PatientSex": {"F"}})
		}
		n++
	}
	if q.Level == query.LevelStudy && from+q.Page.Limit < f.studies {
		out.Next = strconv.Itoa(from + q.Page.Limit)
	}
	return out
}

func (f *fakeStore) RecordQRJob(_ context.Context, p tenant.QRJobProgress) (tenant.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.progress = append(f.progress, p)
	return tenant.Job{ID: p.ID}, p.Validate()
}

func (f *fakeStore) EndQRJob(_ context.Context, e tenant.QRJobEnd, a master.AuditEntry) (tenant.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ended = append(f.ended, e)
	f.audits = append(f.audits, a)
	return tenant.Job{ID: e.ID, State: e.State}, a.Validate()
}

// fakeSettings are fixed settings; zero per-caller bounds are 64
// associations and 10,000 C-FINDs a minute.
type fakeSettings struct {
	matches, retrieves, associations, finds int
	headerLimit                             int64
}

func (s fakeSettings) QRMaxMatches(context.Context) (int, error)   { return s.matches, nil }
func (s fakeSettings) QRMaxRetrieves(context.Context) (int, error) { return s.retrieves, nil }
func (s fakeSettings) FailuresKept(context.Context) (int, error)   { return 100, nil }
func (s fakeSettings) QRCallerAssociations(context.Context) (int, error) {
	return cmp.Or(s.associations, 64), nil
}
func (s fakeSettings) HeaderLimit(context.Context) (int64, error) {
	return cmp.Or(s.headerLimit, 256<<20), nil
}
func (s fakeSettings) QRCallerFindsPerMinute(context.Context) (int, error) {
	return cmp.Or(s.finds, 10000), nil
}

// runService returns a service over the fake store, whose retrieves wait a
// millisecond for the library's outcome of their last instance.
func runService(t *testing.T, st *fakeStore, retrieves int) *Service {
	t.Helper()
	n := 0
	s, err := New(Config{Tenant: "lab", Store: func() (tenant.Pipeline, error) { return st, nil },
		Stores: func(p tenant.Pipeline) *checkedread.Stores {
			return checkedread.NewStores(place.Opener{}, nil, p, "lab")
		},
		Settings: func(tenant.Pipeline) Settings {
			return fakeSettings{matches: cmp.Or(st.maxMatches, 100), retrieves: retrieves, headerLimit: st.headerLimit}
		},
		NewID: func() string {
			n++
			return "id" + strconv.Itoa(n)
		}, Now: func() time.Time { return time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	s.seams.closeWait = time.Millisecond
	return s
}

// plannedRetrieval returns a C-MOVE's plan of n instances to the sender
// viewer, as Plan would make it.
func plannedRetrieval(s *Service, st *fakeStore, n int) *Retrieval {
	rv := &Retrieval{s: s, p: st, level: matching.LevelStudy, Destination: tenant.Sender{Name: "viewer"}}
	rv.r.Receiver.Name = "scanner"
	rv.r.Caller.CallingAE = "VIEWER"
	rv.r.Identifier = dataset.NewDataset()
	for i := 0; i < n; i++ {
		rv.items = append(rv.items, planned{class: "1.2.840.10008.5.1.4.1.1.4", syntax: "1.2.840.10008.1.2.1",
			in: tenant.SeriesInstance{SOPInstanceUID: "1.2.3." + string(rune('1'+i)), Size: 10}})
	}
	return rv
}

// TestRunRecordsWhatWent guards a retrieve's job: made running with what
// it plans, ended failed when the library reported none of its instances
// sent, canceled when its requestor canceled,
// each end written with the operation's audit entry; and a retrieve past
// qr.max-retrieves refused A702 before its job is made.
func TestRunRecordsWhatWent(t *testing.T) {
	st := &fakeStore{}
	s := runService(t, st, 1)
	handed := 0
	err := s.Run(t.Context(), plannedRetrieval(s, st, 2), func(Item) error { handed++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if handed != 2 || len(st.started) != 1 || st.started[0].Instances != 2 || st.started[0].Destination != "viewer" || st.started[0].Kind != tenant.JobQRMove {
		t.Fatalf("handed %d; started %+v", handed, st.started)
	}
	if e := st.ended[0]; e.State != tenant.JobFailed || e.Reason != tenant.JobReasonQRNotSent {
		t.Errorf("a retrieve none of whose instances was reported sent ended %+v", e)
	}
	if a := st.audits[0]; a.Method != "dimse.CMove" || a.Outcome != master.OutcomeFailed || a.Details[detailSent] != "0" || a.Details[detailJob] == "" {
		t.Errorf("its audit entry %+v", a)
	}

	ctx, cancel := context.WithCancel(t.Context())
	err = s.Run(ctx, plannedRetrieval(s, st, 3), func(Item) error { cancel(); return ctx.Err() })
	if err != nil || st.ended[1].State != tenant.JobCanceled {
		t.Errorf("a canceled retrieve: %v, ended %+v", err, st.ended[1:])
	}

	s.running = 1 // one retrieve runs: the limit is one.
	err = s.Run(t.Context(), plannedRetrieval(s, st, 1), func(Item) error { return nil })
	var r *Refusal
	if !errors.As(err, &r) || r.Status != StatusOutOfResourcesSubOperations || len(st.started) != 2 {
		t.Errorf("a retrieve past the limit: %v, jobs made %d", err, len(st.started))
	}
}

// TestAMoveRecordsTheTitleItCallsUnder guards the audit entry of a C-MOVE
// under move_as_called: it names the title its destination was called under,
// the receiver's, beside the caller's own. A move without the switch, and a
// C-GET, which calls nobody, name none.
func TestAMoveRecordsTheTitleItCallsUnder(t *testing.T) {
	for _, c := range []struct {
		name          string
		get, asCalled bool
		want          string
	}{{"move as called", false, true, "ARCHIVE"}, {"move as the sender", false, false, ""}, {"get", true, true, ""}} {
		st := &fakeStore{}
		s := runService(t, st, 1)
		rv := plannedRetrieval(s, st, 1)
		if c.get {
			rv.r.Get, rv.Destination = true, tenant.Sender{}
		}
		rv.r.Receiver.DIMSE = tenant.DIMSEReceiver{AETitle: "ARCHIVE", QueryRetrieve: &tenant.QueryRetrieve{Move: true, Get: true, MoveAsCalled: c.asCalled}}
		if err := s.Run(t.Context(), rv, func(Item) error { return nil }); err != nil {
			t.Fatal(err)
		}
		d := st.audits[0].Details
		if got, has := d["calling_as"]; got != c.want || has != (c.want != "") || d["calling_ae"] != "VIEWER" {
			t.Errorf("%s: the entry says calling_as %q and calling_ae %q, want %q and VIEWER", c.name, got, d["calling_ae"], c.want)
		}
	}
}

// getRequest is a C-GET in Patient Root of the identifier, from a caller
// the block lists.
func getRequest(t *testing.T, level string, keys map[uint32]string) RetrieveRequest {
	t.Helper()
	q := &tenant.QueryRetrieve{Get: true, PatientRoot: true, AllowIdentified: true, Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER"}})}
	r := RetrieveRequest{Get: true, Request: Request{Receiver: tenant.Receiver{Name: "scanner", DIMSE: tenant.DIMSEReceiver{QueryRetrieve: q}},
		Model: matching.PatientRoot, Identifier: identifier(t, level, keys)}}
	r.Caller.CallingAE = "VIEWER"
	return r
}

// TestPlanRefusesAPatternOfAUniqueKey guards that a retrieve names what it
// retrieves by exact unique keys (PS3.4 C.2.2.1.1, C.4.2.1.4.1): a Patient
// ID that is universal, a wildcard or a list, and a UID with a wildcard, are
// refused A900 before the catalog is read, so one request cannot retrieve
// every patient of the tenant; an exact Patient ID is planned.
func TestPlanRefusesAPatternOfAUniqueKey(t *testing.T) {
	st := &fakeStore{}
	s := runService(t, st, 1)
	for _, keys := range []map[uint32]string{
		{tagPatientID: "*"}, {tagPatientID: "S*"}, {tagPatientID: "SUBJ-?"},
	} {
		_, err := s.Plan(t.Context(), getRequest(t, "PATIENT", keys))
		var r *Refusal
		if !errors.As(err, &r) || r.Status != StatusIdentifierDoesNotMatch {
			t.Errorf("%v: %v, want A900", keys, err)
		}
	}
	_, err := s.Plan(t.Context(), getRequest(t, "STUDY", map[uint32]string{tagPatientID: "S1", tagStudyInstanceUID: "1.2.*"}))
	var r *Refusal
	if !errors.As(err, &r) || r.Status != StatusIdentifierDoesNotMatch {
		t.Errorf("a UID with a wildcard: %v, want A900", err)
	}
	if st.searches != 0 {
		t.Errorf("a refused identifier read the catalog %d times", st.searches)
	}
	rv, err := s.Plan(t.Context(), getRequest(t, "PATIENT", map[uint32]string{tagPatientID: "S1"}))
	if err != nil || rv.Count() != 0 || st.searches != 1 {
		t.Errorf("an exact Patient ID: %v, %d searches", err, st.searches)
	}
}

// TestANameIsAnsweredOfALongHeader guards that a study whose first
// instance has a header too long for its series' metadata line keeps its
// Patient's Name in a C-FIND: the line omits the data set, and the name was
// then read as absent, so the answer held none and a search by that name
// found no study. A line with its data set still has the last word, a name
// it lacks included.
func TestANameIsAnsweredOfALongHeader(t *testing.T) {
	const name uint32 = 0x00100010
	tags := []uint32{name}
	for what, c := range map[string]struct {
		line sidecar.Instance
		want string
	}{
		"a data set omitted": {sidecar.Instance{DatasetOmitted: true}, "Doe^Jane"},
		"a data set with the name": {sidecar.Instance{Dataset: json.RawMessage(
			`{"00100010":{"vr":"PN","Value":[{"Alphabetic":"Doe^Jane","Ideographic":"山田"}]}}`)}, "Doe^Jane=山田"},
		"a data set without the name": {sidecar.Instance{Dataset: json.RawMessage(`{"00080060":{"vr":"CS","Value":["KO"]}}`)}, ""},
	} {
		row := studyCandidate(tenant.CatalogStudy{StudyUID: "1.2.3"}, tenant.SearchValues{"PatientName": {"Doe^Jane"}})
		row.setPersonNames(tags, namesOf(c.line, tags))
		if row[name] != c.want {
			t.Errorf("%s: answered %q, want %q", what, row[name], c.want)
		}
	}
}

// TestAnUnmatchedKeyFiltersNothing guards that an optional key a study's
// answer does not hold (Body Part Examined, a series' attribute), which is
// answered empty with FF01, is left out of the search too, so no study is
// dropped for a value the answer never shows.
func TestAnUnmatchedKeyFiltersNothing(t *testing.T) {
	st := &fakeStore{}
	s := runService(t, st, 1)
	q := &tenant.QueryRetrieve{Find: true, StudyRoot: true, AllowIdentified: true, Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER"}})}
	r := Request{Receiver: tenant.Receiver{Name: "scanner", DIMSE: tenant.DIMSEReceiver{QueryRetrieve: q}}, Model: matching.StudyRoot,
		Identifier: identifier(t, "STUDY", map[uint32]string{tagStudyInstanceUID: "", 0x00180015: "HEAD", 0x00080020: "20240101"})}
	r.Caller.CallingAE = "VIEWER"
	if err := s.Find(t.Context(), r, func(*dataset.Dataset, bool) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(st.conditions) == 0 || strings.Contains(st.conditions[0], "BodyPartExamined") || !strings.Contains(st.conditions[0], "study.date") {
		t.Errorf("searched %v, want the date and not the unmatched key", st.conditions)
	}
}

// TestPlanStopsAtItsBound guards that a retrieve naming more series than
// qr.max-matches allows is refused A700 at the first page past the bound,
// never paged whole into memory.
func TestPlanStopsAtItsBound(t *testing.T) {
	st := &fakeStore{seriesList: 5000}
	s := runService(t, st, 1)
	_, err := s.Plan(t.Context(), getRequest(t, "PATIENT", map[uint32]string{tagPatientID: "S1"}))
	var r *Refusal
	if !errors.As(err, &r) || r.Status != StatusOutOfResources {
		t.Fatalf("got %v, want A700", err)
	}
	if st.searches != 1 {
		t.Errorf("read %d pages of series, want the one past the bound of 100", st.searches)
	}
}

// findRequest returns a Study Root C-FIND of the level from VIEWER, which
// the receiver's block admits.
func findRequest(t *testing.T, level string, keys map[uint32]string) Request {
	t.Helper()
	q := &tenant.QueryRetrieve{Find: true, StudyRoot: true, AllowIdentified: true, Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER"}})}
	r := Request{Receiver: tenant.Receiver{Name: "scanner", DIMSE: tenant.DIMSEReceiver{QueryRetrieve: q}}, Model: matching.StudyRoot,
		Identifier: identifier(t, level, keys)}
	r.Caller.CallingAE = "VIEWER"
	return r
}

// TestFindBoundsTheRowsItReads guards that a C-FIND whose rows the search
// returns but the matcher drops (here every series, of no modality, for a
// key on MR) ends A700 "narrow the query" after ten times qr.max-matches
// rows, never reading the whole tenant for no match.
func TestFindBoundsTheRowsItReads(t *testing.T) {
	st := &fakeStore{seriesList: 5000}
	s := runService(t, st, 1)
	err := s.Find(t.Context(), findRequest(t, "SERIES", map[uint32]string{tagStudyInstanceUID: "1.2.3", tagModality: "MR"}),
		func(*dataset.Dataset, bool) error { return nil })
	var r *Refusal
	if !errors.As(err, &r) || r.Status != StatusOutOfResources || !strings.Contains(r.Comment, "narrow the query") {
		t.Fatalf("got %v, want A700 asking to narrow the query", err)
	}
	if st.searches > 1000/searchPage+1 {
		t.Errorf("read %d pages, want at most those of 1,000 rows", st.searches)
	}
}

// TestFindReadsTheSeriesOfAPageTogether guards that a study's answer that
// needs a value held on its series (Patient's Sex) has it from one search
// of the series of as many studies of a page as one list holds, not one
// search a study, and that each study is answered its own series' value.
func TestFindReadsTheSeriesOfAPageTogether(t *testing.T) {
	st := &fakeStore{studies: 300, maxMatches: 1000}
	s := runService(t, st, 1)
	answered, withSex := 0, 0
	err := s.Find(t.Context(), findRequest(t, "STUDY", map[uint32]string{tagStudyInstanceUID: "", 0x00100040: ""}),
		func(ds *dataset.Dataset, _ bool) error {
			answered++
			if v, err := ds.GetTextValue(tag.Tag(0x00100040)); err == nil && strings.TrimSpace(v) == "F" {
				withSex++
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if answered != 300 || withSex != 300 {
		t.Errorf("answered %d studies, %d with their series' sex; want 300 and 300", answered, withSex)
	}
	if st.seriesSearches != 3 {
		t.Errorf("searched series %d times for 300 studies, want 3, one for each list of %d", st.seriesSearches, query.MaxListValues)
	}
}

// TestFindReadsNamesOnlyForARowTheOtherKeysMatch guards that a study's
// person names, read from its series' metadata file, are read only once the
// cheaper keys matched: here no study has the description asked, so no
// file is read (the fake storage has none, and a read would end the query
// C000).
func TestFindReadsNamesOnlyForARowTheOtherKeysMatch(t *testing.T) {
	st := &fakeStore{studies: 3}
	s := runService(t, st, 1)
	err := s.Find(t.Context(), findRequest(t, "STUDY", map[uint32]string{tagStudyInstanceUID: "", 0x00081030: "BRAIN", 0x00100010: "DOE^J*"}),
		func(*dataset.Dataset, bool) error { return nil })
	if err != nil {
		t.Fatalf("a query no study matches read a metadata file: %v", err)
	}
}

// TestFailOrphanedFailsWhatNoListenerRuns guards the server's start: the
// running retrieves of a receiver removed, disabled, or no longer
// answering C-MOVE or C-GET are failed, each with an audit entry naming
// the job, its caller and what it sent, while those of a receiver
// that still answers retrieves are left to its listener, which may be
// running them.
func TestFailOrphanedFailsWhatNoListenerRuns(t *testing.T) {
	move := &tenant.QueryRetrieve{Move: true, StudyRoot: true}
	job := func(id, receiver string, kind tenant.JobKind) tenant.QRJob {
		j := tenant.QRJob{CallingAE: "VIEWER", Address: "192.0.2.7:4000", Level: "STUDY"}
		j.Job = tenant.Job{ID: id, Kind: kind, Receiver: receiver, State: tenant.JobRunning}
		j.Job.Counts.Instances, j.Job.Counts.InstancesSent = 3, 2
		return j
	}
	st := &fakeStore{
		receivers: map[string]tenant.Receiver{
			"live": {Name: "live", Type: tenant.ReceiverDIMSE, Enabled: true, DIMSE: tenant.DIMSEReceiver{QueryRetrieve: move}},
			"off":  {Name: "off", Type: tenant.ReceiverDIMSE, Enabled: false, DIMSE: tenant.DIMSEReceiver{QueryRetrieve: move}},
			"noqr": {Name: "noqr", Type: tenant.ReceiverDIMSE, Enabled: true},
		},
		running: map[string][]tenant.QRJob{
			"live": {job("j1", "live", tenant.JobQRMove)}, "off": {job("j2", "off", tenant.JobQRGet)},
			"noqr": {job("j3", "noqr", tenant.JobQRMove)}, "gone": {job("j4", "gone", tenant.JobQRMove)},
		},
	}
	runService(t, st, 1).FailOrphaned(t.Context())
	if !slices.Equal(st.failedFor, []string{"gone", "noqr", "off"}) {
		t.Errorf("failed the retrieves of %v, want gone, noqr and off", st.failedFor)
	}
	if _, kept := st.running["live"]; !kept {
		t.Error("failed the retrieve of a receiver that still answers retrieves")
	}
	if len(st.audits) != 3 {
		t.Fatalf("wrote %d entries, want 3", len(st.audits))
	}
	for _, a := range st.audits {
		if a.Outcome != master.OutcomeFailed || a.Details[detailCallingAE] != "VIEWER" || a.Details["sent"] != "2" || a.Details[detailJob] == "" ||
			a.RemoteAddress != "192.0.2.7:4000" || a.Validate() != nil {
			t.Errorf("entry %+v", a)
		}
		if want := map[string]string{"off": opGet, "gone": opMove, "noqr": opMove}[a.Object]; a.Method != want {
			t.Errorf("entry of %s names %s, want %s", a.Object, a.Method, want)
		}
	}
}

// TestKeysMatchByValueAsASearchDoes guards that a C-FIND key on a number
// or a time means what it means in a QIDO-RS search: at the image level an
// Instance Number of "06" matches the instance numbered 6 (compared by
// value, not as text), and above it a key on a typed column of the search
// tables (Study Time, here with the trailing zeros the table cuts) is left to the search's exact
// comparison and not matched again as text against that value.
func TestKeysMatchByValueAsASearchDoes(t *testing.T) {
	keysAt := func(level string, k map[uint32]string) []matching.Key {
		keys, _, err := keysOf(identifier(t, level, k), Agreed{})
		if err != nil {
			t.Fatal(err)
		}
		return keys
	}
	image := keysAt("IMAGE", map[uint32]string{tagStudyInstanceUID: "1.2.3", tagSeriesInstanceUID: "1.2.3.4", tagInstanceNumber: "06"})
	exact, conds, err := exactKeys(matching.LevelImage, image, map[uint32]bool{}, nil)
	if err != nil || !exact[tagInstanceNumber] {
		t.Fatalf("image keys: %v, %v", exact, err)
	}
	row := candidate{tagStudyInstanceUID: "1.2.3", tagSeriesInstanceUID: "1.2.3.4", tagInstanceNumber: "6"}
	if ok, err := row.satisfies(conds); err != nil || !ok {
		t.Errorf("Instance Number 06 does not match the instance numbered 6: %v, %v", ok, err)
	}
	row[tagInstanceNumber] = "60"
	if ok, _ := row.satisfies(conds); ok {
		t.Error("Instance Number 06 matches the instance numbered 60")
	}
	if _, _, err := exactKeys(matching.LevelImage, keysAt("IMAGE", map[uint32]string{tagStudyInstanceUID: "1.2.3",
		tagSeriesInstanceUID: "1.2.3.4", tagInstanceNumber: "1*"}), map[uint32]bool{}, nil); err == nil {
		t.Error("a pattern in an Instance Number is not refused, as a search refuses it")
	}

	studyUID := keysAt("STUDY", map[uint32]string{tagStudyInstanceUID: "", 0x00080030: "223420.250000", 0x00081030: "BRAIN"})
	exact, _, err = exactKeys(matching.LevelStudy, studyUID, map[uint32]bool{}, nil)
	if err != nil || !exact[0x00080030] || exact[0x00081030] {
		t.Errorf("study keys left to the search: %v, %v; want Study Time and not Study Description", exact, err)
	}
}

// TestCallerBounds guards the bounds of one caller, by its address: a
// C-FIND past qr.caller-finds-per-minute is refused A700 until the minute
// ends, and an operation while the caller holds more associations than
// qr.caller-associations is refused A700 (C-FIND) or A702 (retrieve); each
// refusal is audited, and reported by the event qr_refused, the first at
// once and those after it within the minute reported once it is over.
func TestCallerBounds(t *testing.T) {
	st := &fakeStore{}
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	var audits []master.AuditEntry
	n := 0
	s, err := New(Config{Tenant: "lab", Store: func() (tenant.Pipeline, error) { return st, nil },
		Stores: func(p tenant.Pipeline) *checkedread.Stores {
			return checkedread.NewStores(place.Opener{}, nil, p, "lab")
		},
		Settings: func(tenant.Pipeline) Settings {
			return fakeSettings{matches: 100, retrieves: 1, associations: 1, finds: 2}
		},
		Audit: func(_ tenant.Pipeline, e master.AuditEntry) { audits = append(audits, e) },
		NewID: func() string {
			n++
			return "id" + strconv.Itoa(n)
		}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	addr := netip.MustParseAddr("192.0.2.7")
	find := func() error {
		r := findRequest(t, "STUDY", map[uint32]string{tagStudyInstanceUID: ""})
		r.Receiver.DIMSE.QueryRetrieve.Callers = tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "192.0.2.0/24"}})
		r.Caller.Address = addr
		return s.Find(t.Context(), r, func(*dataset.Dataset, bool) error { return nil })
	}
	status := func(err error) uint16 {
		var r *Refusal
		if errors.As(err, &r) {
			return r.Status
		}
		return 0
	}
	if err := find(); err != nil {
		t.Fatal(err)
	}
	if err := find(); err != nil {
		t.Fatal(err)
	}
	if got := status(find()); got != StatusOutOfResources {
		t.Errorf("the third C-FIND of the minute: %#x, want A700", got)
	}
	if got := status(find()); got != StatusOutOfResources {
		t.Errorf("the fourth C-FIND of the minute: %#x, want A700", got)
	}
	now = now.Add(time.Minute)
	if err := find(); err != nil {
		t.Errorf("a C-FIND of the next minute: %v", err)
	}
	s.Opened(addr, "")
	s.Opened(netip.MustParseAddr("::ffff:192.0.2.7"), "")
	if got := status(find()); got != StatusOutOfResources {
		t.Errorf("a C-FIND with two associations open: %#x, want A700", got)
	}
	get := getRequest(t, "PATIENT", map[uint32]string{tagPatientID: "S1"})
	get.Receiver.DIMSE.QueryRetrieve.Callers = tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "192.0.2.0/24"}})
	get.Caller.Address = addr
	if _, err := s.Plan(t.Context(), get); status(err) != StatusOutOfResourcesSubOperations {
		t.Errorf("a C-GET with two associations open: %v, want A702", err)
	}
	s.Closed(addr, "")
	if err := find(); err != nil {
		t.Errorf("a C-FIND with one association open: %v", err)
	}
	refused := 0
	for _, a := range audits {
		if a.Outcome == master.OutcomeRefused {
			refused++
		}
	}
	if refused != 4 {
		t.Errorf("%d refusals audited, want 4", refused)
	}
	var got []string
	for _, ev := range st.written(t, 3) {
		p := refusedOf(t, ev)
		got = append(got, string(p.Refusal)+"/"+string(p.Operation)+"/"+strconv.FormatInt(p.Count, 10)+"/"+p.Caller.Address)
	}
	// The fourth C-FIND's refusal, held within its minute, is reported by
	// the sweep once the minute is over, before the next refusal.
	want := []string{"caller_finds/find/1/192.0.2.7", "caller_finds/find/1/192.0.2.7", "caller_associations/find/1/192.0.2.7"}
	if !slices.Equal(got, want) {
		t.Errorf("events %v, want %v", got, want)
	}
}

// TestRefusedCallersAreSeen guards the refusals of who asked: a caller
// the block does not list, and one on plain TCP where the block requires
// TLS, are refused C000, audited, and reported by qr_refused with the
// refusal's kind; a caller named by certificate is admitted with it only.
func TestRefusedCallersAreSeen(t *testing.T) {
	st := &fakeStore{}
	s := runService(t, st, 1)
	cert := strings.Repeat("ab", 32)
	r := findRequest(t, "STUDY", map[uint32]string{tagStudyInstanceUID: ""})
	r.Receiver.DIMSE.QueryRetrieve.Callers = tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", CertificateSHA256: cert}})
	r.Receiver.DIMSE.QueryRetrieve.RequireTLS = true
	r.Caller.Address = netip.MustParseAddr("198.51.100.4")
	emit := func(*dataset.Dataset, bool) error { return nil }
	var rf *Refusal
	if err := s.Find(t.Context(), r, emit); !errors.As(err, &rf) || rf.Status != StatusUnableToProcess || rf.refusal != tenant.QRRefusedNotListed {
		t.Errorf("a caller without the certificate: %v", err)
	}
	r.Caller.CertificateSHA256 = cert
	if err := s.Find(t.Context(), r, emit); !errors.As(err, &rf) || rf.refusal != tenant.QRRefusedTLSRequired {
		t.Errorf("a caller with the certificate on plain TCP: %v", err)
	}
	r.Caller.TLS = true
	if err := s.Find(t.Context(), r, emit); err != nil {
		t.Errorf("a caller with the certificate over TLS: %v", err)
	}
	var kinds []tenant.QRRefusal
	for _, ev := range st.written(t, 2) {
		kinds = append(kinds, refusedOf(t, ev).Refusal)
	}
	if !slices.Equal(kinds, []tenant.QRRefusal{tenant.QRRefusedNotListed, tenant.QRRefusedTLSRequired}) {
		t.Errorf("events of %v, want not_listed then tls_required", kinds)
	}
}

// refusedOf returns the payload of an event of refused attempts.
func refusedOf(t *testing.T, ev tenant.EventRecord) tenant.QRRefused {
	t.Helper()
	var p tenant.QRRefused
	if ev.Type() != tenant.EventQRRefused || json.Unmarshal([]byte(ev.Payload()), &p) != nil {
		t.Fatalf("an event of type %s: %s", ev.Type(), ev.Payload())
	}
	return p
}

// TestPrepareMakesViewerIdentifiersFit guards what desktop viewers send
// that hierarchical matching would refuse: Horos's SERIES query with study
// keys, answered with those keys set aside; its IMAGE query of a whole
// study, with the series key empty or "*"; Slicer's series query with the
// patient's keys; Modality at the STUDY level read as Modalities in Study;
// Slicer's Patient ID in a Study Root retrieve, kept to be checked; a space
// in a name matching "^" too; and what stays refused: a PATIENT query on
// Study Root and a SERIES query without its study, C000 with the library's
// Error Comment, a wildcard unique key, A900, and an upper key in a
// retrieve, which stays strict, A900.
func TestPrepareMakesViewerIdentifiersFit(t *testing.T) {
	const studyUID, seriesUID = "1.2.3", "1.2.3.4"
	horos, err := prepare(identifier(t, "SERIES", map[uint32]string{tagStudyInstanceUID: studyUID, tagSeriesInstanceUID: "",
		0x00080090: "", 0x00324000: "", tagModality: ""}), matching.StudyRoot, matching.OperationFind, Agreed{})
	if err != nil || horos.level != matching.LevelSeries || len(horos.aside) != 1 || horos.aside[0].tag != 0x00080090 {
		t.Errorf("Horos's series query: %+v, %v", horos, err)
	}
	for _, universal := range []string{"", "*"} {
		if _, err := prepare(identifier(t, "IMAGE", map[uint32]string{tagStudyInstanceUID: studyUID, tagSeriesInstanceUID: universal, tagSOPInstanceUID: ""}),
			matching.StudyRoot, matching.OperationFind, Agreed{}); err != nil {
			t.Errorf("an IMAGE query of a whole study, series %q: %v", universal, err)
		}
	}
	slicer, err := prepare(identifier(t, "SERIES", map[uint32]string{tagStudyInstanceUID: studyUID, tagSeriesInstanceUID: "",
		tagPatientID: "S1", 0x00100010: ""}), matching.StudyRoot, matching.OperationFind, Agreed{})
	if err != nil || len(slicer.aside) != 2 || slicer.aside[0].tag != 0x00100010 || slicer.aside[1].tag != tagPatientID || slicer.aside[1].text != "S1" {
		t.Errorf("Slicer's series query with the patient's keys: %+v, %v", slicer.aside, err)
	}
	if _, has := slicer.ds.Get(tag.Tag(tagPatientID)); has {
		t.Error("a parent key set aside is still matched at the series level")
	}
	mod, err := prepare(identifier(t, "STUDY", map[uint32]string{tagStudyInstanceUID: "", tagModality: "CT"}), matching.StudyRoot, matching.OperationFind, Agreed{})
	if v, _ := textValue(mod.ds, tagModalitiesInStudy); err != nil || !mod.modality || v != "CT" {
		t.Errorf("Modality at the STUDY level: %+v %q, %v", mod, v, err)
	}
	get, err := prepare(identifier(t, "SERIES", map[uint32]string{tagStudyInstanceUID: studyUID, tagSeriesInstanceUID: seriesUID, tagPatientID: "S1"}),
		matching.StudyRoot, matching.OperationRetrieve, Agreed{})
	if err != nil || get.patientID != "S1" {
		t.Errorf("Slicer's retrieve with a Patient ID: %+v, %v", get, err)
	}
	name, err := prepare(identifier(t, "STUDY", map[uint32]string{tagStudyInstanceUID: "", 0x00100010: "john smith*"}), matching.StudyRoot, matching.OperationFind, Agreed{})
	if v, _ := textValue(name.ds, 0x00100010); err != nil || v != "john?smith*" {
		t.Errorf("a name with a space: %q, %v", v, err)
	}
	for what, c := range map[string]struct {
		level  string
		keys   map[uint32]string
		status uint16
	}{
		"a PATIENT query on Study Root":  {"PATIENT", map[uint32]string{tagPatientID: ""}, StatusUnableToProcess},
		"a SERIES query without a study": {"SERIES", map[uint32]string{tagSeriesInstanceUID: "", tagModality: "CT"}, StatusUnableToProcess},
		"a wildcard study key":           {"SERIES", map[uint32]string{tagStudyInstanceUID: "1.2*", tagSeriesInstanceUID: ""}, StatusIdentifierDoesNotMatch},
		"an IMAGE query without a study": {"IMAGE", map[uint32]string{tagSOPInstanceUID: "1.2.3.4.5"}, StatusUnableToProcess},
	} {
		_, err := prepare(identifier(t, c.level, c.keys), matching.StudyRoot, matching.OperationFind, Agreed{})
		var h *matching.HierarchyError
		var rel *matching.RelationalQueryError
		got := uint16(0)
		comment := ""
		switch {
		case errors.As(err, &rel):
			got, comment = rel.DIMSEStatus(), rel.Message
		case errors.As(err, &h):
			got, comment = h.DIMSEStatus(), h.Message
		}
		if got != c.status || comment == "" {
			t.Errorf("%s: %v (%#x), want %#x with a comment", what, err, got, c.status)
		}
	}
	var h *matching.HierarchyError
	if _, err := prepare(identifier(t, "SERIES", map[uint32]string{tagStudyInstanceUID: studyUID, tagSeriesInstanceUID: seriesUID, 0x00100010: ""}),
		matching.StudyRoot, matching.OperationRetrieve, Agreed{}); !errors.As(err, &h) {
		t.Errorf("a retrieve with a key of an upper level: %v, want A900", err)
	}
}

// written waits for the worker to write n events of refusals, and
// returns those written.
func (f *fakeStore) written(t *testing.T, n int) []tenant.EventRecord {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		got := slices.Clone(f.events)
		f.mu.Unlock()
		if len(got) >= n || time.Now().After(deadline) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// stuckEvents is a tenant database whose writes of events never end until
// released.
type stuckEvents struct {
	*fakeStore
	release chan struct{}
}

// AppendEvents waits for the release.
func (s stuckEvents) AppendEvents(ctx context.Context, events []tenant.EventAppend) (int, error) {
	select {
	case <-s.release:
	case <-ctx.Done():
	}
	return s.fakeStore.AppendEvents(ctx, events)
}

// TestRefusalsAreBoundedAndNeverWait guards the record of refused
// attempts against a flood of callers: the callers kept apart stay within
// maxRefusedKeys, the rest counted as others; one receiver queues at most
// maxEventsPerMinute events a minute; a database that does not answer
// holds no refusal up, its writes waiting in a bounded queue; and refusals
// held past their minute are reported by the sweep, and their callers then
// forgotten.
func TestRefusalsAreBoundedAndNeverWait(t *testing.T) {
	st := stuckEvents{fakeStore: &fakeStore{}, release: make(chan struct{})}
	s := runService(t, st.fakeStore, 1)
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	s.cfg.Now = func() time.Time { return now }
	r := Request{Receiver: tenant.Receiver{Name: "scanner"}}
	rf := &Refusal{Status: StatusUnableToProcess, Comment: commentNotPermitted, refusal: tenant.QRRefusedNotListed}
	start := time.Now()
	for i := range 6000 {
		r.Caller.Address = netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)})
		s.report(st, r, opAssociate, rf)
		s.report(st, r, opAssociate, rf)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("12,000 refusals took %v with the database not answering", d)
	}
	s.mu.Lock()
	kept, events := len(s.callers.refused), s.callers.events.n
	_, others := s.callers.refused[refusedKey{refusal: tenant.QRRefusedNotListed}]
	s.mu.Unlock()
	if kept > maxRefusedKeys+1 || !others {
		t.Errorf("kept %d callers apart (others counted: %v), want at most %d and the rest as others", kept, others, maxRefusedKeys)
	}
	if events != maxEventsPerMinute {
		t.Errorf("%d events in the minute, want %d", events, maxEventsPerMinute)
	}
	close(st.release)
	if got := st.written(t, maxEventsPerMinute); len(got) != maxEventsPerMinute {
		t.Errorf("%d events written, want %d", len(got), maxEventsPerMinute)
	}
	// An hour later, each sweep reports what waited, at most a minute's
	// events, and forgets the callers with nothing left.
	for range 200 {
		now = now.Add(time.Hour)
		s.mu.Lock()
		s.sweepLocked("scanner", now)
		s.mu.Unlock()
	}
	s.mu.Lock()
	kept = len(s.callers.refused)
	s.mu.Unlock()
	if kept != 0 {
		t.Errorf("%d callers kept after every refusal was reported and their windows ended", kept)
	}
}

// TestCallerBoundsFollowTheCaller guards who a bound counts: a caller with
// a certificate by its certificate, wherever it calls from, and one
// without by its address, an IPv6 one by its /64, so a host does not pass
// its bounds by taking another address of its network.
func TestCallerBoundsFollowTheCaller(t *testing.T) {
	st := &fakeStore{}
	s := runService(t, st, 1)
	s.cfg.Settings = func(tenant.Pipeline) Settings { return fakeSettings{matches: 100, retrieves: 1, associations: 1} }
	cert := strings.Repeat("ab", 32)
	over := func(addr, cert string) bool {
		err := s.checkCaller(t.Context(), st, Caller{Address: netip.MustParseAddr(addr), CertificateSHA256: cert}, opFind)
		var r *Refusal
		return errors.As(err, &r) && r.refusal == tenant.QRRefusedAssociations
	}
	s.Opened(netip.MustParseAddr("192.0.2.1"), cert)
	s.Opened(netip.MustParseAddr("198.51.100.9"), cert)
	if !over("203.0.113.5", cert) || over("192.0.2.1", "") {
		t.Error("two associations of one certificate from two addresses are not one caller's, or count against the address")
	}
	s.Opened(netip.MustParseAddr("2001:db8:1:2::1"), "")
	s.Opened(netip.MustParseAddr("2001:db8:1:2::ffff"), "")
	if !over("2001:db8:1:2::7", "") || over("2001:db8:1:3::1", "") {
		t.Error("two addresses of one IPv6 /64 are not one caller, or another /64 is counted with them")
	}
}

// senderStore answers the senders of its map, NotFound for another.
type senderStore struct {
	*fakeStore
	senders map[string]tenant.Sender
}

// Sender answers the sender of that name.
func (s senderStore) Sender(_ context.Context, name string) (tenant.Sender, error) {
	v, ok := s.senders[name]
	if !ok {
		return v, fault.New(fault.NotFound, "no sender")
	}
	return v, nil
}

// TestAnIdentifiedMoveGoesToAMarkedSenderOnly guards the check made again
// at each C-MOVE of a block with allow_identified: a destination whose
// allow_identified mark was cleared after the block was set is refused
// A801, as one the block does not list; a marked one is the destination.
func TestAnIdentifiedMoveGoesToAMarkedSenderOnly(t *testing.T) {
	viewer := tenant.Sender{Name: "viewer", Type: tenant.SenderDIMSE, Enabled: true, DIMSE: tenant.DIMSESender{CalledAETitle: "VIEWER"}}
	q := &tenant.QueryRetrieve{Move: true, StudyRoot: true, AllowIdentified: true, Destinations: []string{"viewer"}}
	st := senderStore{fakeStore: &fakeStore{}, senders: map[string]tenant.Sender{"viewer": viewer}}
	var r *Refusal
	if _, err := destination(t.Context(), st, q, tenant.QRCaller{}, "VIEWER"); !errors.As(err, &r) || r.Status != StatusMoveDestinationUnknown {
		t.Errorf("an unmarked destination of a block with allow_identified: %v, want A801", err)
	}
	viewer.AllowIdentified = true
	st.senders["viewer"] = viewer
	if s, err := destination(t.Context(), st, q, tenant.QRCaller{}, "VIEWER"); err != nil || s.Name != "viewer" {
		t.Errorf("a marked destination: %+v, %v", s, err)
	}
}

// TestACallerMovesToItsRulesDestinationsOnly guards the destinations of a
// caller whose rule lists its own: another of the block's is refused with the
// status, and the words, of a title nobody has (PS3.4 C.4.2.1.5), whatever
// else is true of that sender, so the caller cannot learn that it exists,
// and only the audit entry says why; a rule with an empty list moves
// nowhere, one without a list to every destination of the block; and the
// destination is decided so both when a move is planned and when its
// association is made.
func TestACallerMovesToItsRulesDestinationsOnly(t *testing.T) {
	sender := func(name, title string) tenant.Sender {
		return tenant.Sender{Name: name, Type: tenant.SenderDIMSE, Enabled: true, DIMSE: tenant.DIMSESender{CalledAETitle: title}}
	}
	off := sender("off", "OFF")
	off.Enabled = false
	st := senderStore{fakeStore: &fakeStore{}, senders: map[string]tenant.Sender{"a": sender("a", "WSA"), "b": sender("b", "WSB"), "off": off}}
	at := func(title string, own *tenant.QRCallerDestinations) tenant.QRCaller {
		return tenant.QRCaller{CallerRule: tenant.CallerRule{CallingAETitle: title, AddressRange: "192.0.2.0/24"}, Destinations: own}
	}
	list := func(names ...string) *tenant.QRCallerDestinations {
		return &tenant.QRCallerDestinations{Senders: names}
	}
	q := &tenant.QueryRetrieve{Move: true, StudyRoot: true, Destinations: []string{"a", "b", "off"},
		Callers: []tenant.QRCaller{at("ONE", list("a")), at("TWO", list("b")), at("NONE", list()), at("ALL", nil)}}
	s := runService(t, st.fakeStore, 1)
	var entries []master.AuditEntry
	s.cfg.Audit = func(_ tenant.Pipeline, e master.AuditEntry) { entries = append(entries, e) }
	s.cfg.Store = func() (tenant.Pipeline, error) { return st, nil }
	receiver := tenant.Receiver{Name: "scanner", DIMSE: tenant.DIMSEReceiver{QueryRetrieve: q}}
	const listed = "the caller's rule does not list the move destination "
	for _, c := range []struct{ caller, dest, sender, audited string }{
		{"ONE", "WSA", "a", ""}, {"ONE", "WSB", "", listed + "b"}, {"ONE", "OFF", "", listed + "off"}, {"ONE", "NOBODY", "", "move destination unknown"},
		{"TWO", "WSA", "", listed + "a"}, {"TWO", "WSB", "b", ""}, {"NONE", "WSA", "", listed + "a"}, {"ALL", "WSA", "a", ""}, {"ALL", "WSB", "b", ""},
	} {
		caller := Caller{CallingAE: c.caller, Address: netip.MustParseAddr("192.0.2.7")}
		got, err := s.Destination(t.Context(), receiver, caller, c.dest)
		if c.sender != "" {
			if err != nil || got.Name != c.sender {
				t.Errorf("%s to %s: %q, %v; want the sender %s", c.caller, c.dest, got.Name, err, c.sender)
			}
			continue
		}
		var r *Refusal
		if !errors.As(err, &r) || r.DIMSEStatus() != 0xA801 || r.Error() != "move destination unknown" {
			t.Errorf("%s to %s is told %v, want A801 as for a title nobody has", c.caller, c.dest, err)
		}
		entries = nil
		_, err = s.Plan(t.Context(), RetrieveRequest{Request: Request{Receiver: receiver, Model: matching.StudyRoot, Caller: caller,
			Identifier: identifier(t, "STUDY", map[uint32]string{tagStudyInstanceUID: "1.2.3"})}, Destination: c.dest})
		if !errors.As(err, &r) || r.DIMSEStatus() != 0xA801 || r.Error() != "move destination unknown" {
			t.Errorf("a move of %s to %s is told %v, want A801 as for a title nobody has", c.caller, c.dest, err)
		}
		if len(entries) != 1 || entries[0].Outcome != master.OutcomeRefused || entries[0].Reason != c.audited {
			t.Errorf("%s to %s is audited as %+v, want refused: %s", c.caller, c.dest, entries, c.audited)
		}
	}
}

// TestAnImageAnswersItsSeriesKeys guards a key of the series a viewer sends
// at the image level: Modality, moved aside, is matched and answered from
// the image's series, so it neither drops every image nor answers them
// empty; and a sequence key moved aside is answered as an empty sequence.
func TestAnImageAnswersItsSeriesKeys(t *testing.T) {
	id, err := prepare(identifier(t, "IMAGE", map[uint32]string{tagStudyInstanceUID: "1.2.3", tagSeriesInstanceUID: "1.2.3.4",
		tagSOPInstanceUID: "", tagModality: "MR"}), matching.StudyRoot, matching.OperationFind, Agreed{})
	if err != nil || len(id.aside) != 1 {
		t.Fatalf("prepare: %+v, %v", id.aside, err)
	}
	conds, err := id.asideConds()
	if err != nil {
		t.Fatal(err)
	}
	seriesUID := candidate{tagStudyInstanceUID: "1.2.3", tagSeriesInstanceUID: "1.2.3.4", tagModality: "MR"}
	image := imageCandidate(seriesUID, tenant.SeriesInstance{SOPInstanceUID: "1.2.3.4.5"}, instanceLine{})
	if ok, _, err := asideMatch(image, conds); err != nil || !ok {
		t.Errorf("an image of an MR series does not match Modality MR: %v", err)
	}
	answer, err := matching.Response(id.ds, image.dataset(), matching.Options{})
	if err != nil {
		t.Fatal(err)
	}
	id.answerAside(answer, image)
	if v, _ := textValue(answer, tagModality); v != "MR" {
		t.Errorf("the image is answered Modality %q, want its series' MR", v)
	}
	seriesUID[tagModality] = "CT"
	if ok, _, _ := asideMatch(imageCandidate(seriesUID, tenant.SeriesInstance{SOPInstanceUID: "1.2.3.4.6"}, instanceLine{}), conds); ok {
		t.Error("an image of a CT series matches Modality MR")
	}
	sq := identifier(t, "SERIES", map[uint32]string{tagStudyInstanceUID: "1.2.3", tagSeriesInstanceUID: ""})
	_ = sq.Add(dataelem.NewDataElement(tag.Tag(0x00081110), dataelem.SQ, []*dataset.Dataset{}))
	sid, err := prepare(sq, matching.StudyRoot, matching.OperationFind, Agreed{})
	if err != nil {
		t.Fatal(err)
	}
	sid.aside = append(sid.aside, asideKey{tag: 0x00081110})
	ans, err := matching.Response(sid.ds, candidate{tagQueryRetrieveLevel: "SERIES", tagSeriesInstanceUID: "1.2.3.4"}.dataset(), matching.Options{})
	if err != nil {
		t.Fatal(err)
	}
	sid.answerAside(ans, candidate{})
	if e, ok := ans.Get(tag.Tag(0x00081110)); !ok || e.VR != dataelem.SQ {
		t.Errorf("a sequence key moved aside is answered %v, want an empty sequence", e)
	}
}
