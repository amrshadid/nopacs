// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"slices"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// heldForDefacing holds a file of receiver as defacing holds a short series'
// part (deface_failed, awaiting_series) and returns its id and its key as a
// reception's route keeps a file released undefaced.
func (f *placeFixture) heldForDefacing(t *testing.T, receiver string) (id, key string) {
	t.Helper()
	id = f.heldFile(t, receiver, false)
	q, err := f.pipelineOf("lab1").QuarantinedFile(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	q.ID, q.Incoming = f.newID(), "q/"+q.ID+"-face"
	q.Reason, q.Details = tenant.QuarantineDefaceFailed, map[string]string{"cause": tenant.DefaceCauseAwaiting}
	q.SOPInstanceUID += "1"
	if _, err := f.pipelineOf("lab1").HoldFiles(ctx, []tenant.QuarantinedFile{q}, nil); err != nil {
		t.Fatal(err)
	}
	return q.ID, tenant.UndefacedKey(q.SOPInstanceUID, q.SHA256)
}

// TestReleaseUndefacedIsTheInstallationsChoice guards release_undefaced. A
// held file is archived with its face only by an admin on the
// installation: a tenant's admin is refused as such even with no reason
// given, and an operator, each refusal in the installation's log; a masked
// key with admin on both is refused by the check, in that log too. The
// reason is required; a file held for a reason other than defacing, a file
// through a receiver where it would land again, and a file already
// released plainly are precondition failures. The release that passes
// records its reason and the detail undefaced in the tenant's log, and the
// reception it joined keeps the file's key as released undefaced, which is
// what the pipeline reads to archive it as it came; repeated, it is
// answered as it stands with nothing audited again. Without the check a
// tenant's admin would archive a face the installation required removed.
func TestReleaseUndefacedIsTheInstallationsChoice(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	f.receiving(t)
	storeVersion(t, f.env, "research", basicDocument())
	r := dimseReceiver("deid", "main", 11120)
	r.Deidentification = &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "research", Version: 1}}
	mustCall[*v1.CreateReceiverResponse](t, "add deid", createReceiver("lab1", r)(f.as(local)))
	both, _ := f.key(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	held, key := f.heldForDefacing(t, "scanner1")
	landsAgain, _ := f.heldForDefacing(t, "scanner1")
	other := f.heldFile(t, "scanner1", false)
	plain, _ := f.heldForDefacing(t, "scanner1")
	mustCall[*v1.ReleaseQuarantinedFileResponse](t, "release plainly", call(f.as(both).quarantine.ReleaseQuarantinedFile,
		&v1.ReleaseQuarantinedFileRequest{Tenant: "lab1", Id: plain, Mode: v1.ReleaseMode_RELEASE_MODE_AS_IS}))
	releaseVia := func(id, receiver, reason string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.quarantine.ReleaseQuarantinedFile, &v1.ReleaseQuarantinedFileRequest{Tenant: "lab1", Id: id,
				Mode: v1.ReleaseMode_RELEASE_MODE_AS_IS, Receiver: receiver, Reason: reason, ReleaseUndefaced: true})
		}
	}
	release := func(id, reason string) func(clients) outcome { return releaseVia(id, "", reason) }
	const why = "the face is needed to plan the surgery"
	refused := &wantAudit{outcome: master.OutcomeRefused}
	f.run(t, []tcase{
		{name: "the tenant's admin", as: f.lab1Admin, call: release(held, why), code: connect.CodePermissionDenied, msg: "release_undefaced", audit: refused},
		{name: "the tenant's admin with no reason", as: f.lab1Admin, call: release(held, ""), code: connect.CodePermissionDenied, msg: "release_undefaced",
			audit: refused},
		{name: "an operator", as: f.lab1Operator, call: release(held, why), code: connect.CodePermissionDenied, msg: "release_undefaced", audit: refused},
		{name: "a masked key with admin on both", as: masked, call: release(held, why), code: connect.CodePermissionDenied,
			msg: "a masked key may not decide whether or how identified data enters the archive; a person does", audit: refused},
		{name: "no reason", as: both, call: release(held, ""), code: connect.CodeInvalidArgument, msg: "reason"},
		{name: "a file held for another reason", as: both, call: release(other, why), code: connect.CodeFailedPrecondition, msg: "deface_failed"},
		{name: "a file that would land again", as: both, call: releaseVia(landsAgain, "deid", why), code: connect.CodeFailedPrecondition, msg: "land again"},
		{name: "released undefaced", as: both, call: release(held, why),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: held, reason: why,
				details: map[string]string{"mode": "RELEASE_MODE_AS_IS", "receiver": "scanner1", "undefaced": "true"}},
			check: func(t *testing.T, o outcome) {
				got := o.res.(*v1.ReleaseQuarantinedFileResponse).GetFile()
				if got.GetState() != v1.QuarantineState_QUARANTINE_STATE_RELEASED || got.GetReleaseReason() != why {
					t.Fatalf("%v", got)
				}
				r, _, err := f.pipelineOf("lab1").Reception(ctx, got.GetReleaseReception())
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Contains(r.Route.ReleasedUndefaced, key) {
					t.Errorf("the reception keeps %v released undefaced, want %s", r.Route.ReleasedUndefaced, key)
				}
			}},
		{name: "released undefaced again", as: both, call: release(held, why),
			check: func(t *testing.T, o outcome) {
				// A client asking again after a lost answer is answered as
				// the release stands, and nothing new is audited.
				got := o.res.(*v1.ReleaseQuarantinedFileResponse).GetFile()
				if got.GetState() != v1.QuarantineState_QUARANTINE_STATE_RELEASED || got.GetReleaseReason() != why {
					t.Fatalf("%v", got)
				}
				if entries := entriesOf(f.tenantLog("lab1"), o.requestID); len(entries) != 0 {
					t.Errorf("a repeated release undefaced was audited again: %+v", entries)
				}
			}},
		{name: "a file released plainly", as: both, call: release(plain, why), code: connect.CodeFailedPrecondition, msg: "already released"},
	})
	for _, id := range []string{other, landsAgain} {
		if still, err := f.pipelineOf("lab1").QuarantinedFile(ctx, id); err != nil || still.State != tenant.QuarantineHeld {
			t.Errorf("record %s after a refused release: %s (%v)", id, still.State, err)
		}
	}
}

// TestReleaseUndefacedChecksTheAdminAgainInItsTransaction guards the
// recheck of a release undefaced in the release's own transaction: a key
// that was admin on the installation and on the tenant when the check ran,
// and whose installation grant is lowered to operator before the release
// is written, is refused, the file still held, the refusal in the
// installation's log and nothing in the tenant's. Without undefacedGuard
// the tenant's operator role the release needs still holds, and the file
// is archived with its face.
func TestReleaseUndefacedChecksTheAdminAgainInItsTransaction(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	f.receiving(t)
	held, _ := f.heldForDefacing(t, "scanner1")
	c, id := f.key(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	lower := func() {
		g := onInstallation(master.RoleOperator)
		g.KeyID = id
		if _, err := f.master.SetGrant(ctx, g, f.setupEntry(), master.LocalOperator()); err != nil {
			t.Error(err)
		}
	}
	f.afterCheck.Store(&lower)
	o := call(f.as(c).quarantine.ReleaseQuarantinedFile, &v1.ReleaseQuarantinedFileRequest{Tenant: "lab1", Id: held,
		Mode: v1.ReleaseMode_RELEASE_MODE_AS_IS, Reason: "kept for the study", ReleaseUndefaced: true})
	if o.code() != connect.CodePermissionDenied || o.message() != access.MessageDenied {
		t.Fatalf("a release by a key lowered after the check: %v %q, want permission denied %q", o.code(), o.message(), access.MessageDenied)
	}
	if still, err := f.pipelineOf("lab1").QuarantinedFile(ctx, held); err != nil || still.State != tenant.QuarantineHeld {
		t.Fatalf("the file after the refused release: %s (%v)", still.State, err)
	}
	if got := entriesOf(f.masterLog(), o.requestID); len(got) != 1 || got[0].Outcome != master.OutcomeRefused {
		t.Errorf("the installation's log has %+v, want one refused entry", got)
	}
	f.flush()
	if got := entriesOf(f.tenantLog("lab1"), o.requestID); len(got) != 0 {
		t.Errorf("the tenant's log has %+v, want nothing", got)
	}
}
