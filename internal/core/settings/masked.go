// SPDX-License-Identifier: Apache-2.0

package settings

// MaskedReason is why a masked key, a key held by a service outside the site
// (an AI assistant among them), may never change a setting, whatever its
// grants: each names a decision that is a person's.
type MaskedReason int

// The reasons a masked key is refused a setting.
const (
	// MaskedNone is a setting a masked key may change as its grants allow.
	MaskedNone MaskedReason = iota
	// MaskedQuota is a storage quota: how much of a storage shared by every
	// tenant one tenant may take is the installation's decision.
	MaskedQuota
	// MaskedBaseProfile is the tenant's base profile: what de-identifies
	// what the tenant archives.
	MaskedBaseProfile
	// MaskedWorklist is how long the worklist keeps an order's original
	// values.
	MaskedWorklist
	// MaskedIdentified is whether identified data may enter the archive.
	MaskedIdentified
	// MaskedTrust is who may reach the server and how long a credential
	// lasts: the networks requests may come from, the proxies whose
	// forwarded address is believed, the limits on failed calls and on what
	// one Query/Retrieve caller may ask, the addresses and ports receivers
	// may listen on, the browser origins that may read answers, the life of
	// a key, a download link or a study link, how many study links a key may
	// hold open, who may ask for a key without one and how often, and the
	// server's directories an import may read.
	// With any of them a key could lock people out, defeat their keys'
	// network rules, or outlive the review a person gave it.
	MaskedTrust
	// MaskedDestination is where data and events may go and how they
	// travel: the destinations senders and webhooks may reach, plain HTTP
	// toward them, the directories storages may write in, the S3 endpoints
	// storages may use (whose lines may allow plain HTTP and private
	// addresses), the directory scheduled backups are written in, and direct
	// downloads from a bucket past the server's checks.
	MaskedDestination
	// MaskedRecord is what the archive keeps to answer for and undo what
	// was done: how long sealed audit entries are kept, how often they are
	// sealed, how long a deleted file stays undoable, and how long the
	// tenant's events are kept, past which a webhook's place in the feed
	// expires and a platform misses what happened.
	MaskedRecord
	// MaskedSafeguard is what stands between a change and its effect, or
	// between damage and its discovery: the notice before a retention rule
	// makes data due sooner, how much one disposal pass removes, how far
	// the clock may jump before retention pauses, how many studies a
	// profile's trial reads before change control lets the version in, how
	// often and how much a scrub checks the storages, whether damage is
	// repaired from a replica, the free space kept on every store, and when
	// the server backs itself up and how many backups it keeps. A masked key
	// may make the changes these guard (a retention rule, a disposal, a
	// profile change after a trial), so it must not also weaken the guard.
	MaskedSafeguard
	// MaskedFace is whether pictures of heads not defaced may be drawn for
	// a masked key: the face they show leaves the site with them.
	MaskedFace
	// MaskedMask is what the mask shows a masked key of data archived as
	// received, how it may search it and how often: the key the mask holds
	// to it may never loosen it.
	MaskedMask
)

// maskedRefusals are the settings a masked key may never change, with why.
// The one list: the API refuses the change by it, and a setting's definition
// says so to a program that would offer the change. The rest change only
// limits of work and memory, warnings, alerts and how long working records
// are kept, never who is trusted, where data goes, what is answered for or
// what guards a change.
var maskedRefusals = map[string]MaskedReason{
	QuotaBytes:              MaskedQuota,
	QuotaInstances:          MaskedQuota,
	DeidBaseProfile:         MaskedBaseProfile,
	Deface:                  MaskedBaseProfile,
	WorklistKeep:            MaskedWorklist,
	WorklistExpire:          MaskedWorklist,
	ReceiverAllowAsReceived: MaskedIdentified,

	AccessTrustedProxies:    MaskedTrust,
	AccessForwardedHeader:   MaskedTrust,
	AccessAllowedNetworks:   MaskedTrust,
	AccessDeniedNetworks:    MaskedTrust,
	AccessTenantNetworks:    MaskedTrust,
	AccessFailureLimit:      MaskedTrust,
	AccessFailureWindow:     MaskedTrust,
	AccessBlockTime:         MaskedTrust,
	APICORSOrigins:          MaskedTrust,
	ServerPublicURL:         MaskedTrust,
	KeyMaxLifetime:          MaskedTrust,
	DownloadLinkLifetime:    MaskedTrust,
	StudyLinkEnabled:        MaskedTrust,
	StudyLinkLifetime:       MaskedTrust,
	StudyLinksPerKey:        MaskedTrust,
	ImportRoots:             MaskedTrust,
	ImportAllowedRoots:      MaskedTrust,
	KeyDefaultLifetime:      MaskedTrust,
	KeyRequestTenants:       MaskedTrust,
	KeyRequestPerAddress:    MaskedTrust,
	KeyRequestOpenPerTenant: MaskedTrust,
	KeyRequestOpen:          MaskedTrust,
	KeyRequestLifetime:      MaskedTrust,
	ReceiverBindAddresses:   MaskedTrust,
	ReceiverPorts:           MaskedTrust,
	QRCallerAssociations:    MaskedTrust,
	QRCallerFindsPerMinute:  MaskedTrust,

	SenderDestinations:    MaskedDestination,
	SenderAllowPlainHTTP:  MaskedDestination,
	WebhookDestinations:   MaskedDestination,
	WebhookAllowPlainHTTP: MaskedDestination,
	StorageDirectoryRoots: MaskedDestination,
	StorageS3Endpoints:    MaskedDestination,
	BackupDirectory:       MaskedDestination,
	DownloadDirect:        MaskedDestination,

	AuditRetention:    MaskedRecord,
	AuditSealInterval: MaskedRecord,
	AuditReads:        MaskedRecord,
	DeleteGrace:       MaskedRecord,
	EventsRetention:   MaskedRecord,

	RetentionShortenNotice: MaskedSafeguard,
	RetentionMaxPerPass:    MaskedSafeguard,
	RetentionMaxClockStep:  MaskedSafeguard,
	DeidChangeTrialStudies: MaskedSafeguard,
	ScrubInterval:          MaskedSafeguard,
	ScrubArchiveSample:     MaskedSafeguard,
	ReplicaRepair:          MaskedSafeguard,
	StorageReserve:         MaskedSafeguard,
	BackupInterval:         MaskedSafeguard,
	BackupTime:             MaskedSafeguard,
	BackupZone:             MaskedSafeguard,
	BackupKeep:             MaskedSafeguard,

	DefaceMaskedPictures: MaskedFace,

	Mask:                MaskedMask,
	MaskKeep:            MaskedMask,
	MaskExactLookup:     MaskedMask,
	MaskSearchesPerHour: MaskedMask,
	MaskSendTo:          MaskedMask,
}

// MaskedRefusal says why a masked key may never set or unset the setting
// named, MaskedNone when it may as its grants allow.
func MaskedRefusal(name string) MaskedReason { return maskedRefusals[name] }
