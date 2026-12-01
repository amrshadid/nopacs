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
)

// maskedRefusals are the settings a masked key may never change, with why.
// The one list: the API refuses the change by it, and a setting's definition
// says so to a program that would offer the change.
var maskedRefusals = map[string]MaskedReason{
	QuotaBytes:              MaskedQuota,
	QuotaInstances:          MaskedQuota,
	DeidBaseProfile:         MaskedBaseProfile,
	WorklistKeep:            MaskedWorklist,
	WorklistExpire:          MaskedWorklist,
	ReceiverAllowAsReceived: MaskedIdentified,
}

// MaskedRefusal says why a masked key may never set or unset the setting
// named, MaskedNone when it may as its grants allow.
func MaskedRefusal(name string) MaskedReason { return maskedRefusals[name] }
