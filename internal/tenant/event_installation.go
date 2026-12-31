// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// The installation's event feed is kept by the master in the form a tenant's
// feed takes (Feed), with the same cursors, retention and histories: one row
// per change of a key, a grant, a tenant or an installation setting, and per
// backup that ends, written
// in the transaction of the change and its audit entry, so a platform that
// caches keys or grants is told of a revocation as it commits, never later
// than the audit log holds it. A tenant's own changes of configuration
// (receivers, senders, storages, nodes, webhooks, routes, retention rules,
// profiles, pixel templates, settings) are written to the tenant's feed as
// config_changed, so its admin sees them, and copied into the installation's
// feed by the server (InstallationFeed.RelayEvents), so the installation's
// admin follows every change of the installation in one order, from one
// cursor.
//
// Every event of the installation names ids (a key's, a tenant's, the
// acting key's, the audit entry's) and closed words; never a key's value, a
// secret, or a setting's value.

// InstallationFeed is the installation's event feed, kept by the master: a
// Feed whose own changes are written by the master's changes, each with its
// audit entry, and whose AppendEvents takes only what the server tells
// (ValidateInstallationAppends); with the copy of the tenants'
// configuration changes, and the installation's webhooks, which deliver it.
// A master driver implements it beside master.Store.
type InstallationFeed interface {
	Feed
	InstallationWebhooks
	// ExpiredThrough returns the time up to which keys expired are told
	// (TellExpired); the zero time when none was told yet.
	ExpiredThrough(ctx context.Context) (time.Time, error)
	// TellExpired appends the notices of the keys that expired after the
	// mark ExpiredThrough returns and at or before through
	// (KeyNoticeEvent, ValidateInstallationAppends), and moves the mark to
	// through, in one transaction: each expiry is told once, whatever
	// events.retention becomes. A through earlier than the mark is a
	// precondition failure (the clock went back).
	TellExpired(ctx context.Context, through time.Time, notices []EventAppend) error
	// RelayEvents writes copies, the copies of config_changed events of
	// the tenant named tenantName (RelayCopy), and moves where that
	// tenant's copy stands to after, the tenant's cursor after the last of
	// them, in one transaction, and returns how many copies were new: a
	// copy whose key the feed holds is skipped, so copying again from an
	// older place writes nothing twice. With no copies, it moves the place
	// alone.
	RelayEvents(ctx context.Context, tenantName, after string, copies []EventAppend) (int, error)
	// RelayCursors returns where each tenant's copy stands, by tenant name;
	// a tenant not named has had nothing copied yet and starts from its
	// first event.
	RelayCursors(ctx context.Context) (map[string]string, error)
}

// InstallationWebhooks are the installation's webhooks, kept by the master:
// a tenant's webhooks' reads and deliveries (WebhookDeliveries), and the
// same changes, each checking who makes it inside its own transaction, as
// every change of the master does (master.Store), rather than through a
// Guard: the master holds the keys, so the check holds to the commit, and
// no second connection is asked while the change holds the feed's lock.
type InstallationWebhooks interface {
	// Webhook is Webhooks.Webhook.
	Webhook(ctx context.Context, name string) (Webhook, error)
	// ListWebhooks is Webhooks.ListWebhooks.
	ListWebhooks(ctx context.Context, page master.Page) ([]Webhook, string, error)
	WebhookDeliveries
	// AddInstallationWebhook is Webhooks.AddWebhook, by.
	AddInstallationWebhook(ctx context.Context, w NewWebhook, audit master.AuditEntry, by master.Actor) (Webhook, error)
	// SetInstallationWebhook is Webhooks.SetWebhook, by.
	SetInstallationWebhook(ctx context.Context, c WebhookChange, audit master.AuditEntry, by master.Actor) (Webhook, error)
	// RemoveInstallationWebhook is Webhooks.RemoveWebhook, by.
	RemoveInstallationWebhook(ctx context.Context, name string, audit master.AuditEntry, by master.Actor) (Webhook, error)
	// RotateInstallationWebhookSecret is WebhookControls.RotateWebhookSecret, by.
	RotateInstallationWebhookSecret(ctx context.Context, r WebhookRotation, audit master.AuditEntry, by master.Actor) (Webhook, error)
	// PauseInstallationWebhook is WebhookControls.PauseWebhook, by.
	PauseInstallationWebhook(ctx context.Context, name string, now time.Time, audit master.AuditEntry, by master.Actor) (Webhook, error)
	// ResumeInstallationWebhook is WebhookControls.ResumeWebhook, by.
	ResumeInstallationWebhook(ctx context.Context, name, fromNow string, now time.Time, audit master.AuditEntry, by master.Actor) (Webhook, error)
	// SkipInstallationWebhookEvent is WebhookControls.SkipWebhookEvent, by.
	SkipInstallationWebhookEvent(ctx context.Context, name, from, to string, skipped EventType, now time.Time, audit master.AuditEntry, by master.Actor) (Webhook, error)
}

// The event types of the installation's feed.
const (
	// EventKeyChanged is a key created, revoked, rotated, its rules
	// changed, extended, suspended, reinstated, expiring, expired, blocked
	// or asked for (KeyChanged). Written only in the installation's feed.
	EventKeyChanged EventType = "key_changed"
	// EventGrantChanged is a grant set or removed (GrantChanged). Written
	// only in the installation's feed.
	EventGrantChanged EventType = "grant_changed"
	// EventTenantChanged is a tenant created, removed or its state changed
	// (LifecycleChanged). Written only in the installation's feed.
	EventTenantChanged EventType = "tenant_changed"
	// EventConfigChanged is a change of configuration (ConfigChanged): in a
	// tenant's feed, the tenant's own; in the installation's, the
	// installation's settings and webhooks, and a copy of every tenant's.
	EventConfigChanged EventType = "config_changed"
	// EventBackupEnded is a backup into the installation's backup directory or bucket
	// that ended (BackupEnded). Written only in the installation's feed.
	EventBackupEnded EventType = "backup_ended"
)

// InstallationEventType reports whether events of type t are written only
// in the installation's feed: a tenant's feed refuses them.
func InstallationEventType(t EventType) bool {
	return t == EventKeyChanged || t == EventGrantChanged || t == EventTenantChanged || t == EventBackupEnded
}

// KeyChange is what happened to a key, the contract's KeyChange in
// lowercase without its prefix.
type KeyChange string

// The changes of a key.
const (
	KeyCreated      KeyChange = "created"
	KeyRevoked      KeyChange = "revoked"
	KeyRotated      KeyChange = "rotated"
	KeyRulesChanged KeyChange = "rules_changed"
	KeyExtended     KeyChange = "extended"
	KeySuspended    KeyChange = "suspended"
	KeyReinstated   KeyChange = "reinstated"
	// KeyExpiring is a key that expires within the installation's
	// key.expiry-warning, told once a day per key while that holds.
	KeyExpiring KeyChange = "expiring"
	// KeyExpired is a key whose expiry passed.
	KeyExpired KeyChange = "expired"
	// KeyBlocked is a key refused too often for its grants, blocked for a
	// while.
	KeyBlocked KeyChange = "blocked"
	// KeyRequested is a key asked for by a person who holds none: the key's
	// id is the request's, the id the key will have if it is approved, and
	// the event names the tenant, the role and whether a masked key was
	// asked. Its approval is told as KeyCreated, as any new key is.
	KeyRequested KeyChange = "requested"
)

// keyChanges is the closed list of KeyChange, in the contract's order.
var keyChanges = []KeyChange{KeyCreated, KeyRevoked, KeyRotated, KeyRulesChanged, KeyExtended, KeySuspended, KeyReinstated,
	KeyExpiring, KeyExpired, KeyBlocked, KeyRequested}

// ServerKeyChange reports whether a key's change is the server's to tell
// (AppendEvents): it is told from the access check's events, apart from the
// transaction of any change of the master.
func ServerKeyChange(c KeyChange) bool {
	return c == KeyExpiring || c == KeyExpired || c == KeyBlocked || c == KeyRequested
}

// KeyChanged is a change of a key, the contract's message of that name: the
// key's id, never its value or its hash.
type KeyChanged struct {
	// Key is the key's id.
	Key string `json:"key"`
	// Change is what happened.
	Change KeyChange `json:"change"`
	// Successor is the id of the key a rotation made; empty otherwise.
	Successor string `json:"successor,omitempty"`
	// Until is when a rotated key stops working, an extended, expiring or
	// expired key's expiry, or a blocked key's block ends; zero otherwise.
	Until time.Time `json:"until,omitzero"`
	// Actor is the id of the key that made the change; empty for the local
	// operator, the server, and a change the server tells.
	Actor string `json:"actor_key,omitempty"`
	// AuditEntry is the id of the audit entry that records the change;
	// empty for a change the server tells (ServerKeyChange): no change of
	// the master records an expiry, and a block's refusal is written to
	// the log in batches whose ids the event does not wait for.
	AuditEntry string `json:"audit_entry,omitempty"`
	// Tenant is the name of the tenant a request asks a key on, for
	// KeyRequested; empty otherwise.
	Tenant string `json:"tenant,omitempty"`
	// Role is the role a request asks, for KeyRequested; empty otherwise.
	Role master.Role `json:"role,omitempty"`
	// Masked says a request asks a masked key, for KeyRequested. A request's
	// holder and justification are never carried: they are the text of a
	// caller with no key behind it, and the feed reaches chat and ticket
	// systems through webhooks.
	Masked bool `json:"masked,omitempty"`
}

// EventType implements EventPayload.
func (*KeyChanged) EventType() EventType { return EventKeyChanged }

// validate implements EventPayload.
func (p *KeyChanged) validate() error {
	if err := master.ValidateID("key id", p.Key); err != nil {
		return err
	}
	if !slices.Contains(keyChanges, p.Change) {
		return invalid("a key's change is one of the contract's KeyChange values")
	}
	if (p.Successor != "") != (p.Change == KeyRotated) {
		return invalid("a key's successor is named by a rotation, and only by one")
	}
	if p.Successor != "" {
		if err := master.ValidateID("successor id", p.Successor); err != nil {
			return err
		}
	}
	if !p.Until.IsZero() {
		if err := master.ValidateTime("key event time", p.Until); err != nil {
			return err
		}
	}
	if p.AuditEntry == "" && !ServerKeyChange(p.Change) {
		return invalid("a key's change names the audit entry that records it")
	}
	if p.Change == KeyRequested {
		if err := master.ValidateTenantName(p.Tenant); err != nil {
			return err
		}
		if !p.Role.Valid() {
			return invalid("a key's request names the role it asks")
		}
	} else if p.Tenant != "" || p.Role != "" || p.Masked {
		return invalid("a key's tenant, role and masked are named by a request, and only by one")
	}
	return validateEventRefs(p.Actor, p.AuditEntry)
}

// validateEventRefs returns an Invalid error unless the acting key and the
// audit entry an installation event names are ids, or empty.
func validateEventRefs(actor, entry string) error {
	if actor != "" {
		if err := master.ValidateID("acting key id", actor); err != nil {
			return err
		}
	}
	if entry != "" {
		if err := master.ValidateID("audit entry id", entry); err != nil {
			return err
		}
	}
	return nil
}

// GrantChange is what happened to a grant.
type GrantChange string

// The changes of a grant.
const (
	GrantSet     GrantChange = "set"
	GrantRemoved GrantChange = "removed"
)

// GrantChanged is a grant set or removed, the contract's message of that
// name.
type GrantChanged struct {
	// Key is the id of the key the grant is for.
	Key string `json:"key"`
	// TenantID is the id of the tenant it applies to; empty for the
	// installation.
	TenantID string `json:"tenant_id,omitempty"`
	// Tenant is that tenant's name as the request named it; empty for the
	// installation.
	Tenant string `json:"tenant,omitempty"`
	// Change is what happened.
	Change GrantChange `json:"change"`
	// Role is the role after the change; empty for one removed.
	Role master.Role `json:"role,omitempty"`
	// PreviousRole is the role before; empty for none.
	PreviousRole master.Role `json:"previous_role,omitempty"`
	// Actor is the id of the key that made the change; empty for the local
	// operator.
	Actor string `json:"actor_key,omitempty"`
	// AuditEntry is the id of the audit entry that records it.
	AuditEntry string `json:"audit_entry"`
}

// EventType implements EventPayload.
func (*GrantChanged) EventType() EventType { return EventGrantChanged }

// validate implements EventPayload.
func (p *GrantChanged) validate() error {
	if err := master.ValidateID("key id", p.Key); err != nil {
		return err
	}
	if p.TenantID != "" {
		if err := master.ValidateID("tenant id", p.TenantID); err != nil {
			return err
		}
	}
	if p.Tenant != "" {
		if err := master.ValidateTenantName(p.Tenant); err != nil {
			return err
		}
	}
	switch p.Change {
	case GrantSet:
		if !p.Role.Valid() {
			return invalid("a grant set names its role")
		}
	case GrantRemoved:
		if p.Role != "" {
			return invalid("a grant removed has no role after")
		}
	default:
		return invalid("a grant's change is set or removed")
	}
	if p.PreviousRole != "" && !p.PreviousRole.Valid() {
		return invalid("a grant's previous role is reader, writer, operator, admin or uploader")
	}
	if p.AuditEntry == "" {
		return invalid("a grant's change names the audit entry that records it")
	}
	return validateEventRefs(p.Actor, p.AuditEntry)
}

// LifecycleChange is what happened to a tenant: its life in the
// installation, the contract's TenantChange.
type LifecycleChange string

// The changes of a tenant.
const (
	TenantCreated      LifecycleChange = "created"
	TenantRemoved      LifecycleChange = "removed"
	TenantStateChanged LifecycleChange = "state_changed"
)

// LifecycleChanged is a tenant created, removed or its state changed, the
// contract's message TenantChanged.
type LifecycleChanged struct {
	// TenantID is the tenant's id.
	TenantID string `json:"tenant_id"`
	// Tenant is its name.
	Tenant string `json:"tenant"`
	// Change is what happened.
	Change LifecycleChange `json:"change"`
	// State is its state after the change; empty for one removed.
	State master.TenantState `json:"state,omitempty"`
	// PreviousState is its state before a change of state; empty otherwise.
	PreviousState master.TenantState `json:"previous_state,omitempty"`
	// Actor is the id of the key that made the change; empty for the local
	// operator and the server.
	Actor string `json:"actor_key,omitempty"`
	// AuditEntry is the id of the audit entry that records it.
	AuditEntry string `json:"audit_entry"`
}

// EventType implements EventPayload.
func (*LifecycleChanged) EventType() EventType { return EventTenantChanged }

// validate implements EventPayload.
func (p *LifecycleChanged) validate() error {
	if err := master.ValidateID("tenant id", p.TenantID); err != nil {
		return err
	}
	if err := master.ValidateTenantName(p.Tenant); err != nil {
		return err
	}
	switch p.Change {
	case TenantCreated, TenantStateChanged:
		if !p.State.Valid() {
			return invalid("a tenant created or changed names its state")
		}
	case TenantRemoved:
		if p.State != "" {
			return invalid("a tenant removed has no state after")
		}
	default:
		return invalid("a tenant's change is created, removed or state_changed")
	}
	if (p.PreviousState != "") != (p.Change == TenantStateChanged) || (p.PreviousState != "" && !p.PreviousState.Valid()) {
		return invalid("a tenant's previous state is named by a change of state, and only by one")
	}
	if p.AuditEntry == "" {
		return invalid("a tenant's change names the audit entry that records it")
	}
	return validateEventRefs(p.Actor, p.AuditEntry)
}

// BackupEnded is a backup into the installation's backup directory or bucket that
// ended, the contract's message of that name. It holds neither the directory
// nor the file's name: a platform learns that the installation was backed up,
// or was not, and why, and asks ListBackupRuns for the rest.
type BackupEnded struct {
	// Run is the run's id.
	Run string `json:"run"`
	// State is how it ended: whole, failed or interrupted.
	State master.BackupRunState `json:"state"`
	// Started and Ended are when it began and ended.
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended"`
	// Size is the file's size in bytes, for a whole run.
	Size int64 `json:"size_bytes,omitempty"`
	// Reason is why the run is not whole; empty for one that is.
	Reason string `json:"reason,omitempty"`
}

// EventType implements EventPayload.
func (*BackupEnded) EventType() EventType { return EventBackupEnded }

// validate implements EventPayload.
func (p *BackupEnded) validate() error {
	if err := master.ValidateID("backup run id", p.Run); err != nil {
		return err
	}
	if err := master.ValidateTime("backup run's start", p.Started); err != nil {
		return err
	}
	// The end is held to the rule of a run's record: a whole one has a size
	// and no reason, any other a reason and no size.
	switch {
	case p.State == master.BackupWhole && p.Size > 0 && p.Reason == "":
	case (p.State == master.BackupFailed || p.State == master.BackupInterrupted) && p.Size == 0 && p.Reason != "":
		if err := validateText("backup run's reason", p.Reason, 1, master.MaxBackupReasonLength); err != nil {
			return err
		}
	default:
		return invalid("a backup ends whole with its size, or failed or interrupted with its reason")
	}
	return master.ValidateTime("backup run's end", p.Ended)
}

// BackupEndedEvent returns the event of the backup run r ending as end says,
// recorded by audit: written by the master with the end of the run.
func BackupEndedEvent(audit master.AuditEntry, r master.BackupRun, end master.BackupRunEnd) (EventRecord, error) {
	return NewEvent(&BackupEnded{Run: r.ID, State: end.State, Started: storedTime(r.Started), Ended: storedTime(end.Time),
		Size: end.Size, Reason: end.Reason}, audit.Time)
}

// ConfigKind is what a change of configuration changed.
type ConfigKind string

// The kinds of configuration.
const (
	ConfigStorage       ConfigKind = "storage"
	ConfigReceiver      ConfigKind = "receiver"
	ConfigSender        ConfigKind = "sender"
	ConfigNode          ConfigKind = "node"
	ConfigWebhook       ConfigKind = "webhook"
	ConfigRoute         ConfigKind = "route"
	ConfigRetentionRule ConfigKind = "retention_rule"
	ConfigProfile       ConfigKind = "profile"
	ConfigPixelTemplate ConfigKind = "pixel_template"
	ConfigSetting       ConfigKind = "setting"
	ConfigBackupBucket  ConfigKind = "backup_bucket"
)

// configKinds is the closed list of ConfigKind, in the contract's order.
var configKinds = []ConfigKind{ConfigStorage, ConfigReceiver, ConfigSender, ConfigNode, ConfigWebhook, ConfigRoute,
	ConfigRetentionRule, ConfigProfile, ConfigPixelTemplate, ConfigSetting, ConfigBackupBucket}

// ConfigChange is whether a configuration was made, changed or removed.
type ConfigChange string

// The changes of a configuration.
const (
	ConfigCreated ConfigChange = "created"
	ConfigUpdated ConfigChange = "updated"
	ConfigRemoved ConfigChange = "removed"
)

// The bounds of a change of configuration's event.
const (
	// MaxConfigFields bounds the field names one event carries; a change
	// that names more carries the first of them.
	MaxConfigFields = 32
	// MaxConfigFieldLength bounds one field's name, a path of the
	// contract's message.
	MaxConfigFieldLength = 128
)

// ConfigChanged is a change of configuration, the contract's message of
// that name: what kind, its name, and the names of the fields a change
// named, never a value (a credential, a URL's query, a setting's value).
type ConfigChanged struct {
	// Tenant is, on the copy in the installation's feed, the tenant it was
	// made in; empty in the tenant's own feed and for the installation's
	// own configuration.
	Tenant string `json:"tenant,omitempty"`
	// Kind is what it changed.
	Kind ConfigKind `json:"kind"`
	// Name is the name of what it changed (a storage's, a setting's), as
	// its audit entry's object names it; empty for none.
	Name string `json:"name,omitempty"`
	// Change is whether it was made, changed or removed.
	Change ConfigChange `json:"change"`
	// Fields are the paths of the fields a change named (its update_mask),
	// sorted; none for a change that names none.
	Fields []string `json:"fields,omitempty"`
	// Actor is the id of the key that made it; empty for the local
	// operator.
	Actor string `json:"actor_key,omitempty"`
	// AuditEntry is the id of the audit entry that records it.
	AuditEntry string `json:"audit_entry"`
}

// EventType implements EventPayload.
func (*ConfigChanged) EventType() EventType { return EventConfigChanged }

// validate implements EventPayload.
func (p *ConfigChanged) validate() error {
	if p.Tenant != "" {
		if err := master.ValidateTenantName(p.Tenant); err != nil {
			return err
		}
	}
	if !slices.Contains(configKinds, p.Kind) {
		return invalid("a configuration's kind is one of the contract's ConfigKind values")
	}
	if err := validateText("configuration's name", p.Name, 0, master.MaxAuditFieldLength); err != nil {
		return err
	}
	if p.Change != ConfigCreated && p.Change != ConfigUpdated && p.Change != ConfigRemoved {
		return invalid("a configuration's change is created, updated or removed")
	}
	if len(p.Fields) > MaxConfigFields {
		return invalid("a configuration's change names at most 32 fields")
	}
	for _, f := range p.Fields {
		if !fieldPath(f) {
			return invalid("a configuration's field is a path of a-z, 0-9, _ and .")
		}
	}
	if p.AuditEntry == "" {
		return invalid("a configuration's change names the audit entry that records it")
	}
	return validateEventRefs(p.Actor, p.AuditEntry)
}

// fieldPath reports whether f is a path of the contract's fields: 1 to
// MaxConfigFieldLength of a-z, 0-9, "_" and ".".
func fieldPath(f string) bool {
	return f != "" && len(f) <= MaxConfigFieldLength &&
		allBytes(f, func(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '.' })
}

// configMethods are the API's changes of a tenant's configuration, by
// procedure, each with the kind it changes: the changes whose store writes
// a config_changed event with its audit entry (ConfigEvent). A change of a
// setting is not here: the settings' store writes its own (SettingEvent).
var configMethods = map[string]ConfigKind{
	"/nopacs.v1.StorageService/CreateStorage":         ConfigStorage,
	"/nopacs.v1.StorageService/UpdateStorage":         ConfigStorage,
	"/nopacs.v1.StorageService/DeleteStorage":         ConfigStorage,
	"/nopacs.v1.ReplicaService/AttachReplica":         ConfigStorage,
	"/nopacs.v1.ReplicaService/DetachReplica":         ConfigStorage,
	"/nopacs.v1.ReplicaService/SwitchStorage":         ConfigStorage,
	"/nopacs.v1.ReceiverService/CreateReceiver":       ConfigReceiver,
	"/nopacs.v1.ReceiverService/UpdateReceiver":       ConfigReceiver,
	"/nopacs.v1.ReceiverService/DeleteReceiver":       ConfigReceiver,
	"/nopacs.v1.SenderService/CreateSender":           ConfigSender,
	"/nopacs.v1.SenderService/UpdateSender":           ConfigSender,
	"/nopacs.v1.SenderService/DeleteSender":           ConfigSender,
	"/nopacs.v1.NodeService/CreateNode":               ConfigNode,
	"/nopacs.v1.NodeService/UpdateNode":               ConfigNode,
	"/nopacs.v1.NodeService/DeleteNode":               ConfigNode,
	"/nopacs.v1.WebhookService/CreateWebhook":         ConfigWebhook,
	"/nopacs.v1.WebhookService/UpdateWebhook":         ConfigWebhook,
	"/nopacs.v1.WebhookService/DeleteWebhook":         ConfigWebhook,
	"/nopacs.v1.WebhookService/RotateWebhookSecret":   ConfigWebhook,
	"/nopacs.v1.RouteService/CreateRuleSet":           ConfigRoute,
	"/nopacs.v1.RouteService/ActivateRuleSet":         ConfigRoute,
	"/nopacs.v1.RetentionService/CreateRetentionRule": ConfigRetentionRule,
	"/nopacs.v1.RetentionService/UpdateRetentionRule": ConfigRetentionRule,
	"/nopacs.v1.RetentionService/DeleteRetentionRule": ConfigRetentionRule,
	"/nopacs.v1.ProfileService/CreateProfileVersion":  ConfigProfile,
	"/nopacs.v1.DeidService/CreatePixelTemplates":     ConfigPixelTemplate,
	"/nopacs.v1.DeidService/DeletePixelTemplate":      ConfigPixelTemplate,
	"/nopacs.v1.DeidService/UpdatePixelTemplate":      ConfigPixelTemplate,
	"/nopacs.v1.BackupService/SetBackupBucket":        ConfigBackupBucket,
	"/nopacs.v1.BackupService/DeleteBackupBucket":     ConfigBackupBucket,
}

// ConfigMethods returns the procedures ConfigEvent writes an event for,
// sorted, for the test that holds them to the contract's audited changes.
func ConfigMethods() []string {
	out := make([]string, 0, len(configMethods))
	for m := range configMethods {
		out = append(out, m)
	}
	slices.Sort(out)
	return out
}

// detailUpdateMask is the detail the API records a change's update_mask in,
// the paths joined by commas.
const detailUpdateMask = "update_mask"

// ConfigEvent returns the config_changed event of a change whose audit
// entry is audit, and true, when its method changes configuration
// (configMethods); false for any other change, and for a change that was
// not done. Whether it was made, changed or removed is read from the
// method's verb; the fields are the paths of its update_mask detail, the
// field names only.
func ConfigEvent(audit master.AuditEntry) (EventRecord, bool, error) {
	kind, ok := configMethods[audit.Method]
	if !ok || audit.Outcome != master.OutcomeDone {
		return EventRecord{}, false, nil
	}
	verb := audit.Method[strings.LastIndexByte(audit.Method, '/')+1:]
	change := ConfigUpdated
	switch {
	case strings.HasPrefix(verb, "Add"), strings.HasPrefix(verb, "Create"):
		change = ConfigCreated
	case strings.HasPrefix(verb, "Remove"), strings.HasPrefix(verb, "Delete"):
		change = ConfigRemoved
	}
	e, err := NewEvent(&ConfigChanged{Kind: kind, Name: configName(audit.Object), Change: change, Fields: maskFields(audit.Details),
		Actor: audit.KeyID, AuditEntry: audit.ID}, audit.Time)
	return e, err == nil, err
}

// SettingEvent returns the config_changed event of a setting set, or unset
// when removed, on the scope of the store that writes it: name is the
// setting's, its value never told.
func SettingEvent(audit master.AuditEntry, name string, removed bool) (EventRecord, error) {
	change := ConfigUpdated
	if removed {
		change = ConfigRemoved
	}
	return NewEvent(&ConfigChanged{Kind: ConfigSetting, Name: configName(name), Change: change, Actor: audit.KeyID, AuditEntry: audit.ID}, audit.Time)
}

// configName returns the name an event carries for an audit entry's
// object: the object, or empty when it is not text an event may hold.
func configName(object string) string {
	if validateText("name", object, 0, master.MaxAuditFieldLength) != nil {
		return ""
	}
	return object
}

// maskFields returns the field paths of an update_mask detail, sorted, each
// once, those that are not a field's path left out (a mask cut short to fit
// its detail ends in one), at most MaxConfigFields.
func maskFields(details map[string]string) []string {
	mask := details[detailUpdateMask]
	if mask == "" {
		return nil
	}
	var out []string
	for f := range strings.SplitSeq(mask, ",") {
		if f = strings.TrimSpace(f); fieldPath(f) {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > MaxConfigFields {
		out = out[:MaxConfigFields]
	}
	return out
}

// KeyEvent returns the event of a change of the key with id key that a
// change of the master made, recorded by audit: successor for a rotation,
// until when the change has an end (KeyChanged.Until).
func KeyEvent(audit master.AuditEntry, key string, change KeyChange, successor string, until time.Time) (EventRecord, error) {
	return NewEvent(&KeyChanged{Key: key, Change: change, Successor: successor, Until: storedTime(until), Actor: audit.KeyID,
		AuditEntry: audit.ID}, audit.Time)
}

// KeyNoticeEvent returns the event of a change of a key the server tells
// (ServerKeyChange) at the time at: until is the expiry, or the end of the
// block; entry is the audit entry of the refusal that blocked the key when
// known, empty otherwise.
func KeyNoticeEvent(key string, change KeyChange, until time.Time, entry string, at time.Time) (EventRecord, error) {
	if !ServerKeyChange(change) || change == KeyRequested {
		return EventRecord{}, invalid("only an expiring, expired or blocked key is told by the server this way")
	}
	return NewEvent(&KeyChanged{Key: key, Change: change, Until: storedTime(until), AuditEntry: entry}, at)
}

// KeyRequestEvent returns the event of a key asked for by a person who holds
// none, at the time at: id is the request's (the id the key will have),
// tenantName the tenant asked on, role and masked what was asked, entry the
// audit entry of the request. It takes no holder or justification, so
// neither can reach the feed.
func KeyRequestEvent(id, tenantName string, role master.Role, masked bool, entry string, at time.Time) (EventRecord, error) {
	return NewEvent(&KeyChanged{Key: id, Change: KeyRequested, Tenant: tenantName, Role: role, Masked: masked, AuditEntry: entry}, at)
}

// GrantEvent returns the event of a grant of key on scope set to role, or
// removed when role is empty, previous being the role it had, recorded by
// audit; tenantName is the tenant's name as the request named it.
func GrantEvent(audit master.AuditEntry, key string, scope master.Scope, tenantName string, previous, role master.Role) (EventRecord, error) {
	change := GrantSet
	if role == "" {
		change = GrantRemoved
	}
	name := ""
	if !scope.IsInstallation() && master.ValidateTenantName(tenantName) == nil {
		name = tenantName
	}
	return NewEvent(&GrantChanged{Key: key, TenantID: scope.TenantID, Tenant: name, Change: change, Role: role, PreviousRole: previous,
		Actor: audit.KeyID, AuditEntry: audit.ID}, audit.Time)
}

// LifecycleEvent returns the event of a tenant created, removed or its state
// changed (previous and state), recorded by audit.
func LifecycleEvent(audit master.AuditEntry, t master.Tenant, change LifecycleChange, previous, state master.TenantState) (EventRecord, error) {
	return NewEvent(&LifecycleChanged{TenantID: t.ID, Tenant: t.Name, Change: change, State: state, PreviousState: previous,
		Actor: audit.KeyID, AuditEntry: audit.ID}, audit.Time)
}

// RelayKey returns the key of the copy of the event at cursor in the feed
// of the tenant named tenantName: the same event copied again has the same
// key, so it is kept once (AppendEvents' rule of keys).
func RelayKey(tenantName, cursor string) string {
	sum := sha256.Sum256([]byte(tenantName + "\x00" + cursor))
	return "relay-" + hex.EncodeToString(sum[:20])
}

// RelayCopy returns the copy of a tenant's config_changed event e, read from
// the feed of the tenant named tenantName, that the installation's feed
// keeps: the same change, naming the tenant, under RelayKey.
func RelayCopy(tenantName string, e Event) (EventAppend, error) {
	p, ok := e.Payload.(*ConfigChanged)
	if !ok {
		return EventAppend{}, invalid("only a tenant's config_changed events are copied into the installation's feed")
	}
	c := *p
	c.Tenant = tenantName
	rec, err := NewEvent(&c, e.Time)
	if err != nil {
		return EventAppend{}, err
	}
	return EventAppend{Key: RelayKey(tenantName, e.Cursor), Event: rec}, nil
}

// ValidateInstallationAppends returns an Invalid error unless the batch is
// within MaxEventBatch and each event is one the server tells the
// installation's feed (a key expiring, expired or blocked, KeyNoticeEvent,
// or asked for, KeyRequestEvent), made by NewEvent, with a well formed key.
func ValidateInstallationAppends(events []EventAppend) error {
	if len(events) > MaxEventBatch {
		return invalid("at most 1000 events are appended at once")
	}
	for _, e := range events {
		if err := master.ValidateID("event key", e.Key); err != nil {
			return err
		}
		if err := e.Event.Validate(); err != nil {
			return err
		}
		p, ok := DecodeEvent(e.Event.Type(), e.Event.Payload())
		k, isKey := p.(*KeyChanged)
		if !ok || !isKey || !ServerKeyChange(k.Change) {
			return invalid("the installation's feed is told by the server only of a key expiring, expired, blocked or asked for")
		}
	}
	return nil
}

// ValidateRelay returns an Invalid error unless copies are the copies of
// config_changed events of the tenant named tenantName (RelayCopy), at most
// MaxEventBatch, and after is a cursor's text a webhook may hold.
func ValidateRelay(tenantName, after string, copies []EventAppend) error {
	if err := master.ValidateTenantName(tenantName); err != nil {
		return err
	}
	if len(after) > MaxWebhookCursorLength {
		return invalid("a copy's place in the tenant's feed is a cursor of at most 512 bytes, empty for its first event")
	}
	if len(copies) > MaxEventBatch {
		return invalid("at most 1000 events are copied at once")
	}
	for _, e := range copies {
		if err := master.ValidateID("event key", e.Key); err != nil {
			return err
		}
		if err := e.Event.Validate(); err != nil {
			return err
		}
		p, ok := DecodeEvent(e.Event.Type(), e.Event.Payload())
		c, isConfig := p.(*ConfigChanged)
		if !ok || !isConfig || c.Tenant != tenantName {
			return invalid("a copy into the installation's feed is a config_changed event naming its tenant")
		}
	}
	return nil
}
