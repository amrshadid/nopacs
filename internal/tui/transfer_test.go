// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// transferSetup is three tenants and, in the first, a catalog: two to
// transfer into, so the form never picks the target for the person.
func transferSetup(f *fakeserver.Server) {
	catalogSetup(f)
	f.AddTenant(&v1.Tenant{Name: "t002", DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE, State: v1.TenantState_TENANT_STATE_READY, CreateTime: timestamp(-4)})
	f.AddTenant(&v1.Tenant{Name: "t001", DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE, State: v1.TenantState_TENANT_STATE_READY, CreateTime: timestamp(-5)})
}

// TestTransferCopyShowsItsPreviewThenItsStepsAndOutcomes guards a copy: the form
// asks the source, the target tenant, a reason and the move choice; the preview
// says what it covers and whether the receiver de-identifies; the confirmation is a
// word; and the transfer is shown with its step and how many instances are in each
// state, and listed. The preview and the transfer both say that topics are
// carried and dataset snapshots are not.
func TestTransferCopyShowsItsPreviewThenItsStepsAndOutcomes(t *testing.T) {
	r := newRig(t, 120, 40, transferSetup)
	r.key("enter", "enter", "y")
	r.expect("Transfers of t000", "no transfer yet")
	r.key("n")
	r.expect("Transfer data out of t000", "Needs admin on this tenant and writer on the target")
	creates := r.calls("CreateTransfer")
	// No target tenant: refused before anything is sent.
	r.fillTransfer("pat-a/stu-1", "", "study belongs to the trial")
	r.submit()
	r.expect("pick the tenant to transfer into")
	if r.calls("CreateTransfer") != creates {
		t.Fatalf("a preview was asked for with no target tenant")
	}
	r.choose("To tenant", "t001")
	r.submit()
	if r.calls("CreateTransfer") != creates+1 {
		t.Fatalf("CreateTransfer was called %d times for the preview", r.calls("CreateTransfer")-creates)
	}
	r.expect("Transfer pat-a/stu-1 to t001", "─ Transfer ", "─ Size ", "─ Receiver ")
	r.expectRow("Transfers", "pat-a/stu-1 as a copy to t001")
	r.expectRow("Instances", "3")
	r.expectRow("Through the receiver", "xfer")
	r.expectRow("The receiver de-identifies", "no: archived as received")
	r.expectRow("Instances it would refuse", "0")
	r.expectRow("Topics", "carried: the target's rows get the topics")
	r.expectRow("Snapshots", "not carried")

	r.key("c")
	r.expect("This copies 3 instances into t001")
	r.key("enter")
	r.expect("choose yes to start the copy")
	if r.calls("CreateTransfer") != creates+1 {
		t.Fatalf("a copy was started without the word")
	}
	r.key("right", "enter")
	if r.calls("CreateTransfer") != creates+2 {
		t.Fatalf("the copy was not started")
	}
	r.expect("Transfer job_1", "─ Progress ", "─ Transfer ", "refresh")
	r.expectRow("What", "pat-a/stu-1")
	r.expectRow("As a", "copy")
	r.expectRow("To tenant", "t001")
	r.expectRow("Through", "xfer")
	r.expectRow("Topics", "carried: the target's rows get the topics")
	r.expectRow("Snapshots", "not carried")
	r.expectRow("Step", "○ listing")
	r.expectWhole("0 of 0 instances found in the target")
	r.expectRow("Failed", "0")

	// The list shows it, and a second transfer of the same patient is refused with
	// the server's reason on the form.
	r.key("esc")
	r.expect("Transfers of t000", "job_1", "pat-a/stu-1", "copy", "t001", "listing", "0/3")
	r.key("n")
	r.fillTransfer("pat-a", "t001", "again")
	r.submit()
	r.key("c", "right", "enter")
	r.expect("a transfer of this patient has not ended; one runs at a time", "This copies 3 instances")
	// Opening a row shows its steps.
	r.key("esc", "esc")
	r.key("enter")
	r.expect("Transfer job_1")
	r.expectRow("Waiting", "0 not yet copied")
}

// TestTransferMoveNeedsTheTenantNameTyped guards a move: it deletes the source, so
// its confirmation needs the source tenant's name typed, and the screen says what
// it will delete.
func TestTransferMoveNeedsTheTenantNameTyped(t *testing.T) {
	r := newRig(t, 120, 40, transferSetup)
	r.key("enter", "enter", "c", "T")
	r.expect("Transfer data out of t000", "pat-a")
	r.choose("To tenant", "t001")
	r.put("Reason", "consent moved to the other trial")
	r.pick("Move", "yes")
	r.submit()
	r.expect("pat-a as a move to t001")
	r.key("c")
	r.expect("moves 3 instances into t001 and deletes them from t000")
	creates := r.calls("CreateTransfer")
	r.key("enter")
	r.expect("not done: type t000 exactly")
	if r.calls("CreateTransfer") != creates {
		t.Fatalf("a move was started with the tenant's name not typed")
	}
	r.typeText("t000")
	r.key("enter")
	r.expect("Transfer job_1")
	r.expectRow("As a", "move")
	r.expectRow("To tenant", "t001")
	r.expectRow("Source", "deleted once every instance is confirmed")
}

// TestTransferRefusedToAMaskedKeyShowsItsReason guards a masked key's transfer:
// the server refuses where data goes, and the form says why.
func TestTransferRefusedToAMaskedKeyShowsItsReason(t *testing.T) {
	r := newRig(t, 120, 40, transferSetup)
	r.fake.SetCallerMasked(true)
	r.key("enter", "enter", "y", "n")
	r.fillTransfer("pat-a", "t001", "study belongs to the trial")
	r.submit()
	r.expect("a masked key may not choose where archived data goes; a person does", "Transfer data out of t000")
}

// TestTransferKeysFollowTheRoleAndTheMask guards who is offered the transfer
// screens: a reader none, an operator the list and not the key that starts one, an
// admin both, a masked key the list only.
func TestTransferKeysFollowTheRoleAndTheMask(t *testing.T) {
	list := func(grants []keyGrant, setup func(*fakeserver.Server)) *rig {
		r := openKeyTenant(t, grants, setup)
		r.key("y")
		r.expect("Transfers of t000")
		helpOf(r, "Transfers of t000")
		return r
	}
	r := list([]keyGrant{{tenant: "t000", role: v1.Role_ROLE_OPERATOR}}, transferSetup)
	r.refuse("n  new")
	r = list([]keyGrant{{tenant: "t000", role: v1.Role_ROLE_ADMIN}}, transferSetup)
	r.expect("new")
	r = list([]keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(transferSetup))
	r.refuse("n  new")
}
