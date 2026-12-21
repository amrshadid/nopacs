// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// The calls of a study link, as the fake server names them.
const (
	callCreateStudyLink = "/nopacs.v1.StudyLinkService/CreateStudyLink"
	callRevokeStudyLink = "/nopacs.v1.StudyLinkService/RevokeStudyLink"
)

// studyLinkRig is a rig whose tenant lab1 holds one study.
func studyLinkRig(t *testing.T) *rig {
	t.Helper()
	r := newNetworkRig(t)
	r.must("tenant", "create", "lab1")
	r.must("setting", "set", "study-link.enabled", "true", "--tenant", "lab1")
	r.fake.AddStudy("lab1", &v1.Study{PatientLabel: "pat-01", Label: "stu-01", StudyInstanceUid: "2.25.77"})
	return r
}

// TestStudyLinkDryRunSaysWhenLinksAreOff guards "study link create
// --dry-run": while study-link.enabled is false for the tenant the server
// refuses the real run, so the dry run says it would be refused and names the
// setting to change, in its text and in its JSON, exits 0 and sends nothing;
// once the setting is true it describes the link as before.
func TestStudyLinkDryRunSaysWhenLinksAreOff(t *testing.T) {
	r := studyLinkRig(t)
	r.must("setting", "set", "study-link.enabled", "false", "--tenant", "lab1")
	res := r.run("study", "link", "create", "lab1", "pat-01/stu-01", "--dry-run")
	for _, want := range []string{"this would be refused", "study links are off for lab1", "nopacs setting set study-link.enabled true --tenant lab1"} {
		if res.code != 0 || !strings.Contains(res.stdout, want) {
			t.Errorf("dry run with links off (exit %d) lacks %q:\n%s", res.code, want, res.stdout)
		}
	}
	if strings.Contains(res.stdout, "would make a link") {
		t.Errorf("a dry run promised a link the run is refused:\n%s", res.stdout)
	}
	doc := document(t, r.run("study", "link", "create", "lab1", "pat-01/stu-01", "--dry-run", "--json"))
	if doc["dryRun"] != true || doc["wouldSucceed"] != false || !strings.Contains(fmt.Sprint(doc["refusal"]), "study-link.enabled") {
		t.Errorf("dry run --json with links off: %v", doc)
	}
	r.must("setting", "set", "study-link.enabled", "true", "--tenant", "lab1")
	doc = document(t, r.run("study", "link", "create", "lab1", "pat-01/stu-01", "--dry-run", "--json"))
	if doc["wouldSucceed"] != true || doc["refusal"] != nil {
		t.Errorf("dry run --json with links on: %v", doc)
	}
	if got := r.fake.LastRequest(callCreateStudyLink); got != nil {
		t.Errorf("a dry run sent a link: %v", got)
	}
}

// TestStudyLinkCreateAsksAndPrintsTheLinkOnce guards "study link create": a
// script without a terminal is refused and nothing is made, as with
// --dry-run; --yes makes the link and prints both ways to use it, joined to
// the server's address; every flag reaches the request; the study is named
// once, by its labels or its UID; and a study the tenant does not hold makes
// nothing.
func TestStudyLinkCreateAsksAndPrintsTheLinkOnce(t *testing.T) {
	r := studyLinkRig(t)
	if res := r.run("study", "link", "create", "lab1", "pat-01/stu-01"); res.code != 2 || !strings.Contains(res.stderr, "--yes") {
		t.Fatalf("without a terminal or --yes: %+v", res)
	}
	if res := r.run("study", "link", "create", "lab1", "pat-01/stu-01", "--dry-run"); res.code != 0 ||
		!strings.Contains(res.stdout, "dry run: this would make a link that lets whoever holds it read the study pat-01/stu-01 of lab1") {
		t.Fatalf("--dry-run: %+v", res)
	}
	if res := typed(r.env, "lab2\n", "study", "link", "create", "lab1", "pat-01/stu-01"); res.code == 0 {
		t.Errorf("a wrong name typed: %+v", res)
	}
	if got := r.fake.LastRequest(callCreateStudyLink); got != nil {
		t.Fatalf("a link was made without a confirmation: %v", got)
	}

	res := r.run("study", "link", "create", "lab1", "pat-01/stu-01", "--lifetime", "2d", "--description", "second opinion", "--yes")
	base := r.env["NOPACS_SERVER"]
	for _, want := range []string{"made study link slink0001: it opens pat-01/stu-01", "2.25.77", base + "/study-links/lab1/nopacslink_fake0001/dicom-web",
		base + "/tenants/lab1/dicom-web", "shown only now"} {
		if res.code != 0 || !strings.Contains(res.stdout, want) {
			t.Errorf("create output (exit %d) lacks %q:\n%s", res.code, want, res.stdout)
		}
	}
	req, _ := r.fake.LastRequest(callCreateStudyLink).(*v1.CreateStudyLinkRequest)
	if req.GetTenant() != "lab1" || req.GetStudy() != "pat-01/stu-01" || req.GetStudyUid() != "" || req.GetLifetime().AsDuration() != 48*time.Hour || req.GetDescription() != "second opinion" {
		t.Errorf("the request: %v", req)
	}
	doc := document(t, r.run("study", "link", "create", "lab1", "--study-uid", "2.25.77", "--yes", "--json"))
	if doc["id"] != "slink0002" || doc["studyUid"] != "2.25.77" || doc["token"] != "nopacslink_fake0002" || doc["url"] != base+"/study-links/lab1/nopacslink_fake0002/dicom-web" {
		t.Errorf("create --json: %v", doc)
	}

	for _, bad := range [][]string{{"lab1"}, {"lab1", "pat-01"}, {"lab1", "pat-01/stu-01/ser-1"}, {"lab1", "pat-01/stu-01", "--study-uid", "2.25.77"}, {"lab1", "pat-01/stu-01", "--lifetime", "soon"}} {
		if res := r.run(append([]string{"study", "link", "create", "--yes"}, bad...)...); res.code != 2 {
			t.Errorf("%v: %+v", bad, res)
		}
	}
	if res := r.run("study", "link", "create", "lab1", "pat-01/stu-99", "--yes"); res.code != 4 {
		t.Errorf("a study the tenant does not hold: %+v", res)
	}
}

// TestStudyLinkFileKeepsTheLinkOffTheTerminal guards --link-file: the link and
// its token are in a new private file and nowhere in the output, a file that
// exists is never written over and no link is made then, and a refused call
// leaves no file.
func TestStudyLinkFileKeepsTheLinkOffTheTerminal(t *testing.T) {
	r := studyLinkRig(t)
	path := filepath.Join(t.TempDir(), "link.txt")
	if res := r.run("study", "link", "create", "lab1", "pat-01/stu-99", "--yes", "--link-file", path); res.code != 4 {
		t.Errorf("a study the tenant does not hold: %+v", res)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("a refused call left its file: %v", err)
	}
	for _, more := range [][]string{nil, {"--json"}} {
		file := path + strings.Join(more, "")
		res := r.run(append([]string{"study", "link", "create", "lab1", "pat-01/stu-01", "--yes", "--link-file", file}, more...)...)
		named := strings.Contains(res.stdout, file)
		if more != nil {
			// Read as JSON, which writes a Windows path's separators escaped.
			named = document(t, res)["linkFile"] == file
		}
		if res.code != 0 || strings.Contains(res.stdout+res.stderr, "nopacslink_") || !named {
			t.Errorf("create --link-file %v: %+v", more, res)
		}
		b, err := os.ReadFile(file) //nolint:gosec // G304: the file this test named.
		if err != nil || strings.Count(string(b), "nopacslink_") != 2 || !strings.Contains(string(b), "study 2.25.77\n") {
			t.Errorf("the link file holds %q, %v", b, err)
		}
		if st, err := os.Stat(file); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
			t.Errorf("the link file: %v %v", st, err)
		}
	}
	if res := r.run("study", "link", "create", "lab1", "pat-01/stu-01", "--yes", "--description", "never made", "--link-file", path); res.code != 2 {
		t.Errorf("a file that exists: %+v", res)
	}
	if req, _ := r.fake.LastRequest(callCreateStudyLink).(*v1.CreateStudyLinkRequest); req.GetDescription() == "never made" {
		t.Error("a link was made though its file could not be")
	}
}

// TestStudyLinkShowListRevoke guards the rest of the command: show says where
// a link stands and never the link; list leaves out what ended unless asked,
// and narrows to a study or a key; revoke asks for the id, ends the link and
// says so.
func TestStudyLinkShowListRevoke(t *testing.T) {
	r := studyLinkRig(t)
	r.must("study", "link", "create", "lab1", "pat-01/stu-01", "--yes", "--description", "first")
	r.fake.AddStudyLink("lab1", &v1.StudyLink{Id: "slinkold", State: v1.StudyLinkState_STUDY_LINK_STATE_EXPIRED, Study: "pat-02/stu-01", StudyUid: "2.25.78",
		CreateTime: timestamppb.New(fixedNow.Add(-48 * time.Hour)), ExpireTime: timestamppb.New(fixedNow.Add(-time.Hour)), KeyId: "k1"})
	r.fake.AddStudyLink("lab1", &v1.StudyLink{Id: "slinkgone", State: v1.StudyLinkState_STUDY_LINK_STATE_OPEN,
		CreateTime: timestamppb.New(fixedNow), ExpireTime: timestamppb.New(fixedNow.Add(time.Hour)), KeyId: "k1", Masked: true})

	if out := mustOut(r, "study", "link", "list", "lab1"); !strings.Contains(out, "slink0001  open") || !strings.Contains(out, "slinkgone") || strings.Contains(out, "slinkold") {
		t.Errorf("list:\n%s", out)
	}
	if out := mustOut(r, "study", "link", "list", "lab1", "--ended"); !strings.Contains(out, "slinkold") || !strings.Contains(out, "expired") {
		t.Errorf("list --ended:\n%s", out)
	}
	if out := mustOut(r, "study", "link", "list", "lab1", "pat-01/stu-01"); !strings.Contains(out, "slink0001") || strings.Contains(out, "slinkgone") {
		t.Errorf("list of a study:\n%s", out)
	}
	if out := mustOut(r, "study", "link", "list", "lab1", "--key-id", "k1"); strings.Contains(out, "slink0001") || !strings.Contains(out, "slinkgone") {
		t.Errorf("list of a key:\n%s", out)
	}
	if out := mustOut(r, "study", "link", "show", "lab1", "slink0001"); !strings.HasPrefix(field(out, "Status"), "open: ") || field(out, "Study") != "pat-01/stu-01" || strings.Contains(out, "nopacslink_") {
		t.Errorf("show:\n%s", out)
	}
	if out := mustOut(r, "study", "link", "show", "lab1", "slinkgone"); !strings.Contains(field(out, "Status"), "opens nothing") || field(out, "Study") != "-" || field(out, "Masked") == "" {
		t.Errorf("show of a link whose study is gone:\n%s", out)
	}
	if res := r.run("study", "link", "show", "lab1", "nosuch"); res.code != 4 {
		t.Errorf("show of a link that is not there: %+v", res)
	}

	if res := r.run("study", "link", "revoke", "lab1", "slink0001"); res.code != 2 {
		t.Errorf("revoke without --yes or a terminal: %+v", res)
	}
	if res := r.run("study", "link", "revoke", "lab1", "slink0001", "--dry-run"); res.code != 0 || r.fake.LastRequest(callRevokeStudyLink) != nil {
		t.Errorf("revoke --dry-run: %+v", res)
	}
	if out := mustOut(r, "study", "link", "revoke", "lab1", "slink0001", "--yes"); !strings.Contains(out, "revoked study link slink0001") {
		t.Errorf("revoke:\n%s", out)
	}
	if out := mustOut(r, "study", "link", "show", "lab1", "slink0001"); !strings.HasPrefix(field(out, "Status"), "revoked: ") || field(out, "Revoked") == "" {
		t.Errorf("show after the revoke:\n%s", out)
	}
}

// TestMCPStudyLinkIsWrittenToAFileAndNeverAnswered guards manage_study_links:
// making a link first answers the study it would open and a token and makes
// nothing; the confirmed call makes it, writes it to a new private file in the
// links folder and answers where that file is, never the link; showing,
// listing and revoking never hold it; and the assistant may not choose the
// file.
func TestMCPStudyLinkIsWrittenToAFileAndNeverAnswered(t *testing.T) {
	r := changeRig(t)
	r.fake.AddStudy("lab1", &v1.Study{PatientLabel: "pat-77", Label: "stu-77", StudyInstanceUid: "2.25.77"})
	config := filepath.Join(t.TempDir(), "contexts.json")
	r.env["NOPACS_CONFIG"] = config
	m := startMCP(t, r.env)
	const tool = "manage_study_links"
	create := `{"action":"study link create","args":["lab1","pat-77/stu-77"],"flags":{"lifetime":"2d"}}`
	p := m.toolDoc(tool, create)
	token, _ := p["confirmToken"].(string)
	if p["preview"] != true || token == "" || !strings.Contains(fmt.Sprint(p["current"]), "stu-77") || r.fake.LastRequest(callCreateStudyLink) != nil {
		t.Fatalf("create preview: %v", p)
	}
	done := m.toolDoc(tool, withToken(create, token))
	if done["done"] != true || strings.Contains(fmt.Sprint(done), "nopacslink_") || !strings.Contains(fmt.Sprint(done["next"]), "linkFile") {
		t.Fatalf("create confirmed holds the link or lacks what to do next: %v", done)
	}
	made, _ := done["answer"].(map[string]any)
	path, _ := made["linkFile"].(string)
	if path == "" || filepath.Dir(path) != filepath.Join(filepath.Dir(config), "package-links") || made["id"] != "slink0001" {
		t.Fatalf("the answer does not name the link and its file: %v", done)
	}
	if st, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
		t.Errorf("link file: %v %v", st, err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "/study-links/lab1/nopacslink_fake0001/dicom-web") { //nolint:gosec // G304: the file the tool made.
		t.Errorf("the link file holds %q", b)
	}
	if text, isErr := m.tool(tool, `{"action":"study link create","args":["lab1","pat-77/stu-77"],"flags":{"link-file":"x"}}`); !isErr || strings.Contains(text, "nopacslink_") {
		t.Errorf("a flag that would choose the link's file: %s", text)
	}
	for _, read := range []string{`{"action":"study link show","args":["lab1","slink0001"]}`, `{"action":"study link list","args":["lab1"]}`} {
		if doc := fmt.Sprint(m.toolDoc(tool, read)); !strings.Contains(doc, "slink0001") || strings.Contains(doc, "nopacslink_") {
			t.Errorf("%s: %s", read, doc)
		}
	}
	revoke := `{"action":"study link revoke","args":["lab1","slink0001"]}`
	p = m.toolDoc(tool, revoke)
	if p["preview"] != true || !strings.Contains(fmt.Sprint(p["current"]), "slink0001") || r.fake.LastRequest(callRevokeStudyLink) != nil {
		t.Fatalf("revoke preview: %v", p)
	}
	if done := m.toolDoc(tool, withToken(revoke, p["confirmToken"].(string))); done["done"] != true || !strings.Contains(fmt.Sprint(done["answer"]), "revokeTime") {
		t.Errorf("revoke confirmed: %v", done)
	}
}
