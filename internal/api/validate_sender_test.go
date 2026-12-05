// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// passedSteps and rejectedSteps are what the part of the server that sends
// answers a test of a DIMSE peer that answers, and of one that rejects the
// association (an AE title it does not know).
var (
	passedSteps = []api.SenderTestResult{
		{Step: api.SenderTestStep("resolve"), Outcome: api.TestPassed, Duration: time.Millisecond},
		{Step: api.SenderTestStep("associate"), Outcome: api.TestPassed, Duration: time.Millisecond},
		{Step: api.SenderTestStep("request"), Outcome: api.TestPassed, Duration: time.Millisecond},
	}
	rejectedSteps = []api.SenderTestResult{
		{Step: api.SenderTestStep("resolve"), Outcome: api.TestPassed, Duration: time.Millisecond},
		{Step: api.SenderTestStep("associate"), Outcome: api.TestFailed, Fault: tenant.SenderFaultRejected, Detail: "called AE title not recognized"},
		{Step: api.SenderTestStep("request"), Outcome: api.TestSkipped},
	}
)

// TestCreateSenderValidateOnly guards CreateSender with validate_only: the
// sender as given (not a stored one) is handed to the test, its credential
// sealed for it; a peer that answers is answered passed and one that
// rejects the association failed with its detail, neither an error; the
// entry says validate_only and passed; nothing is saved; a destination the
// installation does not list and a name the tenant holds are refused as
// the add refuses them, the second by the store's own check; an operator
// and a masked admin are refused as for the add.
func TestCreateSenderValidateOnly(t *testing.T) {
	t.Parallel()
	f := newSenderFixture(t)
	fake := f.sending()
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	mustCall[*v1.CreateSenderResponse](t, "add", createSender("lab1", dimseTo("held", "pacs.lab.example", 104))(f.as(f.lab1Admin)))
	validate := func(s *v1.Sender) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.senders.CreateSender, &v1.CreateSenderRequest{Tenant: "lab1", Sender: s, ValidateOnly: true})
		}
	}
	fake.results = passedSteps
	f.run(t, []tcase{
		{name: "operator", as: f.lab1Operator, call: validate(dimseTo("pacs", "pacs.lab.example", 104)), code: connect.CodePermissionDenied},
		{name: "masked admin", as: masked, call: validate(dimseTo("pacs", "pacs.lab.example", 104)), code: connect.CodePermissionDenied, audit: maskedRefusal()},
		{name: "not a destination", as: f.lab1Admin, call: validate(dimseTo("pacs", "elsewhere.example", 104)), code: connect.CodeFailedPrecondition, msg: "sender.destinations"},
		{name: "a name held", as: f.lab1Admin, call: validate(dimseTo("held", "pacs.lab.example", 104)), code: connect.CodeAlreadyExists},
		{name: "good", as: f.lab1Admin, call: validate(stowTo("web", "https://orthanc.lab.example/dicom-web", v1.StowAuthentication_STOW_AUTHENTICATION_BEARER, "", "token-xyz")),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "passed": "true", "type": "stow"}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.CreateSenderResponse)
				if !res.GetTest().GetPassed() || len(res.GetTest().GetResults()) != 3 || res.GetSender().GetName() != "web" || res.GetSender().GetHealth() != nil {
					t.Errorf("answered %v", res)
				}
				got := fake.tested()
				if len(got) != 1 || got[0].Name != "web" || got[0].STOW.URL != "https://orthanc.lab.example/dicom-web" {
					t.Fatalf("tested %+v", got)
				}
				if s := got[0].STOW.SealedCredential; len(s) == 0 || string(s) == "token-xyz" {
					t.Errorf("the credential tested is %q, want it sealed", s)
				}
			}},
		{name: "not saved", as: f.lab1Admin, call: getSender("web"), code: connect.CodeNotFound},
	})
	fake.results = rejectedSteps
	f.run(t, []tcase{{name: "a wrong AE title", as: f.lab1Admin, call: validate(dimseTo("pacs", "pacs.lab.example", 104)),
		audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "passed": "false"}},
		check: func(t *testing.T, o outcome) {
			res := o.res.(*v1.CreateSenderResponse)
			r := res.GetTest().GetResults()
			if res.GetTest().GetPassed() || len(r) != 3 || r[1].GetOutcome() != v1.SenderTestOutcome_SENDER_TEST_OUTCOME_FAILED ||
				r[1].GetFault() != v1.SenderFault_SENDER_FAULT_REJECTED || r[1].GetDetail() != "called AE title not recognized" {
				t.Errorf("answered %v", res.GetTest())
			}
		}}})
	if n := fake.changes(); n != 1 {
		t.Errorf("the part of the server that sends was told of %d changes, want only the one real add", n)
	}
}

// TestUpdateSenderValidateOnly guards UpdateSender with validate_only: the
// sender as the change would leave it is tested (the new port), with the
// credential it holds when the change gives none, and the stored sender
// is unchanged after.
func TestUpdateSenderValidateOnly(t *testing.T) {
	t.Parallel()
	f := newSenderFixture(t)
	fake := f.sending()
	fake.results = passedSteps
	mustCall[*v1.CreateSenderResponse](t, "add", createSender("lab1", stowTo("web", "https://orthanc.lab.example/dicom-web",
		v1.StowAuthentication_STOW_AUTHENTICATION_BEARER, "", "token-xyz"))(f.as(f.lab1Admin)))
	mustCall[*v1.CreateSenderResponse](t, "add", createSender("lab1", dimseTo("pacs", "pacs.lab.example", 104))(f.as(f.lab1Admin)))
	set := func(s *v1.Sender, paths ...string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.senders.UpdateSender, &v1.UpdateSenderRequest{Tenant: "lab1", Sender: s, UpdateMask: mask(paths...), ValidateOnly: true})
		}
	}
	f.run(t, []tcase{
		{name: "a port not allowed", as: f.lab1Admin, call: set(dimseTo("pacs", "", 4242), "dimse.port"), code: connect.CodeFailedPrecondition},
		{name: "a new port", as: f.lab1Admin, call: set(dimseTo("pacs", "", 11112), "dimse.port"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"validate_only": "true", "passed": "true"}},
			check: func(t *testing.T, o outcome) {
				got := fake.tested()
				if len(got) != 1 || got[0].DIMSE.Port != 11112 || got[0].DIMSE.Host != "pacs.lab.example" {
					t.Errorf("tested %+v", got)
				}
			}},
		{name: "a stow sender's associations", as: f.lab1Admin, call: set(&v1.Sender{Name: "web", MaxAssociations: 2}, "max_associations"),
			check: func(t *testing.T, o outcome) {
				got := fake.tested()
				if len(got) != 2 || len(got[1].STOW.SealedCredential) == 0 {
					t.Errorf("tested %+v without the credential it holds", got)
				}
			}},
		{name: "unchanged", as: f.lab1Admin, call: getSender("pacs"), check: func(t *testing.T, o outcome) {
			if p := o.res.(*v1.GetSenderResponse).GetSender().GetDimse().GetPort(); p != 104 {
				t.Errorf("the port is %d after a test only", p)
			}
		}},
	})
}
