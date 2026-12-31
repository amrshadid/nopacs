// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// TestEveryProfileCallSaysReportTextStays guards the warning of a version
// that takes the Clean Structured Content Option without the basic profile
// over the API: ValidateProfile and CreateProfileVersion answer it among
// their warnings, and the version is stored; DescribeProfile says it first
// among its notes, of the stored version too.
func TestEveryProfileCallSaysReportTextStays(t *testing.T) {
	f := newFixture(t)
	doc := &v1.ProfileDocument{Bases: []string{profile.AnnexE("clean-structured-content")}}
	warned := func(call string, ws []*v1.ProfileProblem) {
		if len(ws) != 1 || ws[0].GetCode() != "keeps_report_text" || ws[0].GetField() != "bases" {
			t.Errorf("%s warned %v", call, ws)
		}
	}
	f.run(t, []tcase{
		{name: "validate", as: f.lab1Operator, call: func(c clients) outcome {
			return call(c.profiles.ValidateProfile, &v1.ValidateProfileRequest{Tenant: "lab1", Document: doc})
		}, check: func(t *testing.T, o outcome) {
			warned("validate", o.res.(*v1.ValidateProfileResponse).GetWarnings())
		}},
		{name: "create", as: f.lab1Admin, call: createVersion("reports", doc, nil), check: func(t *testing.T, o outcome) {
			res := o.res.(*v1.CreateProfileVersionResponse)
			if !res.GetCreated() {
				t.Error("a warned document was not stored")
			}
			warned("create", res.GetWarnings())
		}},
		{name: "describe", as: f.lab1Operator, call: func(c clients) outcome {
			return call(c.profiles.DescribeProfile, &v1.DescribeProfileRequest{Tenant: "lab1", Profile: storedVersion("reports", 1)})
		}, check: func(t *testing.T, o outcome) {
			notes := o.res.(*v1.DescribeProfileResponse).GetNotes()
			if len(notes) == 0 || !strings.HasPrefix(notes[0], "Warning: the text typed into a structured report stays") {
				t.Errorf("notes %q", notes)
			}
		}},
	})
}
