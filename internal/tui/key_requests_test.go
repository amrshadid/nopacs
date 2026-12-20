// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// requestsSetup is the lab with key requests turned on for it and for a second
// tenant, as an installation's setting turns them on.
func requestsSetup(f *fakeserver.Server) {
	addLab(f)
	f.AddTenant(&v1.Tenant{Name: "lab2", DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE, State: v1.TenantState_TENANT_STATE_READY, CreateTime: timestamp(-24)})
	f.AllowKeyRequests("lab1", "lab2")
}

// askForKey makes a request as a person without a key does, with a hash of its
// own, and returns the request's id.
func askForKey(t *testing.T, r *rig, n byte, tenant string, role v1.Role, holder, why string, masked bool) string {
	t.Helper()
	res, err := r.m.c.client.Access.RequestKey(context.Background(), &v1.RequestKeyRequest{
		Tenant: tenant, Role: role, Holder: holder, Justification: why, Masked: masked, Hash: bytes.Repeat([]byte{n}, 32)})
	if err != nil {
		t.Fatalf("asking for a key: %v", err)
	}
	return res.GetId()
}

// openRequests opens the panel of pending requests from the home screen: the
// keys, then the action of the panel.
func openRequests(r *rig) {
	r.t.Helper()
	r.key("2")
	r.chooseAction("p")
	r.expect("Key requests")
}

// requestOf finds the request the fake holds by its id.
func requestOf(t *testing.T, r *rig, id string) *v1.KeyRequest {
	t.Helper()
	for _, q := range r.fake.KeyRequests() {
		if q.GetId() == id {
			return q
		}
	}
	t.Fatalf("the server holds no request %s", id)
	return nil
}

// TestPendingRequestsAreListedWithTheAskersWordsAsClaims guards the panel: each
// pending request is a row with its id, tenant, role asked, whether it is
// masked, the holder and reason the asker wrote, marked as claims, and how long
// ago it was asked; a control character the asker typed is drawn replaced, and
// the selected request is shown whole with the address the server saw.
func TestPendingRequestsAreListedWithTheAskersWordsAsClaims(t *testing.T) {
	r := newRig(t, 160, 40, requestsSetup)
	first := askForKey(t, r, 1, "lab1", v1.Role_ROLE_OPERATOR, "Dr Example", "reading the MR series of study 17", false)
	second := askForKey(t, r, 2, "lab2", v1.Role_ROLE_READER, "review agent\x1b[31m", "an outside model", true)
	openRequests(r)
	r.expect("Key requests  [2 rows]", "ID", "TENANT", "ROLE", "MASKED", "HOLDER (CLAIMED)", "WHY (CLAIMED)", "ASKED",
		first, second, "lab1", "operator", "Dr Example", "reading the MR series of study 17", "review agent", "just now",
		"(the asker's claim)", "127.0.0.1 (the address the server saw)", "$ nopacs key requests")
	r.refuse("\x1b[31m")
	for _, line := range r.lines() {
		if strings.Contains(line, second) {
			if !strings.Contains(line, "reader") || !strings.Contains(line, "yes") {
				t.Errorf("the masked reader request is not a row of its own: %q", line)
			}
			if strings.Index(line, "lab2") > strings.Index(line, "reader") {
				t.Errorf("the columns are not in order: %q", line)
			}
		}
	}
}

// TestPanelOfRequestsShowsAtSmallSize guards the panel at 80 by 24: the rows
// are still there with the id and tenant, and the screen says what it is for.
func TestPanelOfRequestsShowsAtSmallSize(t *testing.T) {
	r := newRig(t, 80, 24, requestsSetup)
	id := askForKey(t, r, 1, "lab1", v1.Role_ROLE_READER, "Dr Example", "reading", false)
	openRequests(r)
	r.expect(id, "lab1", "Requests from people who hold no key")
	t.Log("\n" + r.screen())
}

// TestEmptyPanelSaysWhatARequestIsAndHowOneIsMade guards the empty panel: it
// says what a request is and the command that makes one, never a bare empty
// table.
func TestEmptyPanelSaysWhatARequestIsAndHowOneIsMade(t *testing.T) {
	r := newRig(t, 100, 30, requestsSetup)
	openRequests(r)
	r.expect("Key requests  [0 rows]")
	r.expectJoined("no key request is waiting", "a person who holds no key asks for one", "nopacs key request --server URL --tenant TENANT --role ROLE --holder TEXT")
}

// TestPanelOfRequestsIsOfferedOnlyToACallerWhoMayListThem guards who sees the
// place: an administrator of the installation with a plain key is offered it
// on the keys, and a masked key is not, since approving is a person's decision.
func TestPanelOfRequestsIsOfferedOnlyToACallerWhoMayListThem(t *testing.T) {
	plain := newKeyRig(t, 120, 40, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, requestsSetup)
	plain.key("2")
	if got := keyRequestsAction(plain.m.c); len(got) != 1 || got[0].key != "p" {
		t.Fatalf("an administrator with a plain key is not offered the panel: %v", got)
	}
	plain.chooseAction("p")
	plain.expect("Key requests")

	masked := newKeyRig(t, 120, 40, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(requestsSetup))
	masked.key("2")
	if got := keyRequestsAction(masked.m.c); len(got) != 0 {
		t.Fatalf("a masked key is offered the panel: %v", got)
	}
	for _, a := range masked.m.top().(listScreen).rowActions() {
		if a.key == "p" {
			t.Errorf("a masked key is offered %q %s on the keys", a.key, a.help)
		}
	}
	helpOf(masked, "Keys")
	masked.refuse("pending key requests")
}

// TestApprovingARequestSendsTheChoicesAndWarnsOfAnUnmaskedKey guards the
// approval: the form shows the request with the asker's words as claims and
// the warning that an unmasked key sees original patient values; the role, the
// life and the masked flag are picked and sent with the typed code; a summary
// comes first and sends nothing; a wrong code is refused on the summary with
// the server's reason and the form keeps what was typed; the result names the
// key and the next step, and the approved request leaves the panel.
func TestApprovingARequestSendsTheChoicesAndWarnsOfAnUnmaskedKey(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, requestsSetup)
		id := askForKey(t, r, 1, "lab1", v1.Role_ROLE_OPERATOR, "Dr Example", "reading the MR series", false)
		openRequests(r)
		r.chooseAction("y")
		r.expectJoined("Approve key request "+id, "this key will see original patient values", "$ nopacs key approve "+id+" --code CODE --role operator")
		r.pick(lblKeyRole, "reader")
		r.pick(lblKeyExpires, "30 days: until 2026-12-17, in 30 days")
		r.put(lblRequestCode, "WRONG")
		r.submit()
		r.expect("Nothing is approved yet", "reader on lab1", "warning: this key will see original patient values")
		if got := r.calls("ApproveKeyRequest"); got != 0 {
			t.Fatalf("%d ApproveKeyRequest calls before the summary was chosen", got)
		}
		r.key("enter")
		r.expect("the code does not match")
		r.key("esc")
		r.expect("Approve key request "+id, "WRONG")
		r.replace(lblRequestCode, "bcdf-ghjk")
		r.submit()
		r.key("enter")
		r.expect("Approved: key "+id, "Role: reader on lab1", "Masked: no", "nopacs key request status", "nopacs grant list "+id)
		var req v1.ApproveKeyRequestRequest
		lastRequest(t, r, "ApproveKeyRequest", &req)
		if req.GetId() != id || req.GetCode() != "bcdf-ghjk" || req.GetRole() != v1.Role_ROLE_READER || req.GetMasked() || req.GetHolder() != "" ||
			req.GetExpireAfter().AsDuration() != 30*24*time.Hour {
			t.Errorf("the approval sent is not what was chosen: %v", &req)
		}
		if got := requestOf(t, r, id).GetState(); got != v1.KeyRequestState_KEY_REQUEST_STATE_APPROVED {
			t.Errorf("the request is %v, not approved", got)
		}
		r.key("enter")
		r.expect("Key requests  [0 rows]", "approved")
	})
}

// TestApprovingMaskedKeepsOrAddsTheMask guards the masked flag of an approval:
// a request that asked for a masked key can only be approved masked and shows
// no warning; an unmasked request made masked loses the warning, sends the flag
// and a changed holder, and the command shown says so.
func TestApprovingMaskedKeepsOrAddsTheMask(t *testing.T) {
	r := newRig(t, 140, 50, requestsSetup)
	plain := askForKey(t, r, 1, "lab1", v1.Role_ROLE_READER, "Dr Example", "", false)
	asked := askForKey(t, r, 2, "lab1", v1.Role_ROLE_READER, "review agent", "", true)
	openRequests(r)
	r.chooseAction("y")
	r.expectJoined("Approve key request " + plain)
	r.pick(lblKeyMasked, maskedChoices[1])
	r.refuse("this key will see original patient values")
	r.replace(lblKeyHolder, "an outside model")
	r.expect("--masked", "--holder 'an outside model'")
	r.put(lblRequestCode, "BCDFGHJK")
	r.submit()
	r.expect("masked: for an outside model or tool", "key for an outside model")
	r.refuse("warning:")
	r.key("enter")
	r.expect("Masked: yes")
	var req v1.ApproveKeyRequestRequest
	lastRequest(t, r, "ApproveKeyRequest", &req)
	if req.GetId() != plain || !req.GetMasked() || req.GetHolder() != "an outside model" || req.GetExpireAfter() != nil {
		t.Errorf("the approval sent is not what was chosen: %v", &req)
	}
	r.key("enter")

	r.chooseAction("y")
	r.expectJoined("Approve key request " + asked)
	r.refuse("this key will see original patient values")
	f := r.formOnTop()
	if got := f.fields[f.index(lblKeyMasked)].choices; len(got) != 1 || got[0] != maskedAsked {
		t.Errorf("a request that asked for a masked key offers %v", got)
	}
	r.refuse("--masked")
}

// TestRefusingARequestAsksForAReasonThenConfirms guards the refusal of one
// request: a reason is required, a summary shows the reason the asker will be
// shown and sends nothing, and the request, now refused with that reason,
// leaves the panel.
func TestRefusingARequestAsksForAReasonThenConfirms(t *testing.T) {
	r := newRig(t, 120, 40, requestsSetup)
	id := askForKey(t, r, 1, "lab1", v1.Role_ROLE_READER, "Dr Example", "reading", false)
	other := askForKey(t, r, 2, "lab1", v1.Role_ROLE_READER, "Ms Other", "reading", false)
	openRequests(r)
	r.chooseAction("f")
	r.expectJoined("Refuse key request "+id, "$ nopacs key refuse "+id+" --reason TEXT")
	r.submit()
	r.expect("say why")
	r.put(lblRequestReason, "ask your lab manager for a reader key on lab2")
	r.submit()
	r.expect("Nothing is refused yet", "Reason the asker will be shown: ask your lab manager")
	if got := r.calls("RefuseKeyRequest"); got != 0 {
		t.Fatalf("%d RefuseKeyRequest calls before the summary was chosen", got)
	}
	r.key("enter")
	r.expect("Refused key request " + id)
	var req v1.RefuseKeyRequestRequest
	lastRequest(t, r, "RefuseKeyRequest", &req)
	if req.GetId() != id || req.GetAllPending() || req.GetReason() != "ask your lab manager for a reader key on lab2" {
		t.Errorf("the refusal sent is not what was typed: %v", &req)
	}
	if got := requestOf(t, r, id); got.GetState() != v1.KeyRequestState_KEY_REQUEST_STATE_REFUSED || got.GetReason() == "" {
		t.Errorf("the request is %v with reason %q", got.GetState(), got.GetReason())
	}
	if got := requestOf(t, r, other).GetState(); got != v1.KeyRequestState_KEY_REQUEST_STATE_PENDING {
		t.Errorf("the other request is %v, not pending", got)
	}
	r.key("enter")
	r.expect("Key requests  [1 row]", other)
}

// TestRefusingEveryPendingRequestSaysHowManyAndMayBeOneTenants guards the
// refusal of all: the summary says how many requests will be refused, for every
// tenant or for the one picked; a tenant with none waiting is refused on the
// form before any refusal is sent; the refusal names all_pending and the
// tenant, and requests on other tenants stay pending.
func TestRefusingEveryPendingRequestSaysHowManyAndMayBeOneTenants(t *testing.T) {
	r := newRig(t, 120, 40, requestsSetup)
	askForKey(t, r, 1, "lab1", v1.Role_ROLE_READER, "A", "x", false)
	askForKey(t, r, 2, "lab1", v1.Role_ROLE_READER, "B", "x", false)
	late := askForKey(t, r, 3, "lab2", v1.Role_ROLE_READER, "C", "x", false)
	openRequests(r)
	r.chooseAction("F")
	r.expect("Refuse every pending key request", "$ nopacs key refuse --all-pending --reason TEXT")
	r.put(lblRequestReason, "requests are closed for now")
	r.submit()
	r.expect("3 pending key requests will be refused", "Reason every asker will be shown: requests are closed for now")
	r.key("down", "enter")
	r.expect("Refuse every pending key request")
	r.choose(lblRequestTenant, "lab1")
	r.expect("--all-pending --tenant lab1")
	r.submit()
	r.expect("2 pending key requests for tenant lab1 will be refused")
	if got := r.calls("RefuseKeyRequest"); got != 0 {
		t.Fatalf("%d RefuseKeyRequest calls before the summary was chosen", got)
	}
	r.key("enter")
	r.expect("Refused 2 pending key requests.")
	var req v1.RefuseKeyRequestRequest
	lastRequest(t, r, "RefuseKeyRequest", &req)
	if !req.GetAllPending() || req.GetTenant() != "lab1" || req.GetId() != "" || req.GetReason() != "requests are closed for now" {
		t.Errorf("the refusal sent is not what was chosen: %v", &req)
	}
	if got := requestOf(t, r, late).GetState(); got != v1.KeyRequestState_KEY_REQUEST_STATE_PENDING {
		t.Errorf("the request on lab2 is %v, not pending", got)
	}
	r.key("enter")
	r.expect("Key requests  [1 row]", late)

	r.chooseAction("F")
	r.choose(lblRequestTenant, "lab1")
	r.put(lblRequestReason, "again")
	r.submit()
	r.expect("no key request is pending for tenant lab1")
	if got := r.calls("RefuseKeyRequest"); got != 1 {
		t.Errorf("%d RefuseKeyRequest calls, want the one already made", got)
	}
}
