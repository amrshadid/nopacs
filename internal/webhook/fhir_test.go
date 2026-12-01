package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/amrshadid/nopacs/internal/fhir"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// fixtureStudyUID is the Study Instance UID of the fixture's session.
const fixtureStudyUID = "2.25.311107398442342938455390468120513440913"

// studies answers a supervisor's reads of a session: the fixture's session
// "sub1/ses1" with one series of two instances, ErrNoSession for any other,
// and fail when set.
type studies struct {
	mu   sync.Mutex
	fail error
	n    int
	// uid is the study's Study Instance UID; empty for fixtureStudyUID.
	uid string
	// asReceived makes the session one archived as received: a read not
	// identified answers fhir.ErrAsReceived.
	asReceived bool
	// identified records what each read was asked.
	identified []bool
}

// study implements Config.Study.
func (s *studies) study(_ context.Context, tenantName, subject, session string, identified bool) (fhir.Study, error) {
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
	if subject != "sub1" || session != "ses1" {
		return fhir.Study{}, fhir.ErrNoSession
	}
	uid := s.uid
	if uid == "" {
		uid = fixtureStudyUID
	}
	return fhir.Study{Tenant: tenantName, SubjectLabel: subject, SessionLabel: session, UID: uid, StudyDate: "20240102",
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
		Mode: mode, SealedCredential: cred, AllowIdentified: marked, Cursor: cursor, Sealed: sealed, Now: f.clock.Now()}, f.audit(), nil); err != nil {
		f.t.Fatal(err)
	}
	return sec
}

// completions is the fixture's tenant database with its feed read as a
// feed of completions: a completion event is written only with the change
// it reports, never appended, so the test appends storage_space events and
// a read for session_completed reads them back as completions, the
// session named by the event's free bytes (completionSessions); one of a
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

// completionSessions are the sessions a storage_space event's free bytes
// name.
var completionSessions = map[int64][2]string{1: {"sub1", "ses1"}, 2: {"gone", "ses9"}}

// ReadEvents implements Store.
func (c completions) ReadEvents(ctx context.Context, after string, types []tenant.EventType, limit int) (tenant.EventPage, error) {
	if len(types) == 0 || types[len(types)-1] != tenant.EventSessionCompleted {
		return c.feed.ReadEvents(ctx, after, types, limit)
	}
	page, err := c.feed.ReadEvents(ctx, after, []tenant.EventType{tenant.EventStorageSpace}, limit)
	for i, e := range page.Events {
		p, ok := e.Payload.(*tenant.StorageSpaceChanged)
		if !ok || p.FreeBytes == nil {
			continue
		}
		if s, ok := completionSessions[*p.FreeBytes]; ok {
			page.Events[i].Type = tenant.EventSessionCompleted
			page.Events[i].Payload = &tenant.SessionCompleted{Receiver: "scanner", MPPS: "mpps1", SubjectLabel: s[0], SessionLabel: s[1],
				Expected: 2, Archived: 2}
		}
	}
	return page, err
}

// completed appends the event completions reads as the completion of the
// session free names (completionSessions), or as no completion.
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
// completions and its sessions read from st.
func (f *fixture) fhirConfig(st *studies) Config {
	cfg := f.config()
	cfg.Tenants = oneTenant{st: completions{Store: f.raw, hookStore: f.st, feed: f.st}}
	cfg.Study = st.study
	return cfg
}

// TestFHIRServerConditionalUpdate guards the FHIR server mode: each
// completion of a session the catalog holds is one conditional update PUT
// <base>/ImagingStudy?identifier=urn:dicom:uid|urn:oid:<uid>&identifier=
// urn:nopacs:<tenant>:session|<labels> (two tenants of one UID kept apart) of the
// ImagingStudy, in FHIR's JSON, with the bearer credential opened from its
// seal; an event of another type is never read, and a completion of a
// session the catalog does not hold is passed without a request.
func TestFHIRServerConditionalUpdate(t *testing.T) {
	f := newFixture(t)
	f.addFHIRWebhook("fhir", tenant.WebhookModeFHIRServer, "token-of-the-fhir-server")
	st := &studies{}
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
		t.Fatalf("%d requests, want 2 (the completion of a session not held is passed)", len(got))
	}
	wantURI := "/fhir/fhir/ImagingStudy?identifier=" + url.QueryEscape("urn:dicom:uid|urn:oid:"+fixtureStudyUID) +
		"&identifier=" + url.QueryEscape("urn:nopacs:lab:session|sub1/ses1")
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
// a session with nothing de-identified is passed, without a request, by a
// webhook not marked, while the marked one delivers it.
func TestFHIRAsReceivedNeedsTheMark(t *testing.T) {
	f := newFixture(t)
	f.addFHIRWebhookMarked("plain", tenant.WebhookModeNotify, "", false)
	f.addFHIRWebhookMarked("marked", tenant.WebhookModeNotify, "", true)
	st := &studies{asReceived: true}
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
	s := f.start(f.fhirConfig(&studies{}))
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
	s := f.start(f.fhirConfig(&studies{fail: errors.New("the database is away")}))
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
