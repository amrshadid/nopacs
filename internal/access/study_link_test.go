// SPDX-License-Identifier: Apache-2.0

package access_test

import (
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// studyRoute is the stand-in of the route a study link is presented on.
const studyRoute = "GET /tenants/{tenant}/dicom-web/{rest...}"

// studyLinkOf returns an open link of the key k in lab.
func studyLinkOf(k testKey) access.StudyLink {
	return access.StudyLink{ID: "lnk1", KeyID: k.id, Tenant: "lab", StudyID: "stu_abcdefghijklmnop", StudyUID: "1.2.3", Method: studyRoute,
		State: access.StudyLinkOpen}
}

// open checks a request for the link's route as the server does:
// Authenticate, then Check.
func (e *env) open(l access.StudyLink, req access.Requirement, method string) (access.Decision, error) {
	cred, err := e.access.Authenticate(e.ctx, access.ForStudyLink(l), facts(method))
	if err != nil {
		return access.Decision{}, err
	}
	return e.access.Check(e.ctx, cred, req, facts(method))
}

// TestStudyLinkReadsAsItsKey guards what an open link is: its key's caller
// holding reader alone on the tenant and nothing on the installation,
// whatever the key holds, the handler told which study it opens, and every
// entry it makes naming the link and the key.
func TestStudyLinkReadsAsItsKey(t *testing.T) {
	e := linkEnv(t)
	k := e.key(time.Time{}, on(master.TenantScope(e.lab.ID), master.RoleAdmin), on(master.Installation, master.RoleAdmin))
	l := studyLinkOf(k)
	d, err := e.open(l, access.OnTenant("lab", master.RoleReader), studyRoute)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := d.Principal().StudyLink(); !ok || got != l {
		t.Errorf("the handler is told %+v, %v; want %+v", got, ok, l)
	}
	if got := d.Principal().Role(master.TenantScope(e.lab.ID)); got != master.RoleReader {
		t.Errorf("an admin key's link holds %q on the tenant, want reader", got)
	}
	if got := d.Principal().Role(master.Installation); got != "" || d.Principal().CanListTenants() {
		t.Errorf("an admin key's link holds %q on the installation, want nothing", got)
	}
	for what, details := range map[string]map[string]string{"with no details": nil, "with its own": {"study": "x"}} {
		en := d.Entry(master.OutcomeDone, "", access.Facts{Details: details})
		if en.Details[access.DetailStudyLink] != "lnk1" || en.KeyID != k.id {
			t.Errorf("an entry %s is %+v, want the link lnk1 and the key", what, en)
		}
	}
	if s := access.ForStudyLink(l).String(); strings.Contains(s, "lnk1") || strings.Contains(s, "1.2.3") || !strings.Contains(s, "study link") {
		t.Errorf("a study link's credential prints %q", s)
	}
	if access.ForStudyLink(l).KeyShaped() {
		t.Error("a study link's credential is key-shaped")
	}
	if _, err := e.access.MintLink(d, linkTarget, e.clock.Now().Add(time.Minute)); fault.KindOf(err) != fault.Denied {
		t.Errorf("a study link made a download link, which would outlive it: %v", err)
	}
}

// TestStudyLinkRefusalsAreAlike guards that a link's holder is told one
// thing, what a bad key is told, whether the token is forged, revoked or
// expired, the link names no study, its key is revoked or lost its grant, or
// the link is used for anything but a read through its route in its tenant;
// and that the audit entry alone says which it was, naming the link when
// there is one.
func TestStudyLinkRefusalsAreAlike(t *testing.T) {
	e := linkEnv(t)
	reader := on(master.TenantScope(e.lab.ID), master.RoleReader)
	k, gone, bare, masked := e.key(time.Time{}, reader), e.key(time.Time{}, reader), e.key(time.Time{}), e.maskedKey(reader)
	if _, err := e.master.RevokeKey(e.ctx, gone.id, t0, e.setupEntry(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	with := func(k testKey, change func(*access.StudyLink)) access.StudyLink {
		l := studyLinkOf(k)
		if change != nil {
			change(&l)
		}
		return l
	}
	read := access.OnTenant("lab", master.RoleReader)
	for _, c := range []struct {
		name   string
		link   access.StudyLink
		req    access.Requirement
		method string
		reason string
	}{
		{"forged", access.StudyLink{Tenant: "lab", Method: studyRoute}, read, studyRoute, "study link unknown"},
		{"revoked", with(k, func(l *access.StudyLink) { l.State = access.StudyLinkRevoked }), read, studyRoute, "study link revoked"},
		{"expired", with(k, func(l *access.StudyLink) { l.State = access.StudyLinkExpired }), read, studyRoute, "study link expired"},
		{"of no study", with(k, func(l *access.StudyLink) { l.StudyUID = "" }), read, studyRoute, "study link unknown"},
		{"of a revoked key", with(gone, nil), read, studyRoute, "key revoked"},
		{"of a key with no grant", with(bare, nil), read, studyRoute, "no sufficient grant"},
		{"on another route", with(k, nil), read, "/nopacs.v1.CatalogService/ListPatients", "study link used for something it does not open"},
		{"in another tenant", with(k, nil), access.OnTenant("clinic", master.RoleReader), studyRoute, "study link used for something it does not open"},
		{"for a change", with(k, nil), access.OnTenant("lab", master.RoleOperator), studyRoute, "study link used for something it does not open"},
		{"for what needs only a key", with(k, nil), access.Authenticated(), studyRoute, "study link used for something it does not open"},
		{"for originals", with(masked, nil), read.AnswersOriginals(), studyRoute, "study link used for something it does not open"},
	} {
		e.reset()
		_, err := e.open(c.link, c.req, c.method)
		wantErr(t, c.name, err, fault.Unauthenticated, access.MessageUnauthenticated)
		_, entries := e.recorded()
		if len(entries) != 1 || entries[0].Reason != c.reason || entries[0].Outcome != master.OutcomeRefused {
			t.Errorf("%s: the entries are %+v, want one refused for %q", c.name, entries, c.reason)
			continue
		}
		if got := entries[0].Details[access.DetailStudyLink]; got != c.link.ID {
			t.Errorf("%s: the entry names the link %q, want %q", c.name, got, c.link.ID)
		}
	}
	// The same key and link, used for what they are for, so the cases above
	// are refused for what they name.
	if _, err := e.open(studyLinkOf(k), read, studyRoute); err != nil {
		t.Errorf("the link itself: %v", err)
	}
}
