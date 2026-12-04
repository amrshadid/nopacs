// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fhir"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// fixtureStudyUID is the Study Instance UID of the fixture's study.
const fixtureStudyUID = "2.25.311107398442342938455390468120513440913"

// studies answers a supervisor's reads of a study: the fixture's study
// "sub1/ses1" with one series of two instances, ErrNoStudy for any other,
// and fail when set.
type studyUIDs struct {
	mu   sync.Mutex
	fail error
	n    int
	// uid is the study's Study Instance UID; empty for fixtureStudyUID.
	uid string
	// id is the study's stable id; empty for none.
	id string
	// asReceived makes the study one archived as received: a read not
	// identified answers fhir.ErrAsReceived.
	asReceived bool
	// identified records what each read was asked.
	identified []bool
}

// study implements Config.Study.
func (s *studyUIDs) studyUID(_ context.Context, tenantName, patient, study string, identified bool) (fhir.Study, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
	s.identified = append(s.identified, identified)
	if s.fail != nil {
		return fhir.Study{}, s.fail
	}
	if s.asReceived && !identified {
		return fhir.Study{}, fhir.ErrAsReceived
	}
	if patient != "sub1" || (study != "ses1" && study != "ses2") {
		return fhir.Study{}, fhir.ErrNoStudy
	}
	uid := s.uid
	if uid == "" {
		uid = fixtureStudyUID
	}
	return fhir.Study{Tenant: tenantName, PatientLabel: patient, StudyLabel: study, StudyID: s.id, UID: uid, StudyDate: "20240102",
		Series: []fhir.Series{{UID: uid + ".1", Number: 1, HasNumber: true, Modality: "CT", Description: "head", Instances: 2, Listed: []fhir.Instance{
			{UID: uid + ".1.1", SOPClass: "1.2.840.10008.5.1.4.1.1.2", Number: 1, HasNumber: true},
			{UID: uid + ".1.2", SOPClass: "1.2.840.10008.5.1.4.1.1.2", Number: 2, HasNumber: true}}},
			{UID: uid + ".2", Modality: "SR", Instances: 1, Listed: []fhir.Instance{{UID: uid + ".2.1", SOPClass: "1.2.840.10008.5.1.4.1.1.88.11"}}}}}, nil
}

// addFHIRWebhook adds a webhook of the FHIR format in mode, holding
// credential when not empty, and returns its secret.
func (f *fixture) addFHIRWebhook(name string, mode tenant.WebhookMode, credential string) secret.WebhookSecret {
	f.t.Helper()
	return f.addFHIRWebhookMarked(name, mode, credential, false)
}

// addFHIRWebhookMarked adds a webhook of the FHIR format, marked
// allow_identified or not.
func (f *fixture) addFHIRWebhookMarked(name string, mode tenant.WebhookMode, credential string, marked bool) secret.WebhookSecret {
	f.t.Helper()
	return f.addFHIRWebhookFull(name, mode, credential, marked, nil)
}

// addFHIRWebhookTyped adds a notification webhook of the FHIR format that
// names its event types.
func (f *fixture) addFHIRWebhookTyped(name string, types ...tenant.EventType) secret.WebhookSecret {
	f.t.Helper()
	return f.addFHIRWebhookFull(name, tenant.WebhookModeNotify, "", false, types)
}

// addFHIRWebhookFull adds a webhook of the FHIR format with every setting.
func (f *fixture) addFHIRWebhookFull(name string, mode tenant.WebhookMode, credential string, marked bool, types []tenant.EventType) secret.WebhookSecret {
	f.t.Helper()
	sec, err := secret.MakeWebhookSecret()
	if err != nil {
		f.t.Fatal(err)
	}
	sealed, err := place.SealWebhookSecret(f.keys, fixtureTenantID, name, 1, sec)
	if err != nil {
		f.t.Fatal(err)
	}
	var cred []byte
	if credential != "" {
		if cred, err = place.SealWebhookCredential(f.keys, fixtureTenantID, name, credential); err != nil {
			f.t.Fatal(err)
		}
	}
	cursor, err := f.st.EventCursor(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.st.AddWebhook(f.ctx, tenant.NewWebhook{Name: name, URL: f.ep.srv.URL + "/fhir/" + name, Format: tenant.WebhookFormatFHIRImagingStudy,
		Mode: mode, SealedCredential: cred, AllowIdentified: marked, EventTypes: types, Cursor: cursor, Sealed: sealed, Now: f.clock.Now()}, f.audit(), nil); err != nil {
		f.t.Fatal(err)
	}
	return sec
}

// completions is the fixture's tenant database with its feed read as a
// feed of completions: a completion event is written only with the change
// it reports, never appended, so the test appends storage_space events and
// a read for study_completed reads them back as completions, the
// study named by the event's free bytes (completionStudies); one of a
// value not listed stays the storage_space event it is. Every cursor is
// the feed's own, so the webhook's place moves as it would.
type completions struct {
	tenant.Store
	hookStore
	feed feedStore
}

// hookStore is a tenant database's webhooks.
type hookStore interface {
	tenant.Webhooks
	tenant.WebhookDeliveries
}

// completionStudies are the studies a storage_space event's free bytes
// name.
var completionStudies = map[int64][2]string{1: {"sub1", "ses1"}, 2: {"gone", "ses9"}}

// correctionEvents are the other events a storage_space event's free bytes
// name: a published delete of a study the catalog no longer holds (3), a
// relabel of the fixture's study to its labels (4), and a settled reception
// of the fixture's study whose MPPS completed (5), and a published delete
// that names no study id, as a restore makes it from its record (6).
var correctionEvents = map[int64]tenant.EventPayload{
	3:  &tenant.CatalogChanged{Kind: record.KindDelete, State: record.StateCommitted, PatientLabel: "gone", StudyLabel: "ses9", StudyID: "std_gone"},
	4:  &tenant.CatalogChanged{Kind: record.KindRelabel, State: record.StateCommitted, PatientLabel: "sub1", StudyLabel: "old", ToLabel: "ses1", StudyID: "std_1"},
	6:  &tenant.CatalogChanged{Kind: record.KindDelete, State: record.StateCommitted, PatientLabel: "gone", StudyLabel: "ses9"},
	17: &tenant.CatalogChanged{Kind: record.KindRelabel, State: record.StateCommitted, PatientLabel: "oldp", ToLabel: "sub1"},
	18: &tenant.CatalogChanged{Kind: record.KindDelete, State: record.StateCommitted, PatientLabel: "gone"},
	19: &tenant.CatalogChanged{Kind: record.KindMove, State: record.StateCommitted, PatientLabel: "mergedp", ToLabel: "sub1"},
	5:  &tenant.StudySettled{PatientLabel: "sub1", StudyLabel: "ses1", IngestSummary: tenant.IngestSummary{MPPS: tenant.MPPSSummary{State: "completed"}}},
}

// ReadEvents implements Store.
func (c completions) ReadEvents(ctx context.Context, after string, types []tenant.EventType, limit int) (tenant.EventPage, error) {
	if !slices.Contains(types, tenant.EventStudyCompleted) {
		return c.feed.ReadEvents(ctx, after, types, limit)
	}
	page, err := c.feed.ReadEvents(ctx, after, []tenant.EventType{tenant.EventStorageSpace}, limit)
	for i, e := range page.Events {
		p, ok := e.Payload.(*tenant.StorageSpaceChanged)
		if !ok || p.FreeBytes == nil {
			continue
		}
		if ev, ok := correctionEvents[*p.FreeBytes]; ok {
			page.Events[i].Type = ev.EventType()
			page.Events[i].Payload = ev
			continue
		}
		if s, ok := completionStudies[*p.FreeBytes]; ok {
			page.Events[i].Type = tenant.EventStudyCompleted
			page.Events[i].Payload = &tenant.StudyCompleted{Receiver: "scanner", MPPS: "mpps1", PatientLabel: s[0], StudyLabel: s[1],
				Expected: 2, Archived: 2}
		}
	}
	return page, err
}

// completed appends the event completions reads as the completion of the
// study free names (completionStudies), or as no completion.
func (f *fixture) completed(free int64) string {
	f.t.Helper()
	before, err := f.st.EventCursor(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	e, err := tenant.NewEvent(&tenant.StorageSpaceChanged{Storage: "main", State: tenant.StorageNearlyFull, UsedBytes: 1 << 30, FreeBytes: &free}, f.clock.Now())
	if err != nil {
		f.t.Fatal(err)
	}
	f.seq++
	key := "c" + strconv.Itoa(f.seq)
	if _, err := f.st.AppendEvents(f.ctx, []tenant.EventAppend{{Key: key, Event: e}}); err != nil {
		f.t.Fatal(err)
	}
	page, err := f.st.ReadEvents(f.ctx, before, nil, 100)
	if err != nil {
		f.t.Fatal(err)
	}
	cursor := ""
	for _, ev := range page.Events {
		if ev.Type == e.Type() {
			cursor = ev.Cursor
		}
	}
	if cursor == "" {
		f.t.Fatal("the completion appended is not in the feed")
	}
	return cursor
}

// fhirConfig returns the fixture's configuration with its feed read as
// completions and its studies read from st.
func (f *fixture) fhirConfig(st *studyUIDs) Config {
	cfg := f.config()
	cfg.Tenants = oneTenant{st: completions{Store: f.raw, hookStore: f.st, feed: f.st}}
	cfg.Study = st.studyUID
	cfg.PatientStudies = patientStudies
	return cfg
}

// TestFHIRServerConditionalUpdate guards the FHIR server mode: each
// completion of a study the catalog holds is one conditional update PUT
// <base>/ImagingStudy?identifier=urn:dicom:uid|urn:oid:<uid>&identifier=
// urn:nopacs:<tenant>:study|<labels> (two tenants of one UID kept apart) of the
// ImagingStudy, in FHIR's JSON, with the bearer credential opened from its
// seal; an event of another type is never read, and a completion of a
// study the catalog does not hold is passed without a request.
func TestFHIRServerConditionalUpdate(t *testing.T) {
	f := newFixture(t)
	f.addFHIRWebhook("fhir", tenant.WebhookModeFHIRServer, "token-of-the-fhir-server")
	st := &studyUIDs{}
	s := f.start(f.fhirConfig(st))
	f.completed(1)
	f.completed(7)
	f.completed(2)
	f.completed(1)
	f.waitFor(s, "two studies put", func() bool { return len(f.ep.deliveries()) >= 2 })
	f.waitFor(s, "every completion read", func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.n >= 3
	})
	got := f.ep.deliveries()
	if len(got) != 2 {
		t.Fatalf("%d requests, want 2 (the completion of a study not held is passed)", len(got))
	}
	wantURI := "/fhir/fhir/ImagingStudy?identifier=" + url.QueryEscape("urn:dicom:uid|urn:oid:"+fixtureStudyUID) +
		"&identifier=" + url.QueryEscape("urn:nopacs:lab:study|sub1/ses1")
	for i, d := range got {
		if d.method != http.MethodPut || d.uri != wantURI {
			t.Errorf("request %d is %s %s, want PUT %s", i, d.method, d.uri, wantURI)
		}
		if d.contentType != "application/fhir+json" || d.authorization != "Bearer token-of-the-fhir-server" {
			t.Errorf("request %d has Content-Type %q and Authorization %q", i, d.contentType, d.authorization)
		}
		var r struct {
			ResourceType string `json:"resourceType"`
			Identifier   []struct {
				System, Value string
			} `json:"identifier"`
			NumberOfInstances int `json:"numberOfInstances"`
		}
		if err := json.Unmarshal(d.body, &r); err != nil {
			t.Fatal(err)
		}
		if r.ResourceType != "ImagingStudy" || r.Identifier[0].System != "urn:dicom:uid" || r.Identifier[0].Value != "urn:oid:"+fixtureStudyUID ||
			r.NumberOfInstances != 3 {
			t.Errorf("request %d's body is %s", i, d.body)
		}
	}
	if got[0].id == got[1].id {
		t.Error("two completions carry one webhook-id")
	}
	if w := f.webhook("fhir"); w.LastCode != http.StatusNoContent || w.State != tenant.WebhookActive {
		t.Errorf("the webhook stands at %d, %s", w.LastCode, w.State)
	}
}

// TestFHIRAsReceivedNeedsTheMark guards the values a sender gave: the
// study is read identified only for a webhook marked allow_identified, and
// a study with nothing de-identified is passed, without a request, by a
// webhook not marked, while the marked one delivers it.
func TestFHIRAsReceivedNeedsTheMark(t *testing.T) {
	f := newFixture(t)
	f.addFHIRWebhookMarked("plain", tenant.WebhookModeNotify, "", false)
	f.addFHIRWebhookMarked("marked", tenant.WebhookModeNotify, "", true)
	st := &studyUIDs{asReceived: true}
	s := f.start(f.fhirConfig(st))
	done := f.completed(1)
	// Both webhooks start at the feed's cursor before the completion, which
	// is not empty, so each is past it only once its cursor is the
	// completion's own.
	f.waitFor(s, "both webhooks past the completion", func() bool {
		return f.webhook("plain").Cursor == done && f.webhook("marked").Cursor == done
	})
	got := f.ep.deliveries()
	if len(got) != 1 || got[0].uri != "/fhir/marked" {
		t.Fatalf("%d requests (%v), want the marked webhook's alone", len(got), got)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	marked := 0
	for _, id := range st.identified {
		if id {
			marked++
		}
	}
	if marked != 1 || len(st.identified) != 2 {
		t.Errorf("reads asked identified %v, want once of two", st.identified)
	}
}

// TestFHIRNotificationIsSigned guards the notify mode of the FHIR format: a
// POST of the ImagingStudy to the URL itself, application/fhir+json, signed
// by the Standard Webhooks scheme over the resource's bytes, and no
// credential sent.
func TestFHIRNotificationIsSigned(t *testing.T) {
	f := newFixture(t)
	sec := f.addFHIRWebhook("studies", tenant.WebhookModeNotify, "")
	s := f.start(f.fhirConfig(&studyUIDs{}))
	f.completed(1)
	f.waitFor(s, "the study posted", func() bool { return len(f.ep.deliveries()) == 1 })
	d := f.ep.deliveries()[0]
	if d.method != http.MethodPost || d.uri != "/fhir/studies" || d.contentType != "application/fhir+json" || d.authorization != "" {
		t.Errorf("the request is %s %s, %q, Authorization %q", d.method, d.uri, d.contentType, d.authorization)
	}
	ts, err := strconv.ParseInt(d.timestamp, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if want := sec.Sign(d.id, ts, d.body); d.signature != want {
		t.Errorf("signature %q, want %q", d.signature, want)
	}
	if !strings.Contains(string(d.body), `"resourceType":"ImagingStudy"`) {
		t.Errorf("body %s", d.body)
	}
}

// TestFHIRStudyNotReadIsRetried guards a catalog that cannot be read: the
// attempt fails with its own phrase, is kept in the delivery log, and is
// tried again on the schedule; nothing is sent.
func TestFHIRStudyNotReadIsRetried(t *testing.T) {
	f := newFixture(t)
	f.addFHIRWebhook("fhir", tenant.WebhookModeFHIRServer, "")
	s := f.start(f.fhirConfig(&studyUIDs{fail: errors.New("the database is away")}))
	f.completed(1)
	f.waitFor(s, "a failed attempt", func() bool { return f.webhook("fhir").ConsecutiveFailures >= 1 })
	w := f.webhook("fhir")
	if w.LastPhrase != phraseNoStudy || w.State != tenant.WebhookActive || w.Attempt != 1 {
		t.Errorf("the webhook stands at %q, %s, attempt %d", w.LastPhrase, w.State, w.Attempt)
	}
	log, _, err := f.st.ListWebhookAttempts(f.ctx, "fhir", master.Page{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(log) != 1 || log[0].Phrase != phraseNoStudy {
		t.Errorf("the log holds %+v", log)
	}
	if n := len(f.ep.deliveries()); n != 0 {
		t.Errorf("%d requests sent", n)
	}
}

// TestFHIRServerTestReadsMetadata guards a test delivery to a FHIR server:
// a GET of <base>/metadata with the bearer credential, which writes no
// resource, and nothing recorded on the webhook.
func TestFHIRServerTestReadsMetadata(t *testing.T) {
	f := newFixture(t)
	f.addFHIRWebhook("fhir", tenant.WebhookModeFHIRServer, "token-of-the-fhir-server")
	s := f.start(f.config())
	res, err := s.Test(f.ctx, "lab", "fhir")
	if err != nil {
		t.Fatal(err)
	}
	got := f.ep.deliveries()
	if !res.Delivered || len(got) != 1 {
		t.Fatalf("result %+v, %d requests", res, len(got))
	}
	if d := got[0]; d.method != http.MethodGet || d.uri != "/fhir/fhir/metadata" || d.authorization != "Bearer token-of-the-fhir-server" || len(d.body) != 0 {
		t.Errorf("the test is %s %s, Authorization %q, body %q", d.method, d.uri, d.authorization, d.body)
	}
}

// TestFHIRCorrectionsFollowTheCatalog guards a FHIR webhook that names no
// type: a published delete of a study the catalog no longer holds is a
// conditional DELETE by the study's stable id (a server that has no such
// resource answers 404, which is delivered, not retried), a relabel is an
// update of the study at its new labels by the same condition, and for a
// webhook of notifications the removal is a POST of the study with the
// status entered-in-error.
func TestFHIRCorrectionsFollowTheCatalog(t *testing.T) {
	f := newFixture(t)
	f.addFHIRWebhook("fhir", tenant.WebhookModeFHIRServer, "tok")
	f.addFHIRWebhook("notes", tenant.WebhookModeNotify, "")
	s := f.start(f.fhirConfig(&studyUIDs{id: "std_1"}))
	f.completed(3)
	f.completed(4)
	f.waitFor(s, "both webhooks delivered both", func() bool { return len(f.ep.deliveries()) >= 4 })
	byURI := map[string][]delivery{}
	for _, d := range f.ep.deliveries() {
		byURI[d.uri[:strings.IndexAny(d.uri+"?", "?")]] = append(byURI[d.uri[:strings.IndexAny(d.uri+"?", "?")]], d)
	}
	srv := byURI["/fhir/fhir/ImagingStudy"]
	if len(srv) != 2 {
		t.Fatalf("the FHIR server got %d requests: %v", len(srv), byURI)
	}
	idCond := "&identifier=" + url.QueryEscape("urn:nopacs:lab:study-id|std_1")
	if d := srv[0]; d.method != http.MethodDelete || d.uri != "/fhir/fhir/ImagingStudy?identifier="+url.QueryEscape("urn:nopacs:lab:study-id|std_gone") || len(d.body) != 0 {
		t.Errorf("the removal is %s %s with body %q", d.method, d.uri, d.body)
	}
	if d := srv[1]; d.method != http.MethodPut || !strings.HasSuffix(d.uri, idCond) {
		t.Errorf("the relabel is %s %s", d.method, d.uri)
	}
	notes := byURI["/fhir/notes"]
	if len(notes) != 2 || !strings.Contains(string(notes[0].body), `"status":"entered-in-error"`) || strings.Contains(string(notes[0].body), `"series"`) ||
		!strings.Contains(string(notes[1].body), `"status":"available"`) {
		t.Errorf("the notifications are %v", notes)
	}
}

// TestFHIRAbsentStudyIsNotAFailure guards a conditional DELETE the FHIR
// server answers 404 or 410 (the resource is already gone): it is delivered,
// the webhook neither retries nor is disabled by the 410.
func TestFHIRAbsentStudyIsNotAFailure(t *testing.T) {
	f := newFixture(t)
	f.ep.answer = func(int, delivery) (int, http.Header) { return http.StatusGone, nil }
	f.addFHIRWebhook("fhir", tenant.WebhookModeFHIRServer, "")
	s := f.start(f.fhirConfig(&studyUIDs{}))
	done := f.completed(3)
	f.waitFor(s, "the webhook past the removal", func() bool { return f.webhook("fhir").Cursor == done })
	if w := f.webhook("fhir"); w.State != tenant.WebhookActive || w.ConsecutiveFailures != 0 {
		t.Errorf("the webhook stands at %s with %d failures", w.State, w.ConsecutiveFailures)
	}
}

// TestFHIRSettledAfterTheCompletionIsSent guards a series that arrives after
// the MPPS completed: study_completed fires once per MPPS, so only the
// study_settled that follows mirrors the late series, and a webhook that
// names no type is sent it like one that names it, each a whole ImagingStudy
// with its series.
func TestFHIRSettledAfterTheCompletionIsSent(t *testing.T) {
	f := newFixture(t)
	f.addFHIRWebhook("default", tenant.WebhookModeNotify, "")
	f.addFHIRWebhookTyped("named", tenant.EventStudySettled, tenant.EventStudyCompleted)
	s := f.start(f.fhirConfig(&studyUIDs{}))
	done := f.completed(5)
	f.waitFor(s, "both webhooks past the event", func() bool { return f.webhook("default").Cursor == done && f.webhook("named").Cursor == done })
	got := f.ep.deliveries()
	if len(got) != 2 {
		t.Fatalf("%d requests, want one for each webhook", len(got))
	}
	for _, d := range got {
		if !strings.Contains(string(d.body), `"resourceType":"ImagingStudy"`) || !strings.Contains(string(d.body), fixtureStudyUID+".1") {
			t.Errorf("%s got %s, want the whole study with its series", d.uri, d.body)
		}
	}
}

// TestFHIRRemovalWithoutAStudyIDDeletesNothing guards a correction a restore
// made from its record, which names no study id: a conditional delete could
// only match by label, and a label is reused, so the FHIR server gets no
// DELETE, the webhook moves past the event, and a notification webhook still
// gets its entered-in-error POST.
func TestFHIRRemovalWithoutAStudyIDDeletesNothing(t *testing.T) {
	f := newFixture(t)
	f.addFHIRWebhook("fhir", tenant.WebhookModeFHIRServer, "tok")
	f.addFHIRWebhook("notes", tenant.WebhookModeNotify, "")
	s := f.start(f.fhirConfig(&studyUIDs{}))
	done := f.completed(6)
	f.waitFor(s, "both webhooks past the event", func() bool { return f.webhook("fhir").Cursor == done && f.webhook("notes").Cursor == done })
	got := f.ep.deliveries()
	if len(got) != 1 || got[0].uri != "/fhir/notes" || got[0].method != http.MethodPost {
		t.Fatalf("%d requests (%v), want the notification webhook's POST alone", len(got), got)
	}
}

// TestFHIRRemovalOfAStudyNeverSentIsNotSent guards the as-received gate on a
// removal: when the catalog answers that the removed study held only values
// a sender gave (fhir.ErrAsReceived), a webhook not marked allow_identified
// is sent no DELETE and no entered-in-error POST, and one marked is.
func TestFHIRRemovalOfAStudyNeverSentIsNotSent(t *testing.T) {
	f := newFixture(t)
	f.addFHIRWebhookMarked("plain", tenant.WebhookModeFHIRServer, "tok", false)
	f.addFHIRWebhookMarked("marked", tenant.WebhookModeFHIRServer, "tok", true)
	f.addFHIRWebhookMarked("plainnotes", tenant.WebhookModeNotify, "", false)
	s := f.start(f.fhirConfig(&studyUIDs{asReceived: true}))
	done := f.completed(3)
	f.waitFor(s, "every webhook past the event", func() bool {
		return f.webhook("plain").Cursor == done && f.webhook("marked").Cursor == done && f.webhook("plainnotes").Cursor == done
	})
	got := f.ep.deliveries()
	if len(got) != 1 || got[0].method != http.MethodDelete || !strings.HasPrefix(got[0].uri, "/fhir/marked/ImagingStudy?") {
		t.Fatalf("%d requests (%v), want the marked webhook's DELETE alone", len(got), got)
	}
}

// patientStudies implements Config.PatientStudies for the fixture: the
// patient "sub1" holds the studies "ses1" and "ses2" and a study "gone9" the
// catalog reads as absent, and a delete of the patient "gone" hid two studies,
// each with its stable id.
func patientStudies(_ context.Context, _, patient string, hidden bool) ([]fhir.StudyName, bool, error) {
	switch {
	case hidden && patient == "gone":
		return []fhir.StudyName{{PatientLabel: "gone", StudyLabel: "a", StudyID: "std_a"}, {PatientLabel: "gone", StudyLabel: "b", StudyID: "std_b"}}, false, nil
	case !hidden && patient == "sub1":
		return []fhir.StudyName{{PatientLabel: "sub1", StudyLabel: "ses1", StudyID: "std_1"}, {PatientLabel: "sub1", StudyLabel: "ses2", StudyID: "std_2"}, {PatientLabel: "sub1", StudyLabel: "gone9", StudyID: "std_9"}}, false, nil
	}
	return nil, false, nil
}

// TestFHIRCorrectionOfAWholePatientIsFollowed guards the corrections that
// name a patient and no study: a relabel of the patient and a merge are
// each one update of every study the patient holds at the event (the
// studies the catalog does not hold are passed), each request carrying a
// message id of its own, and a published delete of the patient is a
// conditional DELETE by stable id of each study it hid.
func TestFHIRCorrectionOfAWholePatientIsFollowed(t *testing.T) {
	f := newFixture(t)
	f.addFHIRWebhook("fhir", tenant.WebhookModeFHIRServer, "tok")
	f.addFHIRWebhook("notes", tenant.WebhookModeNotify, "")
	s := f.start(f.fhirConfig(&studyUIDs{id: "std_1"}))
	f.completed(17)
	f.completed(19)
	done := f.completed(18)
	f.waitFor(s, "both webhooks past the last event", func() bool {
		return f.webhook("fhir").Cursor == done && f.webhook("notes").Cursor == done
	})
	var server []delivery
	var notes []delivery
	for _, d := range f.ep.deliveries() {
		if strings.HasPrefix(d.uri, "/fhir/fhir/") {
			server = append(server, d)
		} else {
			notes = append(notes, d)
		}
	}
	// Each of the relabel and the merge updates ses1 and ses2 (gone9 is
	// passed); the delete removes a and b.
	var got []string
	for _, d := range server {
		got = append(got, d.method+" "+d.uri[strings.Index(d.uri, "?")+1:])
	}
	idOf := func(id string) string { return "identifier=" + url.QueryEscape("urn:nopacs:lab:study-id|"+id) }
	if len(got) != 6 {
		t.Fatalf("the FHIR server got %d requests: %q", len(got), got)
	}
	for i := 0; i < 4; i++ {
		if !strings.HasPrefix(got[i], http.MethodPut+" ") {
			t.Errorf("request %d is %q, want a conditional update", i, got[i])
		}
	}
	if got[4] != http.MethodDelete+" "+idOf("std_a") || got[5] != http.MethodDelete+" "+idOf("std_b") {
		t.Errorf("the removals are %q", got[4:])
	}
	if len(notes) != 6 {
		t.Fatalf("the notification webhook got %d requests, want 6", len(notes))
	}
	ids := map[string]bool{}
	for _, d := range notes {
		ids[d.id] = true
	}
	if len(ids) != 6 {
		t.Errorf("%d message ids, want one for each of the six requests", len(ids))
	}
}
