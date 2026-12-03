package cli

import (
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
