// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// The two answers of the URI service a guard is tried on: a picture and
// the instance.
var uriKinds = []string{"contentType=image/jpeg", "contentType=application/dicom"}

// TestWADOURIHoldsAMaskedKeyToTheRenderedRules guards a masked key on the
// URI service, by the rules the WADO-RS reads apply: an MR image archived
// de-identified is answered as a picture and as an instance; an ultrasound
// image at risk of burned-in text is refused 403 both ways, the body
// saying why and the refusal audited; an instance archived as received is
// answered as one the tenant does not hold, the same status and body as
// UIDs never held, while the plain reader is answered it.
func TestWADOURIHoldsAMaskedKeyToTheRenderedRules(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	mr, us := withBodyPart(t, corpusFile(t, "MR_small.dcm"), "KNEE"), corpusFile(t, testkit.PixelTemplateImage)
	deid := f.deidReceiver(t, "deid1", 11121, atRiskPixelsDocument())
	a := receiveArchiveAt(t, f, deid, [][]byte{mr, us})
	received := corpusFile(t, "ct5n-2062.dcm")
	a.send(t, "scanner1", received)
	a.settle(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	clean, risky, asReceived := f.archivedUIDs(t, mr), f.archivedUIDs(t, us), uidsOfFile(t, received)
	for _, kind := range uriKinds {
		if got := web.get(t, http.MethodGet, uriPath(clean, kind), masked); got.status != http.StatusOK {
			t.Errorf("the clean MR, %s, masked: %d %q", kind, got.status, clipBody(got.body))
		}
		got := web.get(t, http.MethodGet, uriPath(risky, kind), masked)
		if got.status != http.StatusForbidden || !strings.Contains(string(got.body), "Burned In Annotation") {
			t.Errorf("the ultrasound, %s, masked: %d %q, want 403 naming Burned In Annotation", kind, got.status, clipBody(got.body))
		}
		id := got.header.Get(api.RequestIDHeader)
		if en := entriesOf(f.tenantLog("lab1"), id); len(en) != 1 || en[0].Outcome != master.OutcomeRefused || en[0].Method != api.WADOURIPattern {
			t.Errorf("the ultrasound, %s, masked: audited as %+v, want one refused entry of the URI route", kind, en)
		}
		held := web.get(t, http.MethodGet, uriPath(asReceived, kind), masked)
		none := web.get(t, http.MethodGet, uriPath(uids{"2.25.91", "2.25.92", "2.25.93"}, kind), masked)
		if held.status != http.StatusNotFound || held.status != none.status || !bytes.Equal(held.body, none.body) {
			t.Errorf("the instance as received, %s, masked: %d %q, want as one not held: %d %q", kind, held.status, clipBody(held.body), none.status, clipBody(none.body))
		}
		if plain := web.get(t, http.MethodGet, uriPath(asReceived, kind), f.lab1Reader); plain.status != http.StatusOK {
			t.Errorf("the instance as received, %s, plain reader: %d %q", kind, plain.status, clipBody(plain.body))
		}
	}
}

// TestWADOURIIsClosedAndAudited guards the check of the URI service: no
// key and a wrong key are 401, a key with no grant on the tenant 403, none
// of them told anything of the instance; a reader is answered, and each
// read is audited once under the route's pattern with the shape of the
// resource it was answered as, chosen by contentType or by the Accept
// header, no entry holding a UID of the query.
func TestWADOURIIsClosedAndAudited(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	ct := corpusFile(t, "CT_small.dcm")
	receiveArchive(t, f, [][]byte{ct})
	web := serveWeb(t, f.env)
	u := uidsOfFile(t, ct)
	for _, c := range []struct {
		name   string
		as     caller
		status int
	}{
		{"no key", nobody, http.StatusUnauthorized},
		{"a wrong key", caller{key: "nopacs_wrong"}, http.StatusUnauthorized},
		{"a key without a grant", f.noGrant, http.StatusForbidden},
	} {
		for _, kind := range uriKinds {
			if got := web.get(t, http.MethodGet, uriPath(u, kind), c.as); got.status != c.status || bytes.Contains(got.body, []byte(u.sop)) {
				t.Errorf("%s, %s: %d %q, want %d", c.name, kind, got.status, clipBody(got.body), c.status)
			}
		}
	}
	for kind, shape := range map[string]string{
		"contentType=application/dicom":       "studies/{study}/series/{series}/instances/{instance}",
		"contentType=image/png":               "studies/{study}/series/{series}/instances/{instance}/rendered",
		"contentType=image/png&frameNumber=1": "studies/{study}/series/{series}/instances/{instance}/frames/{frames}/rendered",
	} {
		got := web.get(t, http.MethodGet, uriPath(u, kind), f.lab1Reader)
		if got.status != http.StatusOK {
			t.Fatalf("%s: %d %q", kind, got.status, clipBody(got.body))
		}
		en := entriesOf(f.tenantLog("lab1"), got.header.Get(api.RequestIDHeader))
		if len(en) != 1 || en[0].Method != api.WADOURIPattern || en[0].Outcome != master.OutcomeDone || en[0].Details["resource"] != shape || en[0].Object == "" {
			t.Errorf("%s: audited as %+v, want one done entry of %s on the instance's series", kind, en, shape)
		}
	}
	// With no contentType the Accept header chooses, and the entry names
	// what was answered.
	byAccept := web.get(t, http.MethodGet, uriPath(u, ""), f.lab1Reader, "Accept", "application/dicom")
	if byAccept.status != http.StatusOK || byAccept.header.Get("Content-Type") != "application/dicom" {
		t.Fatalf("Accept application/dicom: %d %q", byAccept.status, byAccept.header.Get("Content-Type"))
	}
	if en := entriesOf(f.tenantLog("lab1"), byAccept.header.Get(api.RequestIDHeader)); len(en) != 1 || en[0].Details["resource"] != "studies/{study}/series/{series}/instances/{instance}" {
		t.Errorf("Accept application/dicom: audited as %+v, want the instance's resource", en)
	}
	for _, e := range append(f.tenantLog("lab1"), f.masterLog()...) {
		text := e.Method + e.Object + e.Reason
		for _, v := range e.Details {
			text += v
		}
		for _, uid := range []string{u.studyUID, u.seriesUID, u.sop} {
			if strings.Contains(text, uid) {
				t.Errorf("an entry holds a UID: %+v", e)
			}
		}
	}
}

// TestWADOURIByAStudyLinkReadsItsStudyAlone guards a study link on the URI
// service, its token in the header and in the path of the link's own root:
// the link's study is answered as a picture and as an instance, and
// another study of the tenant is answered byte for byte as one the tenant
// does not hold.
func TestWADOURIByAStudyLinkReadsItsStudyAlone(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	made := f.made(t, nil)
	absent := uids{"2.25.101", "2.25.102", "2.25.103"}
	for _, form := range []struct {
		name, root string
		as         caller
	}{
		{"in a header", "/tenants/lab1/wado?", caller{key: made.GetToken()}},
		{"in the path", strings.TrimSuffix(made.GetLinkPath(), "/dicom-web") + "/wado?", caller{}},
	} {
		for _, kind := range uriKinds {
			if got := f.s.get(t, http.MethodGet, form.root+uriQuery(f.a.uids, kind), form.as); got.status != http.StatusOK {
				t.Errorf("%s, %s of the link's study: %d %q", form.name, kind, got.status, clipBody(got.body))
			}
			other := f.s.get(t, http.MethodGet, form.root+uriQuery(f.b.uids, kind), form.as)
			none := f.s.get(t, http.MethodGet, form.root+uriQuery(absent, kind), form.as)
			if other.status != http.StatusNotFound || other.status != none.status || !bytes.Equal(other.body, none.body) {
				t.Errorf("%s, %s of another study: %d %q, want as one not held: %d %q", form.name, kind, other.status, clipBody(other.body), none.status, clipBody(none.body))
			}
		}
	}
}

// TestWADOURIHoldsAnOpenRead guards the bound on open reads on the URI
// service: with every one held, a picture and an instance are each refused
// with 429 and Retry-After, and once one is free each is answered.
func TestWADOURIHoldsAnOpenRead(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	ct := corpusFile(t, "CT_small.dcm")
	receiveArchive(t, f, [][]byte{ct})
	web := serveWeb(t, f.env)
	u := uidsOfFile(t, ct)
	api.SetReadWait(web.h, -1)
	release := api.HoldServerReads(web.h)
	for _, kind := range uriKinds {
		if got := web.get(t, http.MethodGet, uriPath(u, kind), f.lab1Reader); got.status != http.StatusTooManyRequests || got.header.Get("Retry-After") != "1" {
			t.Errorf("%s with every open read held: %d, Retry-After %q, %q", kind, got.status, got.header.Get("Retry-After"), clipBody(got.body))
		}
	}
	release()
	for _, kind := range uriKinds {
		if got := web.get(t, http.MethodGet, uriPath(u, kind), f.lab1Reader); got.status != http.StatusOK {
			t.Errorf("%s once the reads are free: %d %q", kind, got.status, clipBody(got.body))
		}
	}
}
