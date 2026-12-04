// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestListPixelTemplatesSaysWhereTheyAreInForce guards
// ListPixelTemplatesResponse.used_by: a profile version with a pixel rule
// that fills by template is listed with the receiver that de-identifies
// with it; a version without such a rule, and one no receiver runs, are
// not; with no such receiver the list is empty.
func TestListPixelTemplatesSaysWhereTheyAreInForce(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add main", createStorage("lab1", dirStorage("main", "fast", "main"))(f.as(local)))
	storeVersion(t, f.env, "us", testkit.PixelTemplateProfile())
	storeVersion(t, f.env, "plain", basicDocument())
	storeVersion(t, f.env, "idle", testkit.PixelTemplateProfile())
	list := func() []*v1.PixelTemplateUse {
		t.Helper()
		return mustCall[*v1.ListPixelTemplatesResponse](t, "list", call(f.as(f.lab1Operator).deid.ListPixelTemplates,
			&v1.ListPixelTemplatesRequest{Tenant: "lab1"})).GetUsedBy()
	}
	if got := list(); len(got) != 0 {
		t.Fatalf("with no receiver: %v", got)
	}
	for _, r := range []struct {
		name, profile string
		port          int32
	}{{"scanner", "us", 11120}, {"other", "plain", 11121}} {
		rcv := dimseReceiver(r.name, "main", r.port)
		rcv.Deidentification = &v1.Receiver_Profile{Profile: profileRef(r.profile)}
		mustCall[*v1.CreateReceiverResponse](t, "add "+r.name, createReceiver("lab1", rcv)(f.as(local)))
	}
	got := list()
	if len(got) != 1 || got[0].GetProfile().GetName() != "us" || got[0].GetProfile().GetVersion() != 1 ||
		len(got[0].GetReceivers()) != 1 || got[0].GetReceivers()[0] != "scanner" {
		t.Errorf("used by %v, want us@1 on scanner alone", got)
	}
}

// TestListPixelTemplatesCountsTheBase guards used_by for the tenant's base
// profile: a base whose pixel rule fills by template is listed with every
// receiver that de-identifies, although the receiver's own profile has no
// pixel rule, since a reception stacks the base's pixel rules under it.
func TestListPixelTemplatesCountsTheBase(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add main", createStorage("lab1", dirStorage("main", "fast", "main"))(f.as(local)))
	storeVersion(t, f.env, "base", testkit.PixelTemplateProfile())
	nopix := proto.CloneOf(testkit.PixelTemplateProfile())
	nopix.PixelRules = nil
	storeVersion(t, f.env, "nopix", nopix)
	mustCall[*v1.SetSettingResponse](t, "set base", setBase("base@1")(f.as(local)))
	rcv := dimseReceiver("scanner", "main", 11120)
	rcv.Deidentification = &v1.Receiver_Profile{Profile: profileRef("nopix")}
	mustCall[*v1.CreateReceiverResponse](t, "add scanner", createReceiver("lab1", rcv)(f.as(local)))
	got := mustCall[*v1.ListPixelTemplatesResponse](t, "list", call(f.as(f.lab1Operator).deid.ListPixelTemplates,
		&v1.ListPixelTemplatesRequest{Tenant: "lab1"})).GetUsedBy()
	if len(got) != 1 || got[0].GetProfile().GetName() != "base" || len(got[0].GetReceivers()) != 1 || got[0].GetReceivers()[0] != "scanner" {
		t.Errorf("used by %v, want base@1 on scanner", got)
	}
}
