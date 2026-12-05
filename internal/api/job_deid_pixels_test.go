// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestAPixelRerunIsAnAdminsAndNamesNoVersion guards the pixel re-run's job:
// it rewrites archived images, so an operator and a masked key are refused
// it, a validate_only request by the access check as well; it judges each instance under the version it records, so one naming a
// version is invalid; it needs its reason; and an admin's, with a reason and
// no version, is made and answered in its mode.
func TestAPixelRerunIsAnAdminsAndNamesNoVersion(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	operator, _ := f.key(f.onTenant("lab1", master.RoleOperator))
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	mk := func(dj *v1.DeidJob) *v1.CreateJobRequest {
		dj.Mode = v1.DeidJobMode_DEID_JOB_MODE_RERUN_PIXELS
		return &v1.CreateJobRequest{Tenant: "lab1", Kind: &v1.CreateJobRequest_Deid{Deid: dj}}
	}
	for who, c := range map[string]caller{"operator": operator, "masked admin": masked} {
		if o := call(f.as(c).jobs.CreateJob, mk(&v1.DeidJob{Reason: "a template was widened"})); o.code() != connect.CodePermissionDenied {
			t.Errorf("%s: %v, want permission denied", who, o.err)
		}
	}
	// The access check refuses it before the handler, so a validate_only
	// request, which writes nothing and reaches no transaction's guard, is
	// refused to an operator too.
	preview := mk(&v1.DeidJob{Reason: "a template was widened"})
	preview.ValidateOnly = true
	if o := call(f.as(operator).jobs.CreateJob, preview); o.code() != connect.CodePermissionDenied {
		t.Errorf("an operator's validate_only pixel re-run: %v, want permission denied", o.err)
	}
	admin := f.as(f.lab1Admin).jobs
	if o := call(admin.CreateJob, mk(&v1.DeidJob{Profile: "alpha", Reason: "x"})); o.code() != connect.CodeInvalidArgument || !strings.Contains(o.err.Error(), "deid.profile") {
		t.Errorf("a pixel re-run naming a profile: %v", o.err)
	}
	if o := call(admin.CreateJob, mk(&v1.DeidJob{})); o.code() != connect.CodeInvalidArgument || !strings.Contains(o.err.Error(), "reason") {
		t.Errorf("a pixel re-run with no reason: %v", o.err)
	}
	o := call(admin.CreateJob, mk(&v1.DeidJob{Reason: "a template was widened"}))
	if o.err != nil {
		t.Fatalf("an admin's pixel re-run: %v", o.err)
	}
	res, _ := o.res.(*v1.CreateJobResponse)
	if got := res.GetJob().GetDeid(); got.GetMode() != v1.DeidJobMode_DEID_JOB_MODE_RERUN_PIXELS || got.GetProfile() != "" {
		t.Errorf("the pixel re-run made: %v", got)
	}
}
