package place

import (
	"strconv"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// WebhookSecretContext is what one version of a webhook's signing secret is
// sealed under: the tenant's id, the webhook's name and the version, so a
// sealed secret copied to another webhook's row, another version's or
// another tenant's does not open there (package secret: the context is part
// of what the seal authenticates). Delivery opens it under the same
// context.
func WebhookSecretContext(tenantID, webhook string, version int) string {
	return "tenant/" + tenantID + "/webhook/" + webhook + "/secret/" + strconv.Itoa(version)
}

// SealWebhookSecret seals one version of a webhook's secret for its row
// (WebhookSecretContext). A sealed secret longer than a store keeps is the
// server's fault.
func SealWebhookSecret(k Sealer, tenantID, webhook string, version int, s secret.WebhookSecret) ([]byte, error) {
	sealed, err := k.Seal(WebhookSecretContext(tenantID, webhook, version), s.Bytes())
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "place: the webhook's secret could not be sealed")
	}
	if err := tenant.ValidateSealedSecret(sealed); err != nil {
		return nil, fault.New(fault.Internal, "place: a sealed webhook secret is longer than the store keeps")
	}
	return sealed, nil
}

// OpenWebhookSecret opens one version of a webhook's sealed secret with the
// installation key. A seal that does not open is Internal, with one fixed
// message (package secret).
func OpenWebhookSecret(k Keys, tenantID, webhook string, version int, sealed []byte) (secret.WebhookSecret, error) {
	plain, err := k.Open(WebhookSecretContext(tenantID, webhook, version), sealed)
	if err != nil {
		return secret.WebhookSecret{}, fault.Wrap(fault.Internal, err, "the webhook's sealed secret does not open with the installation key")
	}
	s, err := secret.WebhookSecretFromBytes(plain)
	clear(plain)
	if err != nil {
		return secret.WebhookSecret{}, fault.Wrap(fault.Internal, err, "the webhook's sealed secret does not hold a secret")
	}
	return s, nil
}
