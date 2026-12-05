// SPDX-License-Identifier: Apache-2.0

package api

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestInstallationWebhookFormat guards the installation's webhooks: event
// JSON sent as a notification only, since the installation's feed names no
// study; a tenant's webhook takes either format and mode.
func TestInstallationWebhookFormat(t *testing.T) {
	t.Parallel()
	if err := installationWebhookFormat("", "", "", false); err != nil {
		t.Errorf("the defaults refused: %v", err)
	}
	if installationWebhookFormat("", tenant.WebhookFormatFHIRImagingStudy, "", false) == nil ||
		installationWebhookFormat("", tenant.WebhookFormatEventJSON, tenant.WebhookModeFHIRServer, false) == nil ||
		installationWebhookFormat("", "", "", true) == nil {
		t.Error("the installation's webhook took a FHIR format or mode, or the mark")
	}
	if err := installationWebhookFormat("lab1", tenant.WebhookFormatFHIRImagingStudy, tenant.WebhookModeFHIRServer, true); err != nil {
		t.Errorf("a tenant's FHIR webhook refused: %v", err)
	}
	if webhookFormatWord("") != v1.WebhookFormat_WEBHOOK_FORMAT_EVENT_JSON || webhookModeWord(tenant.WebhookModeFHIRServer) != v1.WebhookMode_WEBHOOK_MODE_FHIR_SERVER ||
		webhookFormatWord(tenant.WebhookFormatFHIRImagingStudy) != v1.WebhookFormat_WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY {
		t.Error("the contract's words of a format or a mode")
	}
}
