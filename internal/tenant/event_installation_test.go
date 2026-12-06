// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// TestConfigEventNamesFieldsNotValues guards that a change of configuration
// tells the paths of its update_mask, sorted and each once, a cut path left
// out, and never a detail's value.
func TestConfigEventNamesFieldsNotValues(t *testing.T) {
	a := master.AuditEntry{ID: "e1", Time: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), KeyID: "k1",
		Method: "/nopacs.v1.SenderService/UpdateSender", Object: "pacs", Outcome: master.OutcomeDone,
		Details: map[string]string{"update_mask": "tls.cert_file,port,port,Bad Path", "credential": "hunter2"}}
	e, ok, err := ConfigEvent(a)
	if err != nil || !ok {
		t.Fatalf("ConfigEvent: %v, %v", ok, err)
	}
	if strings.Contains(e.Payload(), "hunter2") {
		t.Fatalf("the event %s carries a detail's value", e.Payload())
	}
	p, _ := DecodeEvent(e.Type(), e.Payload())
	c := p.(*ConfigChanged)
	if c.Kind != ConfigSender || c.Change != ConfigUpdated || strings.Join(c.Fields, ",") != "port,tls.cert_file" || c.Actor != "k1" || c.AuditEntry != "e1" {
		t.Errorf("the event is %+v, want the sender updated in port and tls.cert_file by k1, entry e1", c)
	}
	a.Method = "/nopacs.v1.JobService/CreateJob"
	if _, ok, _ := ConfigEvent(a); ok {
		t.Error("a job's creation was told as a change of configuration")
	}
}

// TestInstallationEventsValidated guards the payloads' rules: an
// installation's event names ids and its audit entry, and the feed takes
// from the server only a key expiring, expired, blocked or asked for, a
// request naming its tenant and role and nothing but a request naming them.
func TestInstallationEventsValidated(t *testing.T) {
	at := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	for _, p := range []EventPayload{
		&KeyChanged{Key: "k1", Change: KeyCreated},                                                           // no audit entry
		&KeyChanged{Key: "k1", Change: KeyRotated, AuditEntry: "e1"},                                         // no successor
		&KeyChanged{Key: "k1", Change: "lost", AuditEntry: "e1"},                                             // no such change
		&KeyChanged{Key: "k1", Change: KeyRequested, Role: master.RoleReader, AuditEntry: "e1"},              // no tenant
		&KeyChanged{Key: "k1", Change: KeyRequested, Tenant: "lab", AuditEntry: "e1"},                        // no role
		&KeyChanged{Key: "k1", Change: KeyCreated, Tenant: "lab", Role: master.RoleReader, AuditEntry: "e1"}, // not a request
		&GrantChanged{Key: "k1", Change: GrantSet, AuditEntry: "e1"},                                         // no role
		&LifecycleChanged{TenantID: "t1", Tenant: "lab", Change: TenantRemoved, State: master.StateReady, AuditEntry: "e1"},
		&ConfigChanged{Kind: ConfigStorage, Change: ConfigCreated, Fields: []string{"a b"}, AuditEntry: "e1"},
	} {
		if _, err := NewEvent(p, at); err == nil {
			t.Errorf("NewEvent accepted %+v", p)
		}
	}
	notice, err := KeyNoticeEvent("k1", KeyExpired, at, "", at)
	if err != nil {
		t.Fatalf("KeyNoticeEvent: %v", err)
	}
	if err := ValidateInstallationAppends([]EventAppend{{Key: "n1", Event: notice}}); err != nil {
		t.Errorf("an expired key's notice was refused: %v", err)
	}
	asked, err := KeyRequestEvent("k2", "lab", master.RoleReader, true, "e2", at)
	if err != nil {
		t.Fatalf("KeyRequestEvent: %v", err)
	}
	if err := ValidateInstallationAppends([]EventAppend{{Key: "n3", Event: asked}}); err != nil {
		t.Errorf("a key request's notice was refused: %v", err)
	}
	if _, err := KeyNoticeEvent("k2", KeyRequested, time.Time{}, "", at); err == nil {
		t.Error("KeyNoticeEvent made a request's notice with no tenant or role")
	}
	created, _ := KeyEvent(master.AuditEntry{ID: "e1", Time: at}, "k1", KeyCreated, "", time.Time{})
	if err := ValidateInstallationAppends([]EventAppend{{Key: "n2", Event: created}}); err == nil {
		t.Error("the server could append a key's creation, which only the master's change writes")
	}
	if ValidateEventAppends([]EventAppend{{Key: "n1", Event: notice}}) == nil {
		t.Error("a tenant's feed took a key's notice")
	}
	first, again := RelayKey("lab", "c1"), RelayKey("lab", "c1")
	if first != again || first == RelayKey("lab2", "c1") {
		t.Error("a copy's key is not the same for the same event and apart for another")
	}
}
