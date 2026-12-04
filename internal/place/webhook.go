// SPDX-License-Identifier: Apache-2.0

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
// context. An empty tenantID is the installation's webhooks, kept in the
// master, whose context names the installation, so a secret copied between
// a tenant's row and the master's opens in neither.
func WebhookSecretContext(tenantID, webhook string, version int) string {
	if tenantID == "" {
		return "installation/webhook/" + webhook + "/secret/" + strconv.Itoa(version)
	}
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

// WebhookCredentialContext is what a webhook's FHIR server credential is
// sealed under: the tenant's id and the webhook's name, so a sealed
// credential copied to another webhook's row, a sender's, a node's or
// another tenant's does not open there. Delivery opens it under the same
// context.
func WebhookCredentialContext(tenantID, webhook string) string {
	return "tenant/" + tenantID + "/webhook/" + webhook + "/credential"
}

// SealWebhookCredential seals a webhook's FHIR server credential for its
// row (WebhookCredentialContext). A sealed credential longer than a store
// keeps is the server's fault.
func SealWebhookCredential(k Sealer, tenantID, webhook, credential string) ([]byte, error) {
	sealed, err := k.Seal(WebhookCredentialContext(tenantID, webhook), []byte(credential))
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "place: the webhook's credential could not be sealed")
	}
	if len(sealed) > tenant.MaxSealedCredentialLength {
		return nil, fault.New(fault.Internal, "place: a sealed credential is longer than the store keeps")
	}
	return sealed, nil
}

// OpenWebhookCredential opens a webhook's sealed FHIR server credential
// with the installation key, just before the request that carries it, as
// a node's is. A seal that does not open is Internal, with one fixed
// message.
func OpenWebhookCredential(k Keys, tenantID, webhook string, sealed []byte) (string, error) {
	plain, err := k.Open(WebhookCredentialContext(tenantID, webhook), sealed)
	if err != nil {
		return "", fault.Wrap(fault.Internal, err, "the webhook's sealed credential does not open with the installation key")
	}
	s := string(plain)
	clear(plain)
	return s, nil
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
