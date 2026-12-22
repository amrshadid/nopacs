// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// openWatch opens a stream and reads its opening keep-alive.
func openWatch(t *testing.T, c clients, r *v1.WatchRequest) (nopacsv1connect.MonitorServiceWatchClientStream, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	s, err := c.monitor.Watch(ctx, r)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	first, err := s.Receive()
	if err != nil || first.GetKeepAlive() == nil {
		cancel()
		t.Fatalf("the first message: %v (%v), want a keep-alive", first, err)
	}
	return s, cancel
}

// nextEvent reads the stream's next event, past keep-alives.
func nextEvent(t *testing.T, s nopacsv1connect.MonitorServiceWatchClientStream) *v1.Event {
	t.Helper()
	for {
		m, err := s.Receive()
		if err != nil {
			t.Fatalf("the stream ended: %v", err)
		}
		if e := m.GetEvent(); e != nil {
			return e
		}
	}
}

// TestInstallationFeedWatch guards Watch of the installation's feed: its
// admin's alone (an operator on the installation and a tenant's admin are
// refused), it carries a key's creation with its id and audit entry, and a
// tenant's stream tells config_changed to its admin but not to its reader.
func TestInstallationFeedWatch(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	own := &v1.WatchRequest{Scope: installation(), InstallationFeed: true}
	for _, c := range []struct {
		name string
		as   caller
		req  *v1.WatchRequest
	}{
		{"an operator on the installation", f.instOperator, own},
		{"a tenant's admin", f.lab1Admin, &v1.WatchRequest{Scope: tenantScope("lab1"), InstallationFeed: true}},
	} {
		if o := watchOnce(f.as(c.as), c.req); o.code() != connect.CodePermissionDenied {
			t.Errorf("%s: got %v, want permission denied", c.name, o.err)
		}
	}

	s, cancel := openWatch(t, f.as(f.instAdmin), own)
	_, id := f.key(onInstallation(master.RoleReader))
	e := nextEvent(t, s)
	if e.GetType() != v1.EventType_EVENT_TYPE_KEY_CHANGED || e.GetTenant() != "" {
		t.Fatalf("the first event is %v, want a key_changed of the installation", e)
	}
	if k := e.GetKeyChanged(); k.GetKey() != id || k.GetChange() != v1.KeyChange_KEY_CHANGE_CREATED || k.GetAuditEntry() == "" {
		t.Errorf("the key's event is %v, want %s created with its audit entry", k, id)
	}
	cancel()

	types := []v1.EventType{v1.EventType_EVENT_TYPE_CONFIG_CHANGED}
	start, _ := f.statusHistory(t)
	f.setSetting(tenantScope("lab1"), settings.EventsRetention, "30d")
	admin, cancelAdmin := openWatch(t, f.as(f.lab1Admin), &v1.WatchRequest{Scope: tenantScope("lab1"), Cursor: start, Types: types})
	if c := nextEvent(t, admin).GetConfigChanged(); c.GetName() != settings.EventsRetention || c.GetAuditEntry() == "" {
		t.Errorf("the tenant's admin was told %v, want the setting changed with its audit entry", c)
	}
	cancelAdmin()
	// The reader's stream from the same place: a page with the change
	// follows its keep-alive at once when it is sent, so two quiet seconds
	// after the keep-alive say it was left out. The stream ends by this
	// deadline, the test's own: the client of this read does not check the
	// ErrorInfo of its end, which the server never sent.
	began := time.Now()
	ctx, cancelReader := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelReader()
	reader, err := f.asOwnDeadline(f.lab1Reader).monitor.Watch(ctx, &v1.WatchRequest{Scope: tenantScope("lab1"), Cursor: start, Types: types})
	if err != nil {
		t.Fatal(err)
	}
	for {
		m, err := reader.Receive()
		if err != nil {
			// The deadline travels to the server, which may end the stream
			// a moment before the client's own timer does: then the answer
			// is the server's "the stream ended" (unavailable). Either way
			// the stream ended because the deadline came; one that ended
			// well before it ended for another reason.
			if early := time.Since(began); early < 1500*time.Millisecond {
				t.Fatalf("the reader's stream ended after %v with %v, want it to last until its deadline", early, err)
			}
			if c := connect.CodeOf(err); c != connect.CodeDeadlineExceeded && c != connect.CodeUnavailable {
				t.Fatalf("the reader's stream ended with %v, want its own deadline", err)
			}
			break
		}
		if m.GetEvent() != nil {
			t.Fatalf("the tenant's reader was told %v: a change of configuration names the acting key and its audit entry", m.GetEvent())
		}
	}
}

// TestInstallationWebhooksThroughTheAPI guards the installation's webhooks:
// made by its admin (a tenant's admin is refused), read by its admin alone
// (a reader on the installation is refused), and the creation told in the
// installation's feed.
func TestInstallationWebhooksThroughTheAPI(t *testing.T) {
	t.Parallel()
	f := newWebhookFixture(t)
	url := "https://hooks.lab.example/admin"
	if o := createWebhook("", "platform", url)(f.as(f.lab1Admin)); o.code() != connect.CodePermissionDenied {
		t.Errorf("a tenant's admin made an installation webhook: %v", o.err)
	}
	if o := createWebhook("", "platform", url)(f.as(f.instAdmin)); o.err != nil {
		t.Fatalf("CreateWebhook of the installation: %v", o.err)
	}
	if o := call(f.as(f.instReader).webhooks.ListWebhooks, &v1.ListWebhooksRequest{}); o.code() != connect.CodePermissionDenied {
		t.Errorf("a reader on the installation listed its webhooks: %v", o.err)
	}
	o := call(f.as(f.instAdmin).webhooks.ListWebhooks, &v1.ListWebhooksRequest{})
	if o.err != nil || len(o.res.(*v1.ListWebhooksResponse).GetWebhooks()) != 1 {
		t.Fatalf("the installation's admin lists %v (%v), want platform", o.res, o.err)
	}
	feed := f.master.(tenant.InstallationFeed)
	page, err := feed.ReadEvents(context.Background(), "", []tenant.EventType{tenant.EventConfigChanged}, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range page.Events {
		c := ev.Payload.(*tenant.ConfigChanged)
		found = found || (c.Kind == tenant.ConfigWebhook && c.Name == "platform" && c.Change == tenant.ConfigCreated && c.Tenant == "")
	}
	if !found {
		t.Error("the installation's feed does not tell the webhook's creation")
	}
}
