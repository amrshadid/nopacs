// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestDefaultsAreTheServers guards that the defaults --exists-ok fills before
// it compares are the ones the tenant package fills from, not copies: a change
// of one there is a change here.
func TestDefaultsAreTheServers(t *testing.T) {
	r := withDefaults(&v1.Receiver{Type: &v1.Receiver_Stow{Stow: &v1.StowReceiver{}}}).(*v1.Receiver)
	if r.GetQuietPeriod().AsDuration() != tenant.DefaultQuietPeriod || r.GetMaxOpenTime().AsDuration() != tenant.DefaultMaxOpenTime ||
		r.GetMaxFileBytes() != tenant.DefaultMaxFileBytes || r.GetStow().GetMaxRequestBytes() != tenant.DefaultMaxRequestBytes {
		t.Errorf("receiver defaults: %v", r)
	}
	s := withDefaults(&v1.Sender{Type: &v1.Sender_Stow{Stow: &v1.StowSender{}}}).(*v1.Sender)
	if s.GetMaxAssociations() != tenant.DefaultSenderAssociations || s.GetConnectTimeout().AsDuration() != tenant.DefaultConnectTimeout ||
		s.GetResponseTimeout().AsDuration() != tenant.DefaultResponseTimeout || s.GetStow().GetMaxInstancesPerRequest() != tenant.DefaultStowInstances ||
		s.GetStow().GetMaxRequestBytes() != tenant.DefaultStowRequest {
		t.Errorf("sender defaults: %v", s)
	}
	n := withDefaults(&v1.Node{}).(*v1.Node)
	if n.GetMaxAssociations() != tenant.DefaultNodeAssociations {
		t.Errorf("node defaults: %v", n)
	}
}

// TestEnumDefaultsAreTheTenantPackages guards the defaults of a webhook's
// format and mode, a node's model and method, a storage's tier and a
// retention rule's action: each is the contract's value named like the
// tenant package's default, the same words internal/api's conversions
// answer for an unspecified value.
func TestEnumDefaultsAreTheTenantPackages(t *testing.T) {
	hook := withDefaults(&v1.CreateWebhookRequest{}).(*v1.CreateWebhookRequest)
	node := withDefaults(&v1.Node{Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{}}}).(*v1.Node)
	store := withDefaults(&v1.Storage{}).(*v1.Storage)
	rule := withDefaults(&v1.RetentionRule{}).(*v1.RetentionRule)
	for _, c := range []struct{ got, prefix, want string }{
		{hook.GetFormat().String(), "WEBHOOK_FORMAT_", string(tenant.DefaultWebhookFormat)},
		{hook.GetMode().String(), "WEBHOOK_MODE_", string(tenant.DefaultWebhookMode)},
		{node.GetDimse().GetModel().String(), "NODE_MODEL_", string(tenant.DefaultNodeModel)},
		{node.GetDimse().GetMethod().String(), "NODE_RETRIEVE_METHOD_", string(tenant.DefaultNodeMethod)},
		{store.GetTier().String(), "STORAGE_TIER_", string(tenant.DefaultStorageTier)},
		{rule.GetAction().String(), "RETENTION_ACTION_", string(tenant.DefaultRetentionAction)},
	} {
		if !strings.EqualFold(c.got, c.prefix+c.want) {
			t.Errorf("default %q, want %q", c.got, c.prefix+strings.ToUpper(c.want))
		}
	}
}

// TestAskedValuesAreNormalizedLikeTheServer guards the values the server
// rewrites before it stores them: a host in capitals, an AE title with
// spaces, an endpoint with its default port and a storage's recall fields are
// compared in the spelling the server keeps, so a rerun with them is not a
// difference.
func TestAskedValuesAreNormalizedLikeTheServer(t *testing.T) {
	s := withDefaults(&v1.Sender{Type: &v1.Sender_Dimse{Dimse: &v1.DimseSender{Host: "PACS.Lab.Example", CalledAeTitle: " ORTHANC ", CallingAeTitle: "A "}}}).(*v1.Sender)
	if d := s.GetDimse(); d.GetHost() != "pacs.lab.example" || d.GetCalledAeTitle() != "ORTHANC" || d.GetCallingAeTitle() != "A" {
		t.Errorf("sender: %v", d)
	}
	st := withDefaults(&v1.Storage{Tier: v1.StorageTier_STORAGE_TIER_ARCHIVE, Type: &v1.Storage_S3{S3: &v1.S3Storage{Endpoint: "https://S3.Example.COM:443"}}}).(*v1.Storage)
	if s3 := st.GetS3(); s3.GetEndpoint() != "https://s3.example.com" || s3.GetRecallDays() != tenant.DefaultRecallDays || !s3.GetPurgeVersions() ||
		s3.GetRecallTier() != v1.S3RecallTier_S3_RECALL_TIER_STANDARD {
		t.Errorf("archive storage: %v", s3)
	}
	on := withDefaults(&v1.Storage{Type: &v1.Storage_S3{S3: &v1.S3Storage{Endpoint: "https://s3.example.com", RecallDays: 30}}}).(*v1.Storage)
	if on.GetS3().GetRecallDays() != 0 {
		t.Errorf("an online storage keeps no recall days: %v", on.GetS3())
	}
}

// TestEnumDefaultsComeFromTheTenantPackage guards the defaults a create
// leaves to the server (a webhook's format and mode, a node's model and
// method, a storage's tier, a retention rule's action): each is the contract
// value of the constant the tenant package stores, so a rerun with --exists-ok
// compares equal to what the first run made.
func TestEnumDefaultsComeFromTheTenantPackage(t *testing.T) {
	w := withDefaults(&v1.CreateWebhookRequest{}).(*v1.CreateWebhookRequest)
	if w.GetFormat() != v1.WebhookFormat_WEBHOOK_FORMAT_EVENT_JSON || w.GetMode() != v1.WebhookMode_WEBHOOK_MODE_NOTIFY {
		t.Errorf("webhook defaults: %v", w)
	}
	n := withDefaults(&v1.Node{Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{}}}).(*v1.Node)
	if n.GetDimse().GetModel() != v1.NodeModel_NODE_MODEL_STUDY_ROOT || n.GetDimse().GetMethod() != v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_MOVE {
		t.Errorf("node defaults: %v", n)
	}
	if s := withDefaults(&v1.Storage{}).(*v1.Storage); s.GetTier() != v1.StorageTier_STORAGE_TIER_ONLINE {
		t.Errorf("storage default: %v", s)
	}
	if r := withDefaults(&v1.RetentionRule{}).(*v1.RetentionRule); r.GetAction() != v1.RetentionAction_RETENTION_ACTION_REVIEW {
		t.Errorf("retention default: %v", r)
	}
}
