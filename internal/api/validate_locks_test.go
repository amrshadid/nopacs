// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// slowHooks is fakeWebhooks whose test delivery to a webhook not saved
// waits until release is closed, as an endpoint that answers slowly does.
type slowHooks struct {
	*fakeWebhooks
	entered, release chan struct{}
}

// TestCandidate waits for release, then answers as fakeWebhooks does.
func (s *slowHooks) TestCandidate(ctx context.Context, tn string, w tenant.Webhook, fresh bool) (api.WebhookTestResult, error) {
	close(s.entered)
	<-s.release
	return s.fakeWebhooks.TestCandidate(ctx, tn, w, fresh)
}

// settingDone changes webhook.destinations as the local operator, a change
// that takes the write lock of the installation's places, and says on done
// when it ended.
func settingDone(f *webhookFixture, done chan<- struct{}) {
	_ = call(f.as(local).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: settings.WebhookDestinations, Scope: installation(),
		Value: webhookDestinations + "\nother.example"}})
	close(done)
}

// TestWebhookTestHoldsNoLock guards that a webhook's test delivery made
// for validate_only holds no lock of the installation's places: while an
// endpoint takes its time to answer, a change of a setting that takes the
// write lock, and an ordinary add behind it, finish. Held through the
// delivery, the lock would make every tenant's adds wait on one slow
// endpoint.
func TestWebhookTestHoldsNoLock(t *testing.T) {
	t.Parallel()
	f := newWebhookFixture(t)
	slow := &slowHooks{fakeWebhooks: f.hooks, entered: make(chan struct{}), release: make(chan struct{})}
	api.SetWebhooks(f.handlers, slow)
	validated := make(chan outcome, 1)
	go func() {
		validated <- call(f.as(f.lab1Admin).webhooks.CreateWebhook, &v1.CreateWebhookRequest{Tenant: "lab1", Name: "slow", Url: "https://hooks.lab.example/in", ValidateOnly: true})
	}()
	<-slow.entered
	setting := make(chan struct{})
	go settingDone(f, setting)
	select {
	case <-setting:
	case <-time.After(5 * time.Second):
		t.Error("a change of a setting waited on a webhook's test delivery")
	}
	close(slow.release)
	if o := <-validated; o.err != nil {
		t.Fatal(o.err)
	}
	<-setting
}

// TestS3StorageTestHoldsNoLock guards the same for an S3 storage's test
// made for validate_only: while the store takes its time to answer, a
// change of a setting that takes the write lock of the installation's
// places finishes.
func TestS3StorageTestHoldsNoLock(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	pgTenant(t, f, "pg1")
	f.setSetting(installation(), settings.StorageS3Endpoints, srv.URL+" plain-http private-address")
	validated := make(chan outcome, 1)
	go func() {
		validated <- call(f.as(local).storages.CreateStorage, &v1.CreateStorageRequest{Tenant: "pg1", Storage: s3Storage("cold", srv.URL, "secret-one"), ValidateOnly: true})
	}()
	<-entered
	setting := make(chan struct{})
	go func() {
		_ = call(f.as(local).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: settings.StorageS3Endpoints, Scope: installation(),
			Value: srv.URL + " plain-http private-address\nhttps://s3.other.example"}})
		close(setting)
	}()
	select {
	case <-setting:
	case <-time.After(5 * time.Second):
		t.Error("a change of a setting waited on an S3 storage's test")
	}
	close(release)
	if o := <-validated; o.err != nil {
		t.Fatal(o.err)
	}
	<-setting
}

// TestValidatedEntryNamesTheDestination guards the entry of a test not
// saved: it records where the server reached, as the add records it (a
// DIMSE sender's host and port, a webhook's URL by its origin and keyed
// digest), and never the token a URL holds.
func TestValidatedEntryNamesTheDestination(t *testing.T) {
	t.Parallel()
	f := newWebhookFixture(t)
	f.hooks.result = api.WebhookTestResult{Code: 204, Delivered: true}
	o := call(f.as(f.lab1Admin).webhooks.CreateWebhook, &v1.CreateWebhookRequest{Tenant: "lab1", Name: "w", Url: "https://hooks.lab.example/in?token=abc", ValidateOnly: true})
	if o.err != nil {
		t.Fatal(o.err)
	}
	f.checkAudit(t, "webhook", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"url": "*", "validate_only": "true"}})
	for _, en := range entriesOf(f.tenantLog("lab1"), o.requestID) {
		if u := en.Details["url"]; u == "" || containsToken(u) {
			t.Errorf("the entry's url %q", u)
		}
	}
	sf := newSenderFixture(t)
	fake := sf.sending()
	fake.results = passedSteps
	o = call(sf.as(sf.lab1Admin).senders.CreateSender, &v1.CreateSenderRequest{Tenant: "lab1", Sender: dimseTo("pacs", "pacs.lab.example", 104), ValidateOnly: true})
	if o.err != nil {
		t.Fatal(o.err)
	}
	sf.checkAudit(t, "sender", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"destination": "pacs.lab.example:104"}})
}

// containsToken reports whether s holds the test URL's token.
func containsToken(s string) bool {
	for i := 0; i+3 <= len(s); i++ {
		if s[i:i+3] == "abc" {
			return true
		}
	}
	return false
}
