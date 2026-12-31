// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/events"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// eventTenant is the tenant an event of the feed named name is told of: a
// tenant's own name; in the installation's feed (named
// events.InstallationFeed by a stream, empty by a webhook), the tenant a
// copied change of configuration was made in, the tenant a key is asked on,
// and none for a change of the installation itself.
func eventTenant(name string, e tenant.Event) string {
	if name != events.InstallationFeed && name != "" {
		return name
	}
	switch p := e.Payload.(type) {
	case *tenant.ConfigChanged:
		return p.Tenant
	case *tenant.KeyChanged:
		return p.Tenant
	}
	return ""
}

// seesConfigChanges reports whether d's caller is told of changes of
// configuration (config_changed) on a stream of scope: an admin of the
// tenant it names, or of the installation. A change names the acting key
// and its audit entry, which only an admin may read (AuditService), so a
// reader's or an operator's stream leaves them out, its cursor moving past
// them as past any event its filter leaves out.
func seesConfigChanges(d access.Decision, scope access.Scope) bool {
	p := d.Principal()
	if p.Role(master.Installation).Includes(master.RoleAdmin) {
		return true
	}
	if scope.IsInstallation() {
		return false
	}
	ref, ok := d.Tenant()
	return ok && p.Role(master.TenantScope(ref.ID)).Includes(master.RoleAdmin)
}

// withholdConfig returns send, leaving out the config_changed events when
// the caller may not see them (seesConfigChanges).
func withholdConfig(see bool, send events.Send) events.Send {
	if see {
		return send
	}
	return func(ctx context.Context, m events.Message) error {
		if m.Event != nil && m.Event.Type == tenant.EventConfigChanged {
			return nil
		}
		return send(ctx, m)
	}
}

// copyLastChanges copies the changes of configuration of the tenant named
// name that the server's copy has not taken yet into the installation's
// feed (events.CopyConfigChanges), before the tenant is removed and its
// feed with it. A tenant whose feed cannot be read, or a feed that cannot
// be written, does not hold the removal back: the server's log names the
// tenant whose last changes may be missing, and the removal's own event is
// told all the same.
func (c *core) copyLastChanges(ctx context.Context, name string) {
	inst, err := c.installationFeed()
	if err != nil {
		return
	}
	st, err := c.reg.DataReader(name)
	if err != nil {
		return
	}
	feed, ok := st.(tenant.Events)
	if !ok {
		return
	}
	if _, err := events.CopyConfigChanges(ctx, inst, name, feed); err != nil {
		c.log.Warn("events: the tenant's last changes of configuration could not all be copied before its removal",
			"tenant", name, "reason", fault.Message(err))
	}
}

// installationEventMessage sets the payload of an event of the
// installation's feed, or of a tenant's config_changed, on m.
func installationEventMessage(m *v1.Event, p tenant.EventPayload) {
	switch p := p.(type) {
	case *tenant.KeyChanged:
		m.Payload = &v1.Event_KeyChanged{KeyChanged: &v1.KeyChanged{Key: p.Key,
			Change:    v1.KeyChange(word("KEY_CHANGE_", string(p.Change), v1.KeyChange_value)),
			Successor: p.Successor, Until: timestamp(p.Until), ActorKey: p.Actor, AuditEntry: p.AuditEntry,
			Tenant: p.Tenant, Role: v1.Role(word("ROLE_", string(p.Role), v1.Role_value)), Masked: p.Masked}}
	case *tenant.GrantChanged:
		m.Payload = &v1.Event_GrantChanged{GrantChanged: &v1.GrantChanged{Key: p.Key, Tenant: p.Tenant, TenantId: p.TenantID,
			Change:       v1.GrantChange(word("GRANT_CHANGE_", string(p.Change), v1.GrantChange_value)),
			Role:         v1.Role(word("ROLE_", string(p.Role), v1.Role_value)),
			PreviousRole: v1.Role(word("ROLE_", string(p.PreviousRole), v1.Role_value)),
			ActorKey:     p.Actor, AuditEntry: p.AuditEntry}}
	case *tenant.LifecycleChanged:
		m.Payload = &v1.Event_TenantChanged{TenantChanged: &v1.TenantChanged{Tenant: p.Tenant, TenantId: p.TenantID,
			Change:        v1.TenantChange(word("TENANT_CHANGE_", string(p.Change), v1.TenantChange_value)),
			State:         v1.TenantState(word("TENANT_STATE_", string(p.State), v1.TenantState_value)),
			PreviousState: v1.TenantState(word("TENANT_STATE_", string(p.PreviousState), v1.TenantState_value)),
			ActorKey:      p.Actor, AuditEntry: p.AuditEntry}}
	case *tenant.ConfigChanged:
		m.Payload = &v1.Event_ConfigChanged{ConfigChanged: &v1.ConfigChanged{
			Kind:   v1.ConfigKind(word("CONFIG_KIND_", string(p.Kind), v1.ConfigKind_value)),
			Name:   p.Name,
			Change: v1.ConfigChange(word("CONFIG_CHANGE_", string(p.Change), v1.ConfigChange_value)),
			Fields: p.Fields, ActorKey: p.Actor, AuditEntry: p.AuditEntry}}
	case *tenant.BackupEnded:
		m.Payload = &v1.Event_BackupEnded{BackupEnded: &v1.BackupEnded{Run: p.Run, State: backupRunState(p.State),
			StartTime: timestamp(p.Started), EndTime: timestamp(p.Ended), SizeBytes: p.Size, Reason: p.Reason}}
	}
}
