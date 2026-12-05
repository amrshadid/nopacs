// SPDX-License-Identifier: Apache-2.0

package mastertest

import (
	"errors"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// feed returns the store's installation feed, or fails the test: every
// driver's master keeps one.
func (e *env) feed() tenant.InstallationFeed {
	e.Helper()
	f, ok := e.s.(tenant.InstallationFeed)
	if !ok {
		e.Fatalf("the master store %T keeps no installation feed", e.s)
	}
	return f
}

// readAll reads every event of the installation's feed after cursor.
func (e *env) readAll(cursor string) []tenant.Event {
	e.Helper()
	var out []tenant.Event
	for {
		page, err := e.feed().ReadEvents(e.ctx, cursor, nil, tenant.MaxEventPage)
		e.ok("ReadEvents", err)
		out = append(out, page.Events...)
		if len(page.Events) < tenant.MaxEventPage {
			return out
		}
		cursor = page.Cursor
	}
}

// wantEvent is one event a change must have written: its type, the id it is
// about, its change, and the audit entry that records it.
type wantEvent struct {
	typ    tenant.EventType
	id     string
	change string
	entry  string
}

// describe returns what an event says, as a wantEvent.
func describe(ev tenant.Event) wantEvent {
	switch p := ev.Payload.(type) {
	case *tenant.KeyChanged:
		return wantEvent{ev.Type, p.Key, string(p.Change), p.AuditEntry}
	case *tenant.GrantChanged:
		return wantEvent{ev.Type, p.Key, string(p.Change), p.AuditEntry}
	case *tenant.LifecycleChanged:
		return wantEvent{ev.Type, p.TenantID, string(p.Change), p.AuditEntry}
	case *tenant.ConfigChanged:
		return wantEvent{ev.Type, p.Name, string(p.Change), p.AuditEntry}
	}
	return wantEvent{typ: ev.Type}
}

// testInstallationEvents guards that every change of the master writes one
// event of the installation's feed with its audit entry, in commit order,
// naming the ids, the acting key and the entry, never a key's hash or
// holder; that a change that changes nothing writes none; and that a
// refused change writes neither its entry nor its event.
func testInstallationEvents(e *env) {
	start, err := e.feed().EventCursor(e.ctx)
	e.ok("EventCursor", err)
	var want []wantEvent
	step := func(w wantEvent) { want = append(want, w) }

	a := e.audit()
	tn := e.tenant("feed")
	e.ok("CreateTenant", e.s.CreateTenant(e.ctx, tn, a, master.LocalOperator()))
	step(wantEvent{tenant.EventTenantChanged, tn.ID, string(tenant.TenantCreated), a.ID})

	admin, by := e.adminKey()
	k := e.key()
	a = e.audit()
	a.KeyID = admin.ID
	a.LocalUser = ""
	e.ok("CreateKey", e.s.CreateKey(e.ctx, k, a, by))
	createKey := a.ID

	a = e.audit()
	e.ok("SetKeyRules", e.s.SetKeyRules(e.ctx, k.ID, master.KeyRules{}, a, master.LocalOperator()))
	rules := a.ID
	a = e.audit()
	e.ok("ExtendKey", e.s.ExtendKey(e.ctx, k.ID, k.Expires.Add(time.Hour), k.Expires, a, master.LocalOperator()))
	extend := a.ID
	a = e.audit()
	g := master.Grant{KeyID: k.ID, Scope: master.TenantScope(tn.ID), Role: master.RoleReader}
	a.TenantName = tn.Name
	_, err = e.s.SetGrant(e.ctx, g, a, master.LocalOperator())
	e.ok("SetGrant", err)
	grant := a.ID
	_, err = e.s.SetGrant(e.ctx, g, e.audit(), master.LocalOperator())
	e.ok("SetGrant, the same role", err)
	a = e.audit()
	_, err = e.s.UnsetGrant(e.ctx, k.ID, g.Scope, a, master.LocalOperator())
	e.ok("UnsetGrant", err)
	ungrant := a.ID
	_, err = e.s.UnsetGrant(e.ctx, k.ID, g.Scope, e.audit(), master.LocalOperator())
	e.ok("UnsetGrant, none there", err)
	a = e.audit()
	e.ok("SetSetting", e.s.SetSetting(e.ctx, "events.retention", "30d", a, master.LocalOperator()))
	set := a.ID
	a = e.audit()
	_, err = e.s.UnsetSetting(e.ctx, "events.retention", a, master.LocalOperator())
	e.ok("UnsetSetting", err)
	unset := a.ID
	_, err = e.s.UnsetSetting(e.ctx, "events.retention", e.audit(), master.LocalOperator())
	e.ok("UnsetSetting, none there", err)
	a = e.audit()
	succ := e.key()
	_, err = e.s.RotateKey(e.ctx, k.ID, succ, T0.Add(time.Hour), a, master.LocalOperator())
	e.ok("RotateKey", err)
	rotate := a.ID
	a = e.audit()
	_, err = e.s.RevokeKey(e.ctx, succ.ID, T0.Add(time.Hour), a, master.LocalOperator())
	e.ok("RevokeKey", err)
	revoke := a.ID
	_, err = e.s.RevokeKey(e.ctx, succ.ID, T0.Add(2*time.Hour), e.audit(), master.LocalOperator())
	e.ok("RevokeKey, revoked", err)
	a = e.audit()
	e.ok("SetTenantState", e.s.SetTenantState(e.ctx, tn.ID, master.StateUnreachable, "", a, master.LocalOperator()))
	state := a.ID
	a = e.audit()
	e.ok("DeleteTenant", e.s.DeleteTenant(e.ctx, tn.ID, a, master.LocalOperator()))
	remove := a.ID

	// A refused change writes nothing.
	refused := e.audit()
	gone := master.ActingKey("nosuchkey", master.Installation, master.RoleAdmin, at(T0))
	if err := e.s.CreateKey(e.ctx, e.key(), refused, gone); err == nil {
		e.Fatal("CreateKey by a key that does not exist was allowed")
	}

	got := e.readAll(start)
	// The admin key and its grant come first: adminKey made them.
	if len(got) < 3 {
		e.Fatalf("the feed holds %d events after the changes, want more", len(got))
	}
	var events []tenant.Event
	for _, ev := range got {
		if d := describe(ev); d.id == admin.ID {
			continue
		}
		events = append(events, ev)
	}
	step(wantEvent{tenant.EventKeyChanged, k.ID, string(tenant.KeyCreated), createKey})
	step(wantEvent{tenant.EventKeyChanged, k.ID, string(tenant.KeyRulesChanged), rules})
	step(wantEvent{tenant.EventKeyChanged, k.ID, string(tenant.KeyExtended), extend})
	step(wantEvent{tenant.EventGrantChanged, k.ID, string(tenant.GrantSet), grant})
	step(wantEvent{tenant.EventGrantChanged, k.ID, string(tenant.GrantRemoved), ungrant})
	step(wantEvent{tenant.EventConfigChanged, "events.retention", string(tenant.ConfigUpdated), set})
	step(wantEvent{tenant.EventConfigChanged, "events.retention", string(tenant.ConfigRemoved), unset})
	step(wantEvent{tenant.EventKeyChanged, k.ID, string(tenant.KeyRotated), rotate})
	step(wantEvent{tenant.EventKeyChanged, succ.ID, string(tenant.KeyRevoked), revoke})
	step(wantEvent{tenant.EventTenantChanged, tn.ID, string(tenant.TenantStateChanged), state})
	step(wantEvent{tenant.EventTenantChanged, tn.ID, string(tenant.TenantRemoved), remove})
	if len(events) != len(want) {
		for _, ev := range events {
			e.Logf("event %s %+v", ev.Type, describe(ev))
		}
		e.Fatalf("the feed holds %d events of the changes, want %d: one per change, none for a change that changed nothing", len(events), len(want))
	}
	for i, ev := range events {
		if d := describe(ev); d != want[i] {
			e.Errorf("event %d is %+v, want %+v", i, d, want[i])
		}
		if !SameTime(ev.Time, T0) {
			e.Errorf("event %d's time is %v, want its entry's %v", i, ev.Time, T0)
		}
	}
	created := events[1].Payload.(*tenant.KeyChanged)
	if created.Actor != admin.ID {
		e.Errorf("the key's creation names the acting key %q, want %q", created.Actor, admin.ID)
	}
	if rot := events[8].Payload.(*tenant.KeyChanged); rot.Successor != succ.ID || rot.Until.IsZero() {
		e.Errorf("the rotation names successor %q until %v, want %q and the rotated key's end", rot.Successor, rot.Until, succ.ID)
	}
	if g := events[4].Payload.(*tenant.GrantChanged); g.TenantID != tn.ID || g.Tenant != tn.Name || g.Role != master.RoleReader {
		e.Errorf("the grant's event is %+v, want the tenant's id and name and the role", g)
	}
	for _, ev := range got {
		stored, err := tenant.NewEvent(ev.Payload, ev.Time)
		e.ok("NewEvent of an event read back", err)
		for _, secret := range []string{string(k.Hash), k.Holder, string(succ.Hash)} {
			if strings.Contains(stored.Payload(), secret) {
				e.Errorf("an event of type %s holds a key's hash or holder", ev.Type)
			}
		}
	}
	if e.auditIDs()[refused.ID] {
		e.Error("a refused change wrote its audit entry")
	}
}

// testInstallationRotatedGrants guards that a rotation tells the grants it
// copied to its successor, one grant_changed each, after the rotation's own
// event, so a platform caching grants learns the new key's.
func testInstallationRotatedGrants(e *env) {
	tn := e.mustTenant("rotated")
	k := e.mustKey()
	e.mustGrant(k.ID, master.TenantScope(tn.ID), master.RoleOperator)
	e.mustGrant(k.ID, master.Installation, master.RoleReader)
	start, err := e.feed().EventCursor(e.ctx)
	e.ok("EventCursor", err)
	succ := e.key()
	a := e.audit()
	_, err = e.s.RotateKey(e.ctx, k.ID, succ, T0.Add(time.Hour), a, master.LocalOperator())
	e.ok("RotateKey", err)
	got := e.readAll(start)
	want := []wantEvent{
		{tenant.EventKeyChanged, k.ID, string(tenant.KeyRotated), a.ID},
		{tenant.EventGrantChanged, succ.ID, string(tenant.GrantSet), a.ID},
		{tenant.EventGrantChanged, succ.ID, string(tenant.GrantSet), a.ID},
	}
	if len(got) != len(want) {
		e.Fatalf("the rotation wrote %d events, want %d: its own and one per grant copied", len(got), len(want))
	}
	roles := map[string]master.Role{}
	for i, ev := range got {
		if d := describe(ev); d != want[i] {
			e.Errorf("event %d is %+v, want %+v", i, d, want[i])
		}
		if g, ok := ev.Payload.(*tenant.GrantChanged); ok {
			roles[g.TenantID] = g.Role
		}
	}
	if roles[tn.ID] != master.RoleOperator || roles[""] != master.RoleReader {
		e.Errorf("the successor's grants told are %v, want operator on %s and reader on the installation", roles, tn.ID)
	}
}

// testInstallationRemovedTenantGrants guards that a tenant's removal tells
// each grant it removed with it, one grant_changed removed each, by key id,
// with the role it had and the tenant's id and name, before the tenant's
// own removal and under the same audit entry; a grant on the installation
// or on another tenant is not told.
func testInstallationRemovedTenantGrants(e *env) {
	tn := e.mustTenant("removed")
	other := e.mustTenant("kept")
	a1, a2 := e.mustKey(), e.mustKey()
	if a2.ID < a1.ID {
		a1, a2 = a2, a1
	}
	e.mustGrant(a2.ID, master.TenantScope(tn.ID), master.RoleOperator)
	e.mustGrant(a1.ID, master.TenantScope(tn.ID), master.RoleReader)
	e.mustGrant(a1.ID, master.Installation, master.RoleReader)
	e.mustGrant(a1.ID, master.TenantScope(other.ID), master.RoleReader)
	start, err := e.feed().EventCursor(e.ctx)
	e.ok("EventCursor", err)
	a := e.audit()
	e.ok("DeleteTenant", e.s.DeleteTenant(e.ctx, tn.ID, a, master.LocalOperator()))
	got := e.readAll(start)
	want := []wantEvent{
		{tenant.EventGrantChanged, a1.ID, string(tenant.GrantRemoved), a.ID},
		{tenant.EventGrantChanged, a2.ID, string(tenant.GrantRemoved), a.ID},
		{tenant.EventTenantChanged, tn.ID, string(tenant.TenantRemoved), a.ID},
	}
	if len(got) != len(want) {
		for _, ev := range got {
			e.Logf("event %s %+v", ev.Type, describe(ev))
		}
		e.Fatalf("the removal wrote %d events, want %d: one per grant on the tenant and its own", len(got), len(want))
	}
	for i, ev := range got {
		if d := describe(ev); d != want[i] {
			e.Errorf("event %d is %+v, want %+v", i, d, want[i])
		}
	}
	for i, role := range []master.Role{master.RoleReader, master.RoleOperator} {
		g := got[i].Payload.(*tenant.GrantChanged)
		if g.TenantID != tn.ID || g.Tenant != tn.Name || g.PreviousRole != role || g.Role != "" {
			e.Errorf("grant event %d is %+v, want the tenant %s (%s), previous role %s and no role", i, g, tn.ID, tn.Name, role)
		}
	}
}

// testInstallationExpired guards that keys expired are told once each: the
// mark moves with the notices in one transaction, and a mark earlier than
// the one held is refused.
func testInstallationExpired(e *env) {
	through, err := e.feed().ExpiredThrough(e.ctx)
	e.ok("ExpiredThrough", err)
	if !through.IsZero() {
		e.Errorf("a new master tells keys expired through %v, want none yet", through)
	}
	k := e.mustKey()
	n, err := tenant.KeyNoticeEvent(k.ID, tenant.KeyExpired, k.Expires, "", k.Expires)
	e.ok("KeyNoticeEvent", err)
	start, err := e.feed().EventCursor(e.ctx)
	e.ok("EventCursor", err)
	at := k.Expires.Add(time.Minute)
	e.ok("TellExpired", e.feed().TellExpired(e.ctx, at, []tenant.EventAppend{{Key: "expired-" + k.ID, Event: n}}))
	through, err = e.feed().ExpiredThrough(e.ctx)
	e.ok("ExpiredThrough", err)
	if !SameTime(through, at) {
		e.Errorf("keys expired are told through %v, want %v", through, at)
	}
	if got := e.readAll(start); len(got) != 1 || describe(got[0]).change != string(tenant.KeyExpired) {
		e.Errorf("TellExpired wrote %d events, want the one expiry", len(got))
	}
	err = e.feed().TellExpired(e.ctx, at.Add(-time.Hour), nil)
	e.wantKind("TellExpired before the mark", err, fault.Precondition)
}

// testInstallationAppends guards that the installation's feed takes from the
// server only a key expiring, expired or blocked, once per key, and refuses
// any other event.
func testInstallationAppends(e *env) {
	start, err := e.feed().EventCursor(e.ctx)
	e.ok("EventCursor", err)
	k := e.mustKey()
	notice, err := tenant.KeyNoticeEvent(k.ID, tenant.KeyExpiring, k.Expires, "", T0)
	e.ok("KeyNoticeEvent", err)
	app := []tenant.EventAppend{{Key: "expiring-" + k.ID, Event: notice}}
	n, err := e.feed().AppendEvents(e.ctx, app)
	e.ok("AppendEvents", err)
	if n != 1 {
		e.Errorf("AppendEvents added %d, want 1", n)
	}
	n, err = e.feed().AppendEvents(e.ctx, app)
	e.ok("AppendEvents again", err)
	if n != 0 {
		e.Errorf("AppendEvents again added %d, want 0: a key is kept once", n)
	}
	created, err := tenant.KeyEvent(e.audit(), k.ID, tenant.KeyCreated, "", time.Time{})
	e.ok("KeyEvent", err)
	_, err = e.feed().AppendEvents(e.ctx, []tenant.EventAppend{{Key: "created-" + k.ID, Event: created}})
	e.wantKind("AppendEvents of a change the master writes", err, fault.Invalid)
	got := e.readAll(start)
	var notices int
	for _, ev := range got {
		if p, ok := ev.Payload.(*tenant.KeyChanged); ok && p.Change == tenant.KeyExpiring {
			notices++
			if p.Key != k.ID || !SameTime(p.Until, k.Expires) {
				e.Errorf("the notice is %+v, want key %s until %v", p, k.ID, k.Expires)
			}
		}
	}
	if notices != 1 {
		e.Errorf("the feed holds %d expiring notices, want 1", notices)
	}
}

// testInstallationRelay guards the copy of a tenant's configuration
// changes: copies are written once by key with where the copy stands, in one
// transaction, and the place goes with the tenant.
func testInstallationRelay(e *env) {
	tn := e.mustTenant("relayed")
	start, err := e.feed().EventCursor(e.ctx)
	e.ok("EventCursor", err)
	a := e.audit()
	a.Method = "/nopacs.v1.StorageService/CreateStorage"
	a.Object = "disk"
	rec, ok, err := tenant.ConfigEvent(a)
	e.ok("ConfigEvent", err)
	if !ok {
		e.Fatal("ConfigEvent wrote no event for a storage added")
	}
	p, _ := tenant.DecodeEvent(rec.Type(), rec.Payload())
	copied, err := tenant.RelayCopy(tn.Name, tenant.Event{Cursor: "c1", Type: rec.Type(), Time: rec.Time(), Payload: p})
	e.ok("RelayCopy", err)
	n, err := e.feed().RelayEvents(e.ctx, tn.Name, "c1", []tenant.EventAppend{copied})
	e.ok("RelayEvents", err)
	if n != 1 {
		e.Errorf("RelayEvents added %d, want 1", n)
	}
	n, err = e.feed().RelayEvents(e.ctx, tn.Name, "c1", []tenant.EventAppend{copied})
	e.ok("RelayEvents again", err)
	if n != 0 {
		e.Errorf("RelayEvents again added %d, want 0", n)
	}
	places, err := e.feed().RelayCursors(e.ctx)
	e.ok("RelayCursors", err)
	if places[tn.Name] != "c1" {
		e.Errorf("the copy of %s stands at %q, want c1", tn.Name, places[tn.Name])
	}
	got := e.readAll(start)
	if len(got) != 1 {
		e.Fatalf("the feed holds %d copies, want 1", len(got))
	}
	if c, ok := got[0].Payload.(*tenant.ConfigChanged); !ok || c.Tenant != tn.Name || c.Kind != tenant.ConfigStorage || c.Name != "disk" {
		e.Errorf("the copy is %+v, want the storage added in %s", got[0].Payload, tn.Name)
	}
	_, err = e.feed().RelayEvents(e.ctx, "other", "c2", []tenant.EventAppend{copied})
	e.wantKind("RelayEvents of another tenant's copy", err, fault.Invalid)
	e.ok("DeleteTenant", e.s.DeleteTenant(e.ctx, tn.ID, e.audit(), master.LocalOperator()))
	places, err = e.feed().RelayCursors(e.ctx)
	e.ok("RelayCursors", err)
	if _, kept := places[tn.Name]; kept {
		e.Error("a removed tenant's copy still has a place")
	}
}

// testInstallationSuspended guards that a restore's suspension begins a new
// history of the installation's feed, whose first events are the keys
// suspended, and refuses a cursor of the old one.
func testInstallationSuspended(e *env) {
	sus, ok := e.s.(master.KeySuspension)
	if !ok {
		e.Skip("the store suspends no keys")
	}
	k := e.mustKey()
	old, err := e.feed().EventCursor(e.ctx)
	e.ok("EventCursor", err)
	n, err := sus.SuspendKeys(e.ctx, T0.Add(time.Hour), e.audit())
	e.ok("SuspendKeys", err)
	_, err = e.feed().ReadEvents(e.ctx, old, nil, 10)
	if !errors.Is(err, tenant.ErrHistoryChanged) {
		e.Errorf("a cursor of the feed before the restore read %v, want its history changed", err)
	}
	got := e.readAll("")
	if int64(len(got)) != n {
		e.Fatalf("the new history holds %d events, want one per key suspended (%d)", len(got), n)
	}
	found := false
	for _, ev := range got {
		p, ok := ev.Payload.(*tenant.KeyChanged)
		if !ok || p.Change != tenant.KeySuspended {
			e.Errorf("the new history holds %s, want keys suspended", ev.Type)
			continue
		}
		found = found || p.Key == k.ID
	}
	if !found {
		e.Errorf("no event says the key %s was suspended", k.ID)
	}
	// A suspended key may not act, though its request was let in before the
	// suspension (a stream opened earlier, a change between its check and
	// its commit): refused as a key no good, both by the check alone and
	// inside a change, which writes nothing; the local operator still acts.
	_, by := e.adminKey()
	victim := e.mustKey()
	_, err = sus.SuspendKeys(e.ctx, T0.Add(2*time.Hour), e.audit())
	e.ok("SuspendKeys", err)
	refusedSuspended := func(what string, err error) {
		e.Helper()
		e.wantKind(what, err, fault.Unauthenticated)
		if r, ok := master.RefusalOf(err); !ok || r.Reason != master.RefusedSuspended {
			e.Errorf("%s: %v, want a refusal for %q", what, err, master.RefusedSuspended)
		}
	}
	refusedSuspended("CheckActor of a suspended key", e.s.CheckActor(e.ctx, by))
	_, err = e.s.RevokeKey(e.ctx, victim.ID, T0, e.audit(), by)
	refusedSuspended("RevokeKey by a suspended key", err)
	if got, err := e.s.Key(e.ctx, victim.ID); err != nil || !got.Revoked.IsZero() {
		e.Errorf("a change refused to a suspended key revoked %s (%v, %v)", victim.ID, got.Revoked, err)
	}
	e.ok("CheckActor of the local operator", e.s.CheckActor(e.ctx, master.LocalOperator()))
}

// testInstallationWebhooks guards that the master keeps the installation's
// webhooks as a tenant keeps its own: made at the feed's place, read back,
// and moved by a delivery's conditional write, with its change in the feed.
func testInstallationWebhooks(e *env) {
	f := e.feed()
	a := e.audit()
	a.Method = "/nopacs.v1.WebhookService/CreateWebhook"
	a.Object = "platform"
	// A caller that may no longer act is refused inside the change, with
	// nothing written: no webhook, no entry, no event.
	k, by := e.adminKey()
	_, err := e.s.RevokeKey(e.ctx, k.ID, T0, e.audit(), master.LocalOperator())
	e.ok("RevokeKey", err)
	cursor, err := f.EventCursor(e.ctx)
	e.ok("EventCursor", err)
	refused := e.audit()
	_, err = f.AddInstallationWebhook(e.ctx, tenant.NewWebhook{Name: "platform", URL: "https://example.org/hook", Cursor: cursor,
		Sealed: []byte("sealed"), Now: T0}, refused, by)
	e.wantKind("AddInstallationWebhook by a revoked key", err, fault.Unauthenticated)
	if _, err := f.Webhook(e.ctx, "platform"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("a refused change made the webhook (%v)", err)
	}
	if e.auditIDs()[refused.ID] {
		e.Error("a refused change of a webhook wrote its audit entry")
	}
	w, err := f.AddInstallationWebhook(e.ctx, tenant.NewWebhook{Name: "platform", URL: "https://example.org/hook", Cursor: cursor,
		Sealed: []byte("sealed"), Now: T0}, a, master.LocalOperator())
	e.ok("AddInstallationWebhook", err)
	if w.Cursor != cursor || w.State != tenant.WebhookActive {
		e.Errorf("the webhook is at %q in state %s, want %q active", w.Cursor, w.State, cursor)
	}
	page, err := f.ReadEvents(e.ctx, cursor, nil, 10)
	e.ok("ReadEvents", err)
	if len(page.Events) != 1 || describe(page.Events[0]) != (wantEvent{tenant.EventConfigChanged, "platform", string(tenant.ConfigCreated), a.ID}) {
		e.Fatalf("the webhook's creation wrote %d events (%+v), want its config_changed", len(page.Events), page.Events)
	}
	got, err := f.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "platform", From: cursor, Outcome: tenant.WebhookDelivered,
		To: page.Events[0].Cursor, Code: 204, Phrase: "delivered", Now: T0, Attempted: true, Event: page.Events[0].Cursor})
	e.ok("RecordWebhookDelivery", err)
	if got.Cursor != page.Events[0].Cursor {
		e.Errorf("the webhook's place is %q after the delivery, want %q", got.Cursor, page.Events[0].Cursor)
	}
	_, err = f.RecordWebhookDelivery(e.ctx, tenant.WebhookDelivery{Name: "platform", From: cursor, Outcome: tenant.WebhookDelivered,
		To: page.Events[0].Cursor, Code: 204, Phrase: "delivered", Now: T0})
	if !errors.Is(err, tenant.ErrWebhookMoved) {
		e.Errorf("a delivery from a place the webhook left answered %v, want its place moved", err)
	}
	list, _, err := f.ListWebhooks(e.ctx, master.Page{Limit: 10})
	e.ok("ListWebhooks", err)
	if len(list) != 1 || list[0].Name != "platform" {
		e.Errorf("the installation lists %d webhooks, want platform", len(list))
	}
}
