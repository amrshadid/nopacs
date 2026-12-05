// SPDX-License-Identifier: Apache-2.0

package api

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestUnspecifiedIsTheTenantDefault guards that what the API answers for an
// unspecified webhook format and mode, node model and method, storage tier
// and retention action is the tenant package's default, the value the
// command line reads when it compares a create it repeats.
func TestUnspecifiedIsTheTenantDefault(t *testing.T) {
	t.Parallel()
	if f, err := webhookFormatOf("format", v1.WebhookFormat_WEBHOOK_FORMAT_UNSPECIFIED); err != nil || f != tenant.DefaultWebhookFormat {
		t.Errorf("format %q, %v", f, err)
	}
	if m, err := webhookModeOf("mode", v1.WebhookMode_WEBHOOK_MODE_UNSPECIFIED); err != nil || m != tenant.DefaultWebhookMode {
		t.Errorf("mode %q, %v", m, err)
	}
	if m, err := nodeModel("model", v1.NodeModel_NODE_MODEL_UNSPECIFIED); err != nil || m != tenant.DefaultNodeModel {
		t.Errorf("model %q, %v", m, err)
	}
	if m, err := nodeMethod("method", v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_UNSPECIFIED); err != nil || m != tenant.DefaultNodeMethod {
		t.Errorf("method %q, %v", m, err)
	}
	if a, err := actionOf("action", v1.RetentionAction_RETENTION_ACTION_UNSPECIFIED); err != nil || a != tenant.DefaultRetentionAction {
		t.Errorf("action %q, %v", a, err)
	}
	want := v1.StorageTier_STORAGE_TIER_ONLINE
	if tenant.DefaultStorageTier == tenant.TierArchive {
		want = v1.StorageTier_STORAGE_TIER_ARCHIVE
	}
	if got := tierMessage(""); got != want {
		t.Errorf("tier %v, want %v", got, want)
	}
}
