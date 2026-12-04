// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestMaskedKeyAddsAReceiverOnlyWithAProfileAPersonChose guards that a
// masked tenant admin cannot add a receiver that de-identifies with a
// profile version no person put in force or tried: a new receiver has
// received nothing, so change control has no trial of its own to ask for,
// and the key could otherwise archive with a version it wrote to keep
// dates, institutions and accession numbers. It may add one with the
// tenant's base profile, a version another receiver de-identifies with now,
// or one a person's trial passed over another receiver; a trial that held
// files does not count; and a person adds any version. The refusal is
// written to the installation's log, marked masked, and is the same on a
// name already taken when the server is left to choose the port.
func TestMaskedKeyAddsAReceiverOnlyWithAProfileAPersonChose(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t) // alpha in force on "deid"; beta and gamma stored, untried
	lenient := basicDocument()
	lenient.Rules = []*v1.ProfileRule{{Name: "keep-accession", Reason: "kept for the study",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "AccessionNumber"}},
		Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}}}
	// The base keeps what the masked key's own version keeps, so that
	// version passes the base's check and only who chose it is judged.
	storeVersion(t, f.env, "base", lenient)
	f.setSetting(tenantScope("lab1"), settings.DeidBaseProfile, "base@1")
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	if o := call(f.as(masked).profiles.CreateProfileVersion, &v1.CreateProfileVersionRequest{Tenant: "lab1", Name: "lenient", Document: lenient, Note: "n"}); o.err != nil {
		t.Fatalf("the masked key stores a profile version: %v", o.err)
	}
	recordTrial(t, f, "deid", "gamma", 3, 0)
	recordTrial(t, f, "deid", "beta", 3, 1)
	with := func(name, profile string, port int32) func(clients) outcome {
		r := dimseReceiver(name, "main", port)
		r.Deidentification = &v1.Receiver_Profile{Profile: profileRef(profile)}
		return createReceiver("lab1", r)
	}
	refused := &wantAudit{outcome: master.OutcomeRefused, tenant: "lab1", details: map[string]string{access.DetailMasked: "true"}}
	const why = "a masked key may add a receiver only with"
	f.run(t, []tcase{
		{name: "its own version, untried", as: masked, call: with("new1", "lenient", 11122),
			code: connect.CodePermissionDenied, msg: why, audit: refused},
		{name: "a version whose trial held files", as: masked, call: with("new2", "beta", 11123),
			code: connect.CodePermissionDenied, msg: why},
		{name: "the tenant's base profile", as: masked, call: with("new3", "base", 11124)},
		// A name already taken, with no port: the masked key is refused,
		// and recorded, as on a free name, never told the name is taken.
		{name: "its own version, on a name taken and no port", as: masked, call: with("new3", "lenient", 0),
			code: connect.CodePermissionDenied, msg: why, audit: refused},
		{name: "a version another receiver runs", as: masked, call: with("new4", "alpha", 11125)},
		{name: "a version a person's trial passed", as: masked, call: with("new5", "gamma", 11126)},
		{name: "its own version, added by a person", as: f.lab1Admin, call: with("new6", "lenient", 11127)},
	})
}
