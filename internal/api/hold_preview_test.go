// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestPlaceHoldValidateOnly guards PlaceHold with validate_only: it answers
// what the target covers (series, instances and bytes, equal to what the
// catalog reads for the patient, and the whole tenant's for whole_tenant)
// without placing a hold; a patient the tenant does not hold is not found, a
// reader is refused as a placing is, and the request's entry says it only
// validated.
func TestPlaceHoldValidateOnly(t *testing.T) {
	t.Parallel()
	c := newCorrectionArchive(t)
	validate := func(target *v1.HoldTarget) func(clients) outcome {
		return func(cl clients) outcome {
			return call(cl.retention.PlaceHold, &v1.PlaceHoldRequest{Tenant: "lab1", Target: target, Reason: "litigation", ValidateOnly: true,
				IdempotencyKey: "preview-1"})
		}
	}
	get := mustCall[*v1.GetPatientResponse](t, "patient", call(c.as(c.lab1Reader).catalog.GetPatient, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: c.patient}))
	other := mustCall[*v1.GetPatientResponse](t, "other patient", call(c.as(c.lab1Reader).catalog.GetPatient, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: c.other}))
	c.run(t, []tcase{
		{name: "a reader", as: c.lab1Reader, call: validate(&v1.HoldTarget{PatientLabel: c.patient}), code: connect.CodePermissionDenied},
		{name: "a patient not held", as: c.lab1Admin, call: validate(&v1.HoldTarget{PatientLabel: "pat-none"}), code: connect.CodeNotFound},
		{name: "a patient", as: c.lab1Admin, call: validate(&v1.HoldTarget{PatientLabel: c.patient}),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "target": c.patient}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.PlaceHoldResponse)
				p := res.GetPreview()
				if res.GetHold() != nil || p.GetSeries() < 1 || p.GetInstances() != get.GetPatient().GetInstanceCount() || p.GetBytes() != get.GetPatient().GetSizeBytes() || p.GetBytes() == 0 {
					t.Errorf("preview %v, hold %v; the catalog reads %v", p, res.GetHold(), get.GetPatient())
				}
			}},
		{name: "the whole tenant", as: c.lab1Admin, call: validate(&v1.HoldTarget{WholeTenant: true}),
			check: func(t *testing.T, o outcome) {
				p := o.res.(*v1.PlaceHoldResponse).GetPreview()
				if want := get.GetPatient().GetInstanceCount() + other.GetPatient().GetInstanceCount(); p.GetInstances() != want || p.GetSeries() < 2 {
					t.Errorf("the whole tenant's preview is %v, want %d instances", p, want)
				}
				if want := get.GetPatient().GetSizeBytes() + other.GetPatient().GetSizeBytes(); p.GetBytes() != want {
					t.Errorf("the whole tenant's preview holds %d bytes, want %d", p.GetBytes(), want)
				}
			}},
		{name: "nothing was placed", as: c.lab1Admin, call: func(cl clients) outcome {
			return call(cl.retention.ListHolds, &v1.ListHoldsRequest{Tenant: "lab1"})
		}, check: func(t *testing.T, o outcome) {
			if n := len(o.res.(*v1.ListHoldsResponse).GetHolds()); n != 0 {
				t.Errorf("%d holds after previews only", n)
			}
		}},
		{name: "the key was not claimed: the same key places a hold", as: c.lab1Admin,
			call: func(cl clients) outcome {
				return call(cl.retention.PlaceHold, &v1.PlaceHoldRequest{Tenant: "lab1", Target: &v1.HoldTarget{PatientLabel: c.patient}, Reason: "litigation", IdempotencyKey: "preview-1"})
			}, check: func(t *testing.T, o outcome) {
				if res := o.res.(*v1.PlaceHoldResponse); res.GetHold().GetId() == "" || res.GetPreview() != nil {
					t.Errorf("the real placing answered %v", res)
				}
			}},
	})
}
