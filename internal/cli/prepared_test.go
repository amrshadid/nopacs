// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// The calls of prepared records, as the fake server names them.
const (
	callCreatePreparedStudy = "/nopacs.v1.PreparedService/CreatePreparedStudy"
	callUpdatePreparedStudy = "/nopacs.v1.PreparedService/UpdatePreparedStudy"
	callRemovePreparedStudy = "/nopacs.v1.PreparedService/RemovePreparedStudy"
)

// preparedRig is a rig with tenant lab1.
func preparedRig(t *testing.T) *rig {
	t.Helper()
	r := newNetworkRig(t)
	r.must("tenant", "create", "lab1")
	return r
}

// preparedID is the id of the only prepared study of lab1.
func preparedID(t *testing.T, r *rig) string {
	t.Helper()
	items, _ := document(t, r.must("prepared", "study", "list", "lab1", "--json"))["studies"].([]any)
	if len(items) != 1 {
		t.Fatalf("prepared studies: %v", items)
	}
	id, _ := items[0].(map[string]any)["id"].(string)
	return id
}

// TestPreparedStudyCreatePrintsTheUIDOnce guards "prepared study create": the
// UID the server made is printed with what to do with it, the labels and the
// expiry reach the request, and neither the list nor the record shows it
// again.
func TestPreparedStudyCreatePrintsTheUIDOnce(t *testing.T) {
	r := preparedRig(t)
	made := r.must("prepared", "study", "create", "lab1", "S-001/S-001-MR1", "--expires", "30d")
	t.Log("\n" + made.stdout)
	for _, want := range []string{"under patient S-001", "waiting: no file of it is archived yet", "Study Instance UID  2.25.", "at the modality or in the software that writes the files", "printed once"} {
		if !strings.Contains(made.stdout, want) {
			t.Errorf("create lacks %q:\n%s", want, made.stdout)
		}
	}
	req, _ := r.fake.LastRequest(callCreatePreparedStudy).(*v1.CreatePreparedStudyRequest)
	if req.GetPatientLabel() != "S-001" || req.GetStudyLabel() != "S-001-MR1" || req.GetStudyInstanceUid() != "" ||
		req.GetExpireTime().AsTime().Sub(fixedNow).Hours() != 720 {
		t.Errorf("request: %v", req)
	}
	list := r.must("prepared", "study", "list", "lab1")
	t.Log("\n" + list.stdout)
	for _, out := range []result{list, r.must("prepared", "study", "show", "lab1", preparedID(t, r), "--verbose")} {
		if strings.Contains(out.stdout+out.stderr, "2.25.") || !strings.Contains(out.stdout, "waiting") || !strings.Contains(out.stdout, "made by the server") {
			t.Errorf("a later command: %s%s", out.stdout, out.stderr)
		}
	}
}

// TestPreparedStudyGivenUIDIsNeverPrinted guards a UID a person gives: it
// reaches the request and appears in no output, the verbose and JSON ones and
// a refusal's among them.
func TestPreparedStudyGivenUIDIsNeverPrinted(t *testing.T) {
	const uid = "2.25.99887766554433"
	r := preparedRig(t)
	outs := []result{r.run("prepared", "study", "create", "lab1", "S-001", "--study-uid", uid, "--verbose")}
	if req, _ := r.fake.LastRequest(callCreatePreparedStudy).(*v1.CreatePreparedStudyRequest); req.GetStudyInstanceUid() != uid {
		t.Errorf("request: %v", req)
	}
	if !strings.Contains(outs[0].stdout, "the Study Instance UID you gave") {
		t.Errorf("create: %+v", outs[0])
	}
	outs = append(outs,
		r.run("prepared", "study", "create", "lab1", "S-002", "--study-uid", uid, "--json", "--verbose"),
		r.run("prepared", "study", "create", "lab1", "", "--study-uid", uid, "--verbose"),
		r.run("prepared", "study", "create", "lab1", "S-003", "--study-uid", uid, "--expires", "soon"),
		r.run("prepared", "study", "list", "lab1", "--json"))
	for _, out := range outs {
		if strings.Contains(out.stdout+out.stderr, uid) {
			t.Errorf("the given UID is printed: %+v", out)
		}
	}
}

// TestPreparedStudyUIDFlag guards --study-uid: an empty value, a script's unset
// variable, is refused and sends nothing, and "-" reads the UID from standard
// input, which no output then holds.
func TestPreparedStudyUIDFlag(t *testing.T) {
	const uid = "2.25.556677889900"
	r := preparedRig(t)
	for _, res := range []result{
		r.run("prepared", "study", "create", "lab1", "S-001", "--study-uid", ""),
		typed(r.env, "\n", "prepared", "study", "create", "lab1", "S-001", "--study-uid", "-"),
	} {
		if res.code != 2 || !strings.Contains(res.stderr, "--study-uid") {
			t.Errorf("an empty UID: %+v", res)
		}
	}
	if got := r.fake.LastRequest(callCreatePreparedStudy); got != nil {
		t.Fatalf("sent with an empty UID: %v", got)
	}
	res := typed(r.env, uid+"\n", "prepared", "study", "create", "lab1", "S-001", "--study-uid", "-", "--verbose")
	req, _ := r.fake.LastRequest(callCreatePreparedStudy).(*v1.CreatePreparedStudyRequest)
	if res.code != 0 || req.GetStudyInstanceUid() != uid || strings.Contains(res.stdout+res.stderr, uid) {
		t.Errorf("from standard input: %+v, sent %v", res, req.GetStudyInstanceUid() == uid)
	}
}

// TestPreparedUpdateAndRemove guards the changes: an update sends the mask of
// what was given and the etag of the record as read, --if-match sends its own,
// and a removal asks, sends nothing on --dry-run and carries the reason.
func TestPreparedUpdateAndRemove(t *testing.T) {
	r := preparedRig(t)
	r.must("prepared", "study", "create", "lab1", "S-001/S-001-MR1")
	id := preparedID(t, r)
	if res := r.run("prepared", "study", "update", "lab1", id); res.code != 2 || !strings.Contains(res.stderr, "nothing to change") {
		t.Errorf("an update of nothing: %+v", res)
	}
	r.must("prepared", "study", "update", "lab1", id, "--label", "S-001-MR2")
	req, _ := r.fake.LastRequest(callUpdatePreparedStudy).(*v1.UpdatePreparedStudyRequest)
	if req.GetStudyLabel() != "S-001-MR2" || req.GetEtag() == "" || strings.Join(req.GetUpdateMask().GetPaths(), ",") != "study_label" {
		t.Errorf("update request: %v", req)
	}
	if res := r.run("prepared", "study", "update", "lab1", id, "--expires", "60d", "--if-match", "stale"); res.code != 5 {
		t.Errorf("a stale etag: %+v", res)
	}
	if res := r.run("prepared", "study", "remove", "lab1", id, "--reason", "made by mistake"); res.code != 2 || !strings.Contains(res.stderr, "--yes") {
		t.Errorf("without a terminal or --yes: %+v", res)
	}
	r.must("prepared", "study", "remove", "lab1", id, "--reason", "made by mistake", "--dry-run")
	if got := r.fake.LastRequest(callRemovePreparedStudy); got != nil {
		t.Errorf("sent without a confirmation: %v", got)
	}
	r.must("prepared", "study", "remove", "lab1", id, "--reason", "made by mistake", "--yes")
	if rm, _ := r.fake.LastRequest(callRemovePreparedStudy).(*v1.RemovePreparedStudyRequest); rm.GetId() != id || rm.GetReason() != "made by mistake" {
		t.Errorf("remove request: %v", rm)
	}
}

// TestPreparedPatientCommands guards the patient's commands: create, list
// with its state filter, and an update, which sends the label's mask path.
func TestPreparedPatientCommands(t *testing.T) {
	r := preparedRig(t)
	made := r.must("prepared", "patient", "create", "lab1", "S-009")
	list := r.must("prepared", "patient", "list", "lab1", "--state", "waiting")
	items, _ := document(t, r.must("prepared", "patient", "list", "lab1", "--json"))["patients"].([]any)
	id, _ := items[0].(map[string]any)["id"].(string)
	r.must("prepared", "patient", "update", "lab1", id, "--label", "S-010")
	up, _ := r.fake.LastRequest("/nopacs.v1.PreparedService/UpdatePreparedPatient").(*v1.UpdatePreparedPatientRequest)
	if up.GetLabel() != "S-010" || up.GetEtag() == "" || strings.Join(up.GetUpdateMask().GetPaths(), ",") != "label" {
		t.Errorf("patient update: %v", up)
	}
	if !strings.Contains(made.stdout, "prepared patient pat_") || !strings.Contains(list.stdout, "S-009") || !strings.Contains(list.stdout, "waiting") {
		t.Errorf("patient: %s%s", made.stdout, list.stdout)
	}
	if res := r.must("prepared", "patient", "list", "lab1", "--state", "expired"); !strings.Contains(res.stdout, "no prepared patient") {
		t.Errorf("expired: %s", res.stdout)
	}
}

// TestReceiverAcceptGivenLabelsFlag guards --accept-given-labels: off unless
// asked, set by add and by update, turned off by =false, and said by show.
func TestReceiverAcceptGivenLabelsFlag(t *testing.T) {
	r := newArchiveRig(t)
	shown := func(want string) {
		t.Helper()
		if out := r.must("receiver", "show", "lab1", "scanner1").stdout; !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	shown("not accepted: files of a prepared study are held")
	r.must("receiver", "update", "lab1", "scanner1", "--accept-given-labels")
	shown("accepted: files of a prepared study are archived under its labels")
	r.must("receiver", "update", "lab1", "scanner1", "--accept-given-labels=false")
	shown("not accepted")
	r.must("receiver", "add", "lab1", "scanner2", "--storage", "main", "--port", "11113", "--aet", "SECOND", "--allow-aet", "PRISMA1", "--accept-given-labels")
	if out := r.must("receiver", "show", "lab1", "scanner2").stdout; strings.Contains(out, "not accepted") {
		t.Errorf("add did not set it:\n%s", out)
	}
}

// TestMCPPreparedStudyOfAMaskedKey guards the assistant's tool: no Study
// Instance UID is given through it, so none is shown in the conversation; a
// create previews first, and confirmed answers the UID the server made.
func TestMCPPreparedStudyOfAMaskedKey(t *testing.T) {
	r := maskedRig(t)
	r.fake.AddGrant("k00000000001", &v1.Scope{Kind: &v1.Scope_Tenant{Tenant: "lab1"}}, v1.Role_ROLE_WRITER)
	m := startMCP(t, r.env)
	text, isErr := m.tool("manage_prepared", `{"action":"prepared study create","args":["lab1","S-001"],"flags":{"study-uid":"2.25.4242424242"}}`)
	if !isErr || !strings.Contains(text, "a Study Instance UID is not given through an assistant") || strings.Contains(text, "4242424242") {
		t.Errorf("a UID of its own: %v %s", isErr, text)
	}
	if got := r.fake.LastRequest(callCreatePreparedStudy); got != nil {
		t.Errorf("sent: %v", got)
	}
	create := `{"action":"prepared study create","args":["lab1","S-001"]}`
	token, _ := m.toolDoc("manage_prepared", create)["confirmToken"].(string)
	if token == "" || r.fake.LastRequest(callCreatePreparedStudy) != nil {
		t.Fatal("a create must preview first and send nothing")
	}
	if done, isErr := m.tool("manage_prepared", withToken(create, token)); isErr || !strings.Contains(done, "2.25.") {
		t.Errorf("confirmed: %v %s", isErr, done)
	}
}
