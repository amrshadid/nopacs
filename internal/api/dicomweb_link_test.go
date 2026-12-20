// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// linkForm is one of the two ways a study link's holder presents it: the root
// it asks under, and the credential it sends there.
type linkForm struct {
	name, root string
	as         caller
}

// formsOf returns the two ways of the link made.
func formsOf(res *v1.CreateStudyLinkResponse) []linkForm {
	return []linkForm{
		{"in a header", res.GetTenantPath() + "/", caller{key: res.GetToken()}},
		{"in the path", res.GetLinkPath() + "/", caller{}},
	}
}

// ask makes one request of rest under the form's root.
func (f *linkFixture) ask(t testing.TB, fm linkForm, rest string, headers ...string) httpAnswer {
	t.Helper()
	return f.s.get(t, http.MethodGet, fm.root+rest, fm.as, headers...)
}

// resourcesOf returns one request of every kind of DICOMweb read that names
// the study of u: the searches under it, its retrieves, metadata, frames,
// pictures and a bulk data of one instance.
func resourcesOf(u uids) []string {
	study := "studies/" + u.studyUID
	series := study + "/series/" + u.seriesUID
	in := series + "/instances/" + u.sop
	return []string{
		study + "/series", study + "/instances", series + "/instances",
		study, series, in, study + "/metadata", series + "/metadata", in + "/metadata",
		in + "/frames/1", in + "/rendered", in + "/frames/1/rendered", in + "/thumbnail", in + "/frames/1/thumbnail",
		study + "/thumbnail", series + "/thumbnail", study + "/rendered", series + "/rendered", in + "/bulkdata/7FE00010",
	}
}

// TestStudyLinkOpensItsStudyAlone guards what a study link opens, by its
// header and by its path: every read of its study as the key that made it is
// answered, and every read of another study of the tenant answered byte for
// byte as a study the tenant does not hold.
func TestStudyLinkOpensItsStudyAlone(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	absent := uids{"2.25.101", "2.25.102", "2.25.103"}
	// A study of the link's with the series or the instance of another: the
	// pair names nothing either.
	crossed := uids{f.a.studyUID, f.b.seriesUID, f.b.sop}
	neither := uids{f.a.studyUID, absent.seriesUID, absent.sop}
	for _, fm := range formsOf(f.made(t, nil)) {
		for i, rest := range resourcesOf(f.a.uids) {
			key, got := f.get(t, rest), f.ask(t, fm, rest)
			if got.status != key.status || got.header.Get("Content-Type") == "" && key.status == http.StatusOK || len(got.body) == 0 && len(key.body) > 0 {
				t.Errorf("%s, %s: %d with %d bytes, and the key %d with %d", fm.name, rest, got.status, len(got.body), key.status, len(key.body))
			}
			if i < 17 && got.status != http.StatusOK {
				t.Errorf("%s, %s of the link's study: %d %q", fm.name, rest, got.status, clipBody(got.body))
			}
		}
		for name, pair := range map[string][2]uids{"another study": {f.b.uids, absent}, "another study's series": {crossed, neither}} {
			theirs, none := resourcesOf(pair[0]), resourcesOf(pair[1])
			for i, rest := range theirs {
				if !strings.Contains(rest, "/series/") && name == "another study's series" {
					continue
				}
				got, want := f.ask(t, fm, rest), f.ask(t, fm, none[i])
				if got.status != want.status || !bytes.Equal(got.body, want.body) {
					t.Errorf("%s, %s of %s: %d %q, want as one not held: %d %q", fm.name, rest, name, got.status, clipBody(got.body), want.status, clipBody(want.body))
				}
				if got.status == http.StatusOK && strings.TrimSpace(string(got.body)) != "[]" {
					t.Errorf("%s, %s of %s is answered: %q", fm.name, rest, name, clipBody(got.body))
				}
			}
		}
	}
}

// TestStudyLinkSearchesItsStudyAlone guards every search by a study link, at
// the three levels and whatever it asks: it answers the link's study, or
// nothing, and never a value of another study; what it answers of the link's
// study is what the key's search of that study answers.
func TestStudyLinkSearchesItsStudyAlone(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	nameOf := func(s linkStudy) string {
		got := results(t, f.get(t, "studies?StudyInstanceUID="+s.studyUID))
		if len(got) != 1 {
			t.Fatalf("%d studies of one UID", len(got))
		}
		return value(got[0], "00100010")
	}
	a, b := f.a, f.b
	both := a.studyUID + "," + b.studyUID
	for _, fm := range formsOf(f.made(t, nil)) {
		for _, level := range []string{"studies", "series", "instances"} {
			whole := len(results(t, f.get(t, level+"?StudyInstanceUID="+a.studyUID)))
			for _, c := range []struct {
				keys string
				// found is whether the link's study answers.
				found bool
			}{
				{"", true}, {"?includefield=all", true}, {"?limit=1000", true}, {"?StudyInstanceUID=" + a.studyUID, true}, {"?StudyInstanceUID=" + both, true},
				{"?PatientID=" + a.patient, true}, {"?PatientID=*", true}, {"?PatientName=*", true},
				{"?StudyInstanceUID=" + b.studyUID, false}, {"?PatientID=" + b.patient, false}, {"?PatientID=" + b.patient + "&StudyInstanceUID=" + b.studyUID, false},
				{"?PatientName=" + strings.ReplaceAll(nameOf(b), " ", "%20"), false}, {"?0020000D=" + b.studyUID, false},
			} {
				got := results(t, f.ask(t, fm, level+c.keys))
				want := 0
				if c.found {
					want = whole
				}
				if strings.HasPrefix(c.keys, "?PatientID="+a.patient) {
					// Which levels match a patient's label is the search's own
					// rule; the link's answer is the key's.
					want = len(results(t, f.get(t, level+c.keys+"&StudyInstanceUID="+a.studyUID)))
				}
				if len(got) != want {
					t.Errorf("%s, %s%s: %d results, want %d", fm.name, level, c.keys, len(got), want)
				}
				for _, r := range got {
					if value(r, "0020000D") != a.studyUID {
						t.Errorf("%s, %s%s answers the study %s", fm.name, level, c.keys, value(r, "0020000D"))
					}
				}
			}
			// What a page leaves out, and so the Warning of more results, is
			// counted within the link's study.
			if level == "studies" {
				if h := f.ask(t, fm, "studies?limit=1").header.Get("Warning"); h != "" {
					t.Errorf("%s: a page of the one study warns %q", fm.name, h)
				}
				if got := results(t, f.ask(t, fm, "studies?offset=1")); len(got) != 0 {
					t.Errorf("%s: a second study at offset 1", fm.name)
				}
			}
		}
		for _, level := range []string{"series?SeriesInstanceUID=" + b.seriesUID, "instances?SOPInstanceUID=" + b.sop, "instances?SeriesInstanceUID=" + b.seriesUID} {
			if got := results(t, f.ask(t, fm, level)); len(got) != 0 {
				t.Errorf("%s, %s: %d results of another study", fm.name, level, len(got))
			}
		}
		// A query the protocol refuses is refused however it came.
		if key, got := f.get(t, "studies?NotAKey=1"), f.ask(t, fm, "studies?NotAKey=1"); key.status != got.status || got.status != http.StatusBadRequest {
			t.Errorf("%s: a key not served is %d, and %d to the key", fm.name, got.status, key.status)
		}
	}
}

// TestStudyLinkAnswersStayUnderItsRoot guards the URLs in an answer to a study
// link (Retrieve URL, BulkDataURI): each is under the root that was asked, so
// a viewer that can send no header is never sent to one that needs it, and
// each answers when followed as the link was presented.
func TestStudyLinkAnswersStayUnderItsRoot(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	res := f.made(t, nil)
	for _, fm := range formsOf(res) {
		root, seen := f.s.url+fm.root, 0
		check := func(where, u string) {
			t.Helper()
			if !strings.HasPrefix(u, root) {
				t.Errorf("%s: %s names %q, want it under the root asked", fm.name, where, u)
				return
			}
			seen++
			if a := f.ask(t, fm, strings.TrimPrefix(u, root)); a.status != http.StatusOK {
				t.Errorf("%s: %s names a URL that answers %d", fm.name, where, a.status)
			}
		}
		for _, level := range []string{"studies", "series", "instances"} {
			for _, r := range results(t, f.ask(t, fm, level)) {
				check(level, value(r, "00081190"))
			}
		}
		bulk := 0
		for _, in := range results(t, f.ask(t, fm, "studies/"+f.a.studyUID+"/metadata")) {
			for tag, el := range in {
				if u, ok := el["BulkDataURI"].(string); ok {
					check("metadata "+tag, u)
					bulk++
				}
			}
		}
		if seen == 0 || bulk == 0 {
			t.Errorf("%s: %d URLs seen, %d of them bulk data", fm.name, seen, bulk)
		}
		if a := f.ask(t, fm, "studies"); fm.as.key != "" && bytes.Contains(a.body, []byte(res.GetToken())) {
			t.Errorf("%s: an answer holds the token", fm.name)
		}
	}
	// Behind a proxy, the installation's public URL comes before either root.
	f.f.setSetting(installation(), "server.public-url", "https://archive.example.org/nopacs")
	for _, fm := range formsOf(res) {
		if got := value(results(t, f.ask(t, fm, "studies"))[0], "00081190"); !strings.HasPrefix(got, "https://archive.example.org/nopacs"+fm.root) {
			t.Errorf("%s, with a public URL: %q", fm.name, got)
		}
	}
}

// TestStudyLinkRefusalsAreAlike guards what a holder learns from a link that
// opens nothing: forged, expired, revoked, of a key revoked or without its
// grant, and of another tenant, in both forms, all get one answer, and only
// the installation's log says which it was, and of which link.
func TestStudyLinkRefusalsAreAlike(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	holder := func() (caller, string) { return f.f.key(f.f.onTenant("lab1", master.RoleReader)) }
	of := func(c caller) *v1.CreateStudyLinkResponse {
		return mustCall[*v1.CreateStudyLinkResponse](t, "make", f.link(c, nil))
	}
	k1, k1ID := holder()
	k2, k2ID := holder()
	keyRevoked, grantLost, revoked := of(k1), of(k2), f.made(t, nil)
	expired := f.made(t, func(r *v1.CreateStudyLinkRequest) { r.Lifetime = durationpb.New(time.Minute) })
	live := f.made(t, nil)
	mustCall[*v1.RevokeKeyResponse](t, "revoke the key", call(f.f.as(f.f.instAdmin).access.RevokeKey, &v1.RevokeKeyRequest{Id: k1ID}))
	mustCall[*v1.UnsetGrantResponse](t, "unset", call(f.f.as(f.f.instAdmin).access.UnsetGrant, &v1.UnsetGrantRequest{KeyId: k2ID, Scope: tenantScope("lab1")}))
	f.revoke(t, revoked.GetLink().GetId())
	f.f.advance(2 * time.Minute)

	made := func(tenantName, token string) *v1.CreateStudyLinkResponse {
		return &v1.CreateStudyLinkResponse{Token: token, LinkPath: api.StudyLinkPath(tenantName, token), TenantPath: "/tenants/" + tenantName + "/dicom-web"}
	}
	forged := made("lab1", "nopacslink_"+strings.Repeat("A", 43))
	rest := "studies/" + f.a.studyUID + "/metadata"
	for i, fm := range formsOf(forged) {
		want := f.ask(t, fm, rest)
		if want.status != http.StatusUnauthorized {
			t.Fatalf("%s: a forged link is %d", fm.name, want.status)
		}
		for _, c := range []struct {
			name   string
			res    *v1.CreateStudyLinkResponse
			reason string
		}{
			{"forged", forged, "unknown"}, {"expired", expired, "expired"}, {"revoked", revoked, "revoked"}, {"of a revoked key", keyRevoked, "revoked"},
			{"of a key without its grant", grantLost, ""}, {"on another tenant", made("lab2", live.GetToken()), "unknown"},
			{"on a tenant that is not there", made("nothere", live.GetToken()), "unknown"},
		} {
			fm := formsOf(c.res)[i]
			for _, rest := range []string{rest, "studies", "studies/" + f.b.studyUID, "studies?NotAKey=1"} {
				got := f.ask(t, fm, rest)
				if got.status != want.status || !bytes.Equal(got.body, want.body) {
					t.Errorf("%s, %s, %s: %d %q, want what a forged one gets: %d %q", c.name, fm.name, rest, got.status, clipBody(got.body), want.status, clipBody(want.body))
				}
				en := entriesOf(f.f.masterLog(), got.header.Get(api.RequestIDHeader))
				if len(en) != 1 || en[0].Outcome != master.OutcomeRefused || !strings.Contains(en[0].Reason, c.reason) {
					t.Errorf("%s, %s: the installation's entries are %+v, want one refused with %q", c.name, fm.name, en, c.reason)
					continue
				}
				if id := c.res.GetLink().GetId(); en[0].Details["study_link"] != id {
					t.Errorf("%s, %s: the entry names the link %q, want %q", c.name, fm.name, en[0].Details["study_link"], id)
				}
				if strings.Contains(fmt.Sprintf("%+v", en[0]), c.res.GetToken()) {
					t.Errorf("%s, %s: the entry holds the token", c.name, fm.name)
				}
			}
		}
	}
	for _, fm := range formsOf(live) {
		if a := f.ask(t, fm, rest); a.status != http.StatusOK {
			t.Errorf("an open link %s beside them: %d", fm.name, a.status)
		}
	}
	// A token that is not the form of one, on the path.
	for _, tok := range []string{"nopacslink_short", strings.Repeat("A", 43), f.f.lab1Reader.key} {
		if a := f.s.get(t, http.MethodGet, api.StudyLinkPath("lab1", tok)+"/studies", nobody); a.status != http.StatusUnauthorized {
			t.Errorf("a path that holds no link's token: %d", a.status)
		}
	}
}

// TestStudyLinkIsAuditedAsItsKeysRead guards the entry of each read by a study
// link: in the tenant's log, by the key that made the link, with the link's
// id, under the pattern of the route it came by, and nowhere the token; and
// the headers that keep an answer out of a cache and its URL out of a
// referrer, on a refusal by the handler too.
func TestStudyLinkIsAuditedAsItsKeysRead(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	res := f.made(t, nil)
	for i, fm := range formsOf(res) {
		pattern := []string{api.DICOMwebPattern, api.StudyLinkPattern}[i]
		for _, c := range []struct {
			rest    string
			outcome master.Outcome
		}{
			{"studies", master.OutcomeDone}, {"studies?StudyInstanceUID=" + f.b.studyUID, master.OutcomeDone},
			{"studies/" + f.a.studyUID, master.OutcomeDone}, {"studies/" + f.b.studyUID, master.OutcomeFailed},
		} {
			a := f.ask(t, fm, c.rest)
			if a.header.Get("Cache-Control") != "private, no-store" || a.header.Get("Referrer-Policy") != "no-referrer" {
				t.Errorf("%s, %s: %d with Cache-Control %q and Referrer-Policy %q", fm.name, c.rest, a.status, a.header.Get("Cache-Control"), a.header.Get("Referrer-Policy"))
			}
			en := entriesOf(f.f.tenantLog("lab1"), a.header.Get(api.RequestIDHeader))
			if len(en) != 1 || en[0].Outcome != c.outcome || en[0].Method != pattern || en[0].KeyID != f.f.lab1ReaderID || en[0].Details["study_link"] != res.GetLink().GetId() {
				t.Errorf("%s, %s: the entries are %+v", fm.name, c.rest, en)
			}
		}
	}
	for _, en := range append(f.f.tenantLog("lab1"), f.f.masterLog()...) {
		if strings.Contains(fmt.Sprintf("%+v", en), res.GetToken()) {
			t.Errorf("an entry holds the token: %+v", en)
		}
	}
	// A key's own read carries none of it.
	a := f.get(t, "studies")
	if en := entriesOf(f.f.tenantLog("lab1"), a.header.Get(api.RequestIDHeader)); len(en) != 1 || en[0].Details["study_link"] != "" {
		t.Errorf("a key's own read: %+v", en)
	}
}

// TestStudyLinkFollowsItsStudy guards the link's hold on its study by the
// archive's stable id: a series that arrives after the link is seen, a
// relabel of the patient keeps it, and a delete leaves searches of nothing
// and retrieves of a study not found, never another study.
func TestStudyLinkFollowsItsStudy(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	res := f.made(t, nil)
	forms := formsOf(res)
	before := len(results(t, f.ask(t, forms[0], "series")))
	late := otherUID(t, reUID(t, corpusFile(t, "MR_small.dcm"), '4'), header.SeriesUID)
	f.webFixture.a.send(t, "scanner1", late)
	for _, fm := range forms {
		if got := len(results(t, f.ask(t, fm, "series"))); got != before+1 {
			t.Errorf("%s: %d series after one more arrived, want %d", fm.name, got, before+1)
		}
		if a := f.ask(t, fm, instancePath(uidsOfFile(t, late))+"/metadata"); a.status != http.StatusOK {
			t.Errorf("%s: an instance that arrived later: %d", fm.name, a.status)
		}
	}
	// A correction is answered at once and commits in the background.
	f.webFixture.a.settle(t)
	committed := func(cor *v1.Correction) {
		t.Helper()
		f.f.waitCorrection(t, cor.GetId(), func(c *v1.Correction) bool { return c.GetState() == v1.CorrectionState_CORRECTION_STATE_COMMITTED })
	}
	relabel := mustCall[*v1.RelabelResponse](t, "relabel", relabelCall(patientTarget(f.a.patient), "RENAMED")(f.f.as(f.f.lab1Admin))).GetCorrection()
	committed(relabel)
	for _, fm := range forms {
		got := results(t, f.ask(t, fm, "studies"))
		if len(got) != 1 || value(got[0], "00100020") != "RENAMED" || value(got[0], "0020000D") != f.a.studyUID {
			t.Errorf("%s: after a relabel: %v", fm.name, got)
		}
		if a := f.ask(t, fm, "studies/"+f.a.studyUID+"/metadata"); a.status != http.StatusOK {
			t.Errorf("%s: a retrieve after a relabel: %d", fm.name, a.status)
		}
	}
	// A delete waits for the relabel's grace to end, or for its purge.
	mustCall[*v1.PurgeCorrectionResponse](t, "purge", purgeCall(relabel.GetId())(f.f.as(f.f.lab1Admin)))
	f.f.waitCorrection(t, relabel.GetId(), purged)
	prev := mustCall[*v1.DeleteResponse](t, "preview", deleteCall(patientTarget("RENAMED"), "consent withdrawn", "", true)(f.f.as(f.f.lab1Admin)))
	committed(mustCall[*v1.DeleteResponse](t, "delete", deleteCall(patientTarget("RENAMED"), "consent withdrawn", prev.GetPreview().GetConfirm(), false)(f.f.as(f.f.lab1Admin))).GetCorrection())
	for _, fm := range forms {
		for _, level := range []string{"studies", "series", "instances", "studies?StudyInstanceUID=" + f.a.studyUID, "studies/" + f.a.studyUID + "/series"} {
			if a := f.ask(t, fm, level); a.status != http.StatusOK && a.status != http.StatusNotFound || a.status == http.StatusOK && len(results(t, a)) != 0 {
				t.Errorf("%s: %s of a deleted study: %d %q", fm.name, level, a.status, clipBody(a.body))
			}
		}
		for _, s := range []string{f.a.studyUID, f.b.studyUID} {
			if a := f.ask(t, fm, "studies/"+s+"/metadata"); a.status != http.StatusNotFound {
				t.Errorf("%s: a retrieve once the study is deleted: %d", fm.name, a.status)
			}
		}
	}
	got := mustCall[*v1.GetStudyLinkResponse](t, "get", call(f.f.as(f.f.lab1Reader).studyLinks.GetStudyLink, &v1.GetStudyLinkRequest{Tenant: "lab1", Id: res.GetLink().GetId()})).GetLink()
	if got.GetStudy() != "" || got.GetStudyUid() != "" || got.GetStudyId() != f.a.id {
		t.Errorf("the link of a deleted study: %v", got)
	}
}

// TestStudyLinkEndedWhilePlannedSendsNothing guards an answer that takes longer
// to plan than its link has left: the link is judged again just before the
// first byte, for a search, an empty one, a retrieve, metadata, frames and
// pictures, and a link that ended, or whose key did, is refused as one that
// arrives now, with the end in the installation's log; a check that cannot
// be made sends nothing either.
func TestStudyLinkEndedWhilePlannedSendsNothing(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	in := instancePath(f.a.uids)
	rests := []string{"studies", "studies?PatientID=nobody", "studies?StudyInstanceUID=" + f.b.studyUID, "studies/" + f.a.studyUID, "studies/" + f.a.studyUID + "/metadata",
		in, in + "/metadata", in + "/frames/1", in + "/rendered", in + "/thumbnail", in + "/frames/1/rendered"}
	var (
		planned atomic.Pointer[func()]
		away    atomic.Bool
	)
	api.SetBeforeLinkCheck(f.s.h, func() {
		if run := planned.Load(); run != nil {
			(*run)()
		}
	})
	api.SetLinkLookupFails(f.s.h, func() error {
		if away.Load() {
			return fault.New(fault.Unavailable, "the database does not answer")
		}
		return nil
	})
	// run asks rest of a link of its own in each form, with end run once the
	// answer is planned.
	run := func(name string, rests []string, status int, reason string, end func(*v1.CreateStudyLinkResponse, string)) {
		t.Helper()
		for _, rest := range rests {
			for i := range 2 {
				key, keyID := f.f.key(f.f.onTenant("lab1", master.RoleReader))
				res := mustCall[*v1.CreateStudyLinkResponse](t, "make", f.link(key, func(r *v1.CreateStudyLinkRequest) { r.Lifetime = durationpb.New(time.Hour) }))
				fm := formsOf(res)[i]
				if a := f.ask(t, fm, rest); a.status != http.StatusOK {
					t.Fatalf("%s, %s before: %d", fm.name, rest, a.status)
				}
				var ran atomic.Int64
				first := func() {
					if ran.Add(1) == 1 {
						end(res, keyID)
					}
				}
				planned.Store(&first)
				a := f.ask(t, fm, rest)
				planned.Store(nil)
				away.Store(false)
				if ran.Load() == 0 {
					t.Errorf("%s, %s: the link was not judged again", fm.name, rest)
				}
				if a.status != status || len(a.body) != 0 {
					t.Errorf("%s, %s, %s: %d with %d bytes, want %d and none", name, fm.name, rest, a.status, len(a.body), status)
				}
				if reason == "" {
					continue
				}
				en := entriesOf(f.f.masterLog(), a.header.Get(api.RequestIDHeader))
				if len(en) != 1 || en[0].Outcome != master.OutcomeRefused || !strings.Contains(en[0].Reason, reason) || en[0].Details["study_link"] != res.GetLink().GetId() {
					t.Errorf("%s, %s, %s: the entries are %+v, want one refused with %q", name, fm.name, rest, en, reason)
				}
			}
		}
	}
	run("revoked", rests, http.StatusUnauthorized, "revoked while", func(res *v1.CreateStudyLinkResponse, _ string) {
		mustCall[*v1.RevokeStudyLinkResponse](t, "revoke", call(f.f.as(f.f.lab1Admin).studyLinks.RevokeStudyLink, &v1.RevokeStudyLinkRequest{Tenant: "lab1", Id: res.GetLink().GetId()}))
	})
	some := []string{"studies", "studies?PatientID=nobody", in + "/rendered"}
	run("the key revoked", some, http.StatusUnauthorized, "revoked", func(_ *v1.CreateStudyLinkResponse, keyID string) {
		mustCall[*v1.RevokeKeyResponse](t, "revoke the key", call(f.f.as(f.f.instAdmin).access.RevokeKey, &v1.RevokeKeyRequest{Id: keyID}))
	})
	run("the grant lost", some, http.StatusUnauthorized, "", func(_ *v1.CreateStudyLinkResponse, keyID string) {
		mustCall[*v1.UnsetGrantResponse](t, "unset", call(f.f.as(f.f.instAdmin).access.UnsetGrant, &v1.UnsetGrantRequest{KeyId: keyID, Scope: tenantScope("lab1")}))
	})
	run("the check cannot be made", some, http.StatusServiceUnavailable, "", func(*v1.CreateStudyLinkResponse, string) { away.Store(true) })
	run("expired", some, http.StatusUnauthorized, "expired while", func(*v1.CreateStudyLinkResponse, string) { f.f.advance(2 * time.Hour) })
}

// heldWriter is a client that stops reading: the first bytes of a body wait
// until release is closed, and held is closed once they do.
type heldWriter struct {
	*httptest.ResponseRecorder
	once          sync.Once
	held, release chan struct{}
}

// Write waits at the first bytes of the body, then writes as the recorder
// does.
func (w *heldWriter) Write(b []byte) (int, error) {
	w.once.Do(func() {
		close(w.held)
		<-w.release
	})
	return w.ResponseRecorder.Write(b)
}

// TestStudyLinkEndCutsAnAnswerInProgress guards an answer whose link ends
// after its first byte: the next check cuts it, in both forms, and the
// installation's log says the link ended; while the same answer of a link
// whose check only fails, as a database briefly away makes it, runs to its
// end.
func TestStudyLinkEndCutsAnAnswerInProgress(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	api.SetRecheck(f.s.h, 20*time.Millisecond)
	var (
		away   atomic.Bool
		checks atomic.Int64
	)
	api.SetLinkLookupFails(f.s.h, func() error {
		if !away.Load() {
			return nil
		}
		checks.Add(1)
		return fault.New(fault.Unavailable, "the database does not answer")
	})
	rest := "studies/" + f.a.studyUID
	whole := f.get(t, rest, "Accept", `multipart/related; type="application/dicom"; transfer-syntax=*`)
	if whole.status != http.StatusOK || len(whole.body) < 64<<10 {
		t.Fatalf("the study: %d, %d bytes; the test needs more than the server holds back", whole.status, len(whole.body))
	}
	// stream asks the study and runs during once the first bytes are on their
	// way; it reports the body, its request's id, and whether it was cut.
	stream := func(fm linkForm, during func()) (int, string, bool) {
		w := &heldWriter{ResponseRecorder: httptest.NewRecorder(), held: make(chan struct{}), release: make(chan struct{})}
		r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, fm.root+rest, nil)
		r.Header.Set("Accept", `multipart/related; type="application/dicom"; transfer-syntax=*`)
		if fm.as.key != "" {
			r.Header.Set("Authorization", "Bearer "+fm.as.key)
		}
		cut := make(chan bool, 1)
		go func() {
			defer func() {
				err, _ := recover().(error)
				cut <- errors.Is(err, http.ErrAbortHandler)
			}()
			f.s.webStandIn(f.s.h, w, r)
		}()
		select {
		case <-w.held:
		case <-time.After(20 * time.Second):
			t.Fatal("the answer never began")
		}
		during()
		close(w.release)
		ended := <-cut
		return w.Body.Len(), w.Header().Get(api.RequestIDHeader), ended
	}
	for i := range 2 {
		res := f.made(t, nil)
		fm := formsOf(res)[i]
		checks.Store(0)
		n, _, cut := stream(fm, func() {
			// The judgment before the first byte has passed; the lookups fail
			// once the answer runs.
			away.Store(true)
			for deadline := time.Now().Add(10 * time.Second); checks.Load() < 3 && time.Now().Before(deadline); {
				time.Sleep(5 * time.Millisecond)
			}
		})
		away.Store(false)
		if cut || n != len(whole.body) || checks.Load() < 3 {
			t.Errorf("%s: a check that failed %d times: cut %v after %d of %d bytes, want it whole", fm.name, checks.Load(), cut, n, len(whole.body))
		}

		n, id, cut := stream(fm, func() {
			f.f.setSetting(tenantScope("lab1"), "study-link.enabled", "false")
			time.Sleep(300 * time.Millisecond)
		})
		f.f.setSetting(tenantScope("lab1"), "study-link.enabled", "true")
		if en := entriesOf(f.f.masterLog(), id); !cut || n >= len(whole.body) || len(en) != 1 || !strings.Contains(en[0].Reason, "turned off") {
			t.Errorf("%s: an answer while links were turned off: cut %v after %d of %d bytes, entries %+v", fm.name, cut, n, len(whole.body), en)
		}

		n, id, cut = stream(fm, func() {
			f.revoke(t, res.GetLink().GetId())
			time.Sleep(300 * time.Millisecond)
		})
		if !cut || n >= len(whole.body) {
			t.Errorf("%s: an answer whose link was revoked: cut %v after %d of %d bytes", fm.name, cut, n, len(whole.body))
		}
		en := entriesOf(f.f.masterLog(), id)
		if len(en) != 1 || en[0].Outcome != master.OutcomeRefused || !strings.Contains(en[0].Reason, "revoked while") || en[0].Details["study_link"] != res.GetLink().GetId() {
			t.Errorf("%s: the cut answer's entries are %+v", fm.name, en)
		}
	}
}

// TestStudyLinkOfAMaskedKeyShowsWhatTheKeySees guards a masked key's link: it
// opens a study de-identified whole as the key does, and once an instance
// archived as received arrives in it, it opens it no more, as the key's own
// reads do not.
func TestStudyLinkOfAMaskedKeyShowsWhatTheKeySees(t *testing.T) {
	t.Parallel()
	pf, a, _, clean := mixedSeries(t)
	pf.setSetting(tenantScope("lab1"), "study-link.enabled", "true")
	masked, _ := pf.maskedKey(pf.onTenant("lab1", master.RoleReader))
	res := mustCall[*v1.CreateStudyLinkResponse](t, "make", call(pf.as(masked).studyLinks.CreateStudyLink,
		&v1.CreateStudyLinkRequest{Tenant: "lab1", Study: clean.Patient + "/" + clean.Study}))
	f := &linkFixture{webFixture: &webFixture{f: pf, a: a, s: serveWeb(t, pf.env)}}
	study, err := a.p.CatalogStudy(ctx, clean.Patient, clean.Study)
	if err != nil {
		t.Fatal(err)
	}
	rest := "studies/" + study.StudyUID + "/metadata"
	for _, fm := range formsOf(res) {
		if got := results(t, f.ask(t, fm, "studies")); len(got) != 1 {
			t.Errorf("%s: %d studies, want the one", fm.name, len(got))
		}
		if a := f.ask(t, fm, rest); a.status != http.StatusOK {
			t.Errorf("%s: %d %q", fm.name, a.status, clipBody(a.body))
		}
	}
	held := a.held(t, clean)[0]
	a.send(t, "scanner1", otherUID(t, a.bytesOf(t, held), header.SOPInstanceUID))
	a.settle(t)
	for _, fm := range formsOf(res) {
		if got := results(t, f.ask(t, fm, "studies")); len(got) != 0 {
			t.Errorf("%s: a study that now holds an instance as received is searched: %v", fm.name, got)
		}
		key, got := f.s.get(t, http.MethodGet, webPath(rest), masked), f.ask(t, fm, rest)
		if got.status != key.status || got.status == http.StatusOK {
			t.Errorf("%s: a study that now holds an instance as received: %d, and %d to the key", fm.name, got.status, key.status)
		}
	}
}

// TestStudyLinkOfAnIDGivenToAnotherStudyOpensNothing guards a link whose study's
// stable id the catalog gives another study, as a rebuild from copied
// metadata files can: the study the id now names is not opened, nor anything
// else.
func TestStudyLinkOfAnIDGivenToAnotherStudyOpensNothing(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	tok := "nopacslink_" + strings.Repeat("Q", 43)
	now := f.f.now()
	// The link was made for the study of a's UID, under the id b has now.
	if _, err := f.webFixture.a.p.CreateStudyLink(ctx, tenant.NewStudyLink{ID: "crossed", OwnerKey: f.f.lab1ReaderID, StudyID: f.b.id, StudyUID: f.a.studyUID,
		Expires: now.Add(time.Hour), TokenSHA256: sha256.Sum256([]byte(tok))}, now, f.f.setupEntry()); err != nil {
		t.Fatal(err)
	}
	for _, fm := range formsOf(&v1.CreateStudyLinkResponse{Token: tok, LinkPath: api.StudyLinkPath("lab1", tok), TenantPath: "/tenants/lab1/dicom-web"}) {
		for _, level := range []string{"studies", "series", "instances"} {
			if got := results(t, f.ask(t, fm, level)); len(got) != 0 {
				t.Errorf("%s: %s answers %d", fm.name, level, len(got))
			}
		}
		for _, s := range []linkStudy{f.a, f.b} {
			if a := f.ask(t, fm, "studies/"+s.studyUID); a.status != http.StatusNotFound {
				t.Errorf("%s: a retrieve: %d", fm.name, a.status)
			}
		}
	}
}
