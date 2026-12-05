// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestInstallationWebhookDelivers guards the installation's webhooks: the
// supervisor runs them beside the tenants', under the empty name, delivers
// the master's feed signed with a secret sealed for the installation, and a
// copied change names its tenant in the body.
func TestInstallationWebhookDelivers(t *testing.T) {
	f := newFixture(t)
	store, err := driver.OpenMaster(f.ctx, driver.SQLiteScheme+filepath.Join(t.TempDir(), "master.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	m, ok := store.(tenant.InstallationFeed)
	if !ok {
		t.Fatal("the master keeps no installation feed")
	}
	sec, err := secret.MakeWebhookSecret()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := place.SealWebhookSecret(f.keys, "", "platform", 1, sec)
	if err != nil {
		t.Fatal(err)
	}
	cursor, err := m.EventCursor(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	made := f.audit()
	made.Method, made.Object, made.KeyID, made.LocalUser = "/nopacs.v1.WebhookService/CreateWebhook", "platform", "", "501"
	if _, err := m.AddInstallationWebhook(f.ctx, tenant.NewWebhook{Name: "platform", URL: f.ep.srv.URL + "/hooks/platform",
		EventTypes: []tenant.EventType{tenant.EventConfigChanged}, Cursor: cursor, Sealed: sealed, Now: f.clock.Now()}, made, master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	a := f.audit()
	a.Method, a.Object = "/nopacs.v1.StorageService/CreateStorage", "disk"
	rec, _, err := tenant.ConfigEvent(a)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := tenant.DecodeEvent(rec.Type(), rec.Payload())
	c, err := tenant.RelayCopy("lab", tenant.Event{Cursor: "c1", Type: rec.Type(), Time: rec.Time(), Payload: p})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.RelayEvents(f.ctx, "lab", "c1", []tenant.EventAppend{c}); err != nil {
		t.Fatal(err)
	}
	cfg := f.config()
	cfg.InstallationFeed = m
	cfg.EventJSON = func(name string, e tenant.Event) ([]byte, error) {
		return json.Marshal(map[string]string{"cursor": e.Cursor, "type": string(e.Type), "tenant": name})
	}
	s := f.start(cfg)
	// The webhook's own creation, then the copy.
	f.waitFor(s, "the installation webhook's deliveries", func() bool {
		s.Poke(InstallationName)
		return len(f.ep.deliveries()) >= 2
	})
	got := f.ep.deliveries()
	type body struct {
		Type string `json:"type"`
		Data struct {
			Tenant string `json:"tenant"`
		} `json:"data"`
	}
	var bodies []body
	for _, d := range got[:2] {
		ts, _ := strconv.ParseInt(d.timestamp, 10, 64)
		if d.signature != secret.SignWebhook([]secret.WebhookSecret{sec}, d.id, ts, d.body) {
			t.Errorf("a delivery is not signed with the installation webhook's secret")
		}
		var b body
		if err := json.Unmarshal(d.body, &b); err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, b)
	}
	if bodies[0].Data.Tenant != "" || bodies[1].Data.Tenant != "lab" || bodies[1].Type != "nopacs.config_changed" {
		t.Errorf("the bodies are %+v, want the installation's own change, then lab's copy naming lab", bodies)
	}
}
