// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/driver/sqlite"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestKeyRequestToldToTheFeedWithoutItsText guards the notice of a key
// asked for by a person who holds none: a request made through the access
// check reaches the installation's feed once, as a key_changed event naming
// the request's id, its tenant, the role and that a masked key was asked,
// with its audit entry; the holder and the justification, a caller's own
// text, are nowhere in the event's bytes, since the feed reaches chat and
// ticket systems through webhooks.
func TestKeyRequestToldToTheFeedWithoutItsText(t *testing.T) {
	const (
		holder        = "Holder-Zephyrine-Quaxmoor"
		justification = "Justification-Pellucid-Wrenfold"
	)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "master.db")
	m, err := sqlite.OpenMaster(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var feed tenant.InstallationFeed = m
	setup := func() master.AuditEntry {
		return master.AuditEntry{ID: randid.ID(), Time: time.Now(), LocalUser: "0", Method: "Setup", Outcome: master.OutcomeDone}
	}
	lab := master.Tenant{ID: "t-lab", Name: "lab", Driver: "sqlite", SealedAddress: []byte{1}, State: master.StateReady, Created: time.Now()}
	if err := m.CreateTenant(ctx, lab, setup(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	if err := m.SetSetting(ctx, settings.KeyRequestTenants, "lab", setup(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	n := newKeyNotices(slog.New(slog.DiscardHandler), m)
	a, err := access.New(access.Config{Store: m, Keys: testkit.InstallationKeys(t), Clock: time.Now, NewID: randid.ID,
		AuditInterval: 5 * time.Millisecond, Events: n.Events(), Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	made, err := secret.MakeAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	facts := access.Request{Method: "/nopacs.v1.AccessService/RequestKey", RemoteAddress: "192.0.2.7:51000", RequestID: "req-ask"}
	got, err := a.RequestKey(access.KeylessCall(ctx, access.APIKey(""), facts), facts, access.KeyAsk{Tenant: "lab", Role: master.RoleReader,
		Masked: true, Holder: holder, Justification: justification, Hash: made.Hash[:]})
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if err := n.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	events := feedEvents(t, feed)
	var told []tenant.Event
	for _, e := range events {
		if k, ok := e.Payload.(*tenant.KeyChanged); ok && k.Change == tenant.KeyRequested {
			told = append(told, e)
		}
	}
	if len(told) != 1 {
		t.Fatalf("the feed holds %d key requests among %d events, want the request once", len(told), len(events))
	}
	k := told[0].Payload.(*tenant.KeyChanged)
	if k.Key != got.ID || k.Tenant != "lab" || k.Role != master.RoleReader || !k.Masked || k.AuditEntry == "" || k.Actor != "" {
		t.Errorf("the request's notice is %+v, want id %s on lab, reader, masked, with its audit entry", k, got.ID)
	}
	// The rows as stored, read past the driver: a field the decoder does
	// not know would be dropped by a read through the feed.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(ctx, `SELECT type, payload, COALESCE(key, '') FROM events`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	stored := 0
	for rows.Next() {
		var typ, payload, key string
		if err := rows.Scan(&typ, &payload, &key); err != nil {
			t.Fatal(err)
		}
		stored++
		for _, text := range []string{holder, justification} {
			if bytes.Contains([]byte(typ+payload+key), []byte(text)) {
				t.Errorf("the feed's %s event holds a request's text %q: %s", typ, text, payload)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if stored != len(events) {
		t.Fatalf("%d rows stored, %d events read: the check of the stored bytes missed some", stored, len(events))
	}
}
