// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// The calls of a dataset snapshot, as the fake server names them.
const (
	callCreateDataset = "/nopacs.v1.DatasetService/CreateDataset"
	callDeleteDataset = "/nopacs.v1.DatasetService/DeleteDataset"
)

// snapshotRig is a rig whose tenant lab1 holds one snapshot, "snap-old", with
// a member in each state.
func snapshotRig(t *testing.T) *rig {
	t.Helper()
	r := newNetworkRig(t)
	r.must("tenant", "create", "lab1")
	member := func(uid string, s v1.DatasetMemberState) *v1.ResolvedDatasetMember {
		return &v1.ResolvedDatasetMember{State: s, Member: &v1.DatasetMember{SopInstanceUid: uid, SeriesUid: "2.25.8", StudyUid: "2.25.7", PatientId: "patient-1", Revision: 1,
			Sha256: strings.Repeat(uid[len(uid)-1:], 64), Size: 2048}}
	}
	replaced := member("2.25.2", v1.DatasetMemberState_DATASET_MEMBER_STATE_SUPERSEDED)
	replaced.CurrentRevision, replaced.Correction = 3, "cor-1"
	away := member("2.25.4", v1.DatasetMemberState_DATASET_MEMBER_STATE_OFFLINE)
	away.Detail = "its file is missing from its storage"
	r.fake.AddDataset("lab1", &v1.Dataset{Id: "snap-old", Description: "training set"}, member("2.25.1", v1.DatasetMemberState_DATASET_MEMBER_STATE_CURRENT), replaced,
		member("2.25.3", v1.DatasetMemberState_DATASET_MEMBER_STATE_WITHDRAWN), away)
	return r
}

// TestSnapshotCreateSendsWhatItWasGiven guards "dataset snapshot create":
// the search with its level, the UIDs named and those of a file reach the
// request; it prints the digest and that no file is kept; and what names no
// set, or a file's line that is not a UID, is refused before any call.
func TestSnapshotCreateSendsWhatItWasGiven(t *testing.T) {
	r := snapshotRig(t)
	list := filepath.Join(t.TempDir(), "uids.txt")
	if err := os.WriteFile(list, []byte("# two series\n2.25.11\n\n 2.25.12 \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(t.TempDir(), "bad.txt")
	if err := os.WriteFile(bad, []byte("2.25.11\npat-01/stu-01\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []struct {
		args []string
		want string
	}{
		{nil, "--search"}, {[]string{"--level", "study"}, "--level"}, {[]string{"--search", "x", "--level", "visit"}, "--level"},
		{[]string{"--uids-file", bad}, "line 2"}, {[]string{"--uids-file", list + "x"}, "cannot read"},
	} {
		if res := r.run(append([]string{"dataset", "snapshot", "create", "lab1"}, k.args...)...); res.code != 2 || !strings.Contains(res.stderr, k.want) {
			t.Errorf("%v: %+v, want exit 2 with %q", k.args, res, k.want)
		}
	}
	if got := r.fake.LastRequest(callCreateDataset); got != nil {
		t.Fatalf("a refused command called the server: %v", got)
	}
	out := r.must("dataset", "snapshot", "create", "lab1", "2.25.10", "--uids-file", list, "--search", `Modality == "MR"`, "--level", "study", "--description", "v3").stdout
	req, _ := r.fake.LastRequest(callCreateDataset).(*v1.CreateDatasetRequest)
	if strings.Join(req.GetUids(), " ") != "2.25.10 2.25.11 2.25.12" || req.GetSearch() != `Modality == "MR"` || req.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_STUDY || req.GetDescription() != "v3" {
		t.Errorf("the request: %v", req)
	}
	for _, want := range []string{"made snapshot snap0001 of 5 instances", "digest ", "keeps none from being deleted", "nopacs dataset package create lab1 --snapshot snap0001"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
}

// TestSnapshotCreateSendsItsIdempotencyKey guards "dataset snapshot create
// --idempotency-key": the key reaches the request as the API's idempotency_key,
// and none is sent without the flag.
func TestSnapshotCreateSendsItsIdempotencyKey(t *testing.T) {
	r := snapshotRig(t)
	r.must("dataset", "snapshot", "create", "lab1", "--search", `Modality == "MR"`, "--idempotency-key", "snap-7")
	if req, _ := r.fake.LastRequest(callCreateDataset).(*v1.CreateDatasetRequest); req.GetIdempotencyKey() != "snap-7" {
		t.Errorf("the request carried the idempotency key %q, want snap-7", req.GetIdempotencyKey())
	}
	r.must("dataset", "snapshot", "create", "lab1", "--search", `Modality == "CT"`)
	if req, _ := r.fake.LastRequest(callCreateDataset).(*v1.CreateDatasetRequest); req.GetIdempotencyKey() != "" {
		t.Errorf("a command without the flag sent the key %q", req.GetIdempotencyKey())
	}
}

// TestSnapshotLinesAreWhatTheDigestIsOf guards "members --lines": its output,
// byte for byte, has the snapshot's digest, whatever the page size, so the
// documented check with sha256sum holds; and it is never cut by a limit.
func TestSnapshotLinesAreWhatTheDigestIsOf(t *testing.T) {
	r := snapshotRig(t)
	doc := document(t, r.run("dataset", "snapshot", "show", "lab1", "snap-old", "--json"))
	digest := doc["dataset"].(map[string]any)["digest"]
	out := r.must("dataset", "snapshot", "members", "lab1", "snap-old", "--lines").stdout
	if sum := sha256.Sum256([]byte(out)); hex.EncodeToString(sum[:]) != digest || strings.Count(out, "\n") != 4 {
		t.Errorf("the lines' digest is %x, the snapshot's %v:\n%s", sum, digest, out)
	}
	if res := r.run("dataset", "snapshot", "members", "lab1", "snap-old", "--lines", "--limit", "2"); res.code != 2 {
		t.Errorf("a limit with --lines: %+v", res)
	}
	if out := r.must("dataset", "snapshot", "list", "lab1").stdout; !strings.Contains(out, "snap-old") || !strings.Contains(out, "training set") {
		t.Errorf("the list: %s", out)
	}
}

// TestSnapshotResolveSaysWhatChanged guards "dataset snapshot resolve": the
// counts are the whole snapshot's, each member that is not current is named
// with what became of it, and the command exits 1 so a script sees it.
func TestSnapshotResolveSaysWhatChanged(t *testing.T) {
	r := snapshotRig(t)
	res := r.run("dataset", "snapshot", "resolve", "lab1", "snap-old")
	for _, want := range []string{"4 instances: 1 current, 1 superseded, 1 withdrawn, 1 offline", "revision 3 is served now", "cor-1", "missing from its storage"} {
		if res.code != 1 || !strings.Contains(res.stdout, want) {
			t.Errorf("resolve (exit %d) lacks %q:\n%s", res.code, want, res.stdout)
		}
	}
	if strings.Contains(res.stdout, "2.25.1 ") {
		t.Errorf("a current instance is listed as changed:\n%s", res.stdout)
	}
	r.must("dataset", "snapshot", "create", "lab1", "2.25.10")
	if res := r.run("dataset", "snapshot", "resolve", "lab1", "snap0001"); res.code != 0 || !strings.Contains(res.stdout, "1 instance: 1 current") {
		t.Errorf("a snapshot all current: %+v", res)
	}
}

// TestSnapshotDeleteAsks guards "dataset snapshot delete": without --yes or a
// terminal nothing is deleted, nor with --dry-run; with --yes the list is.
func TestSnapshotDeleteAsks(t *testing.T) {
	r := snapshotRig(t)
	if res := r.run("dataset", "snapshot", "delete", "lab1", "snap-old"); res.code != 2 {
		t.Errorf("without --yes: %+v", res)
	}
	if res := r.run("dataset", "snapshot", "delete", "lab1", "snap-old", "--dry-run"); res.code != 0 || !strings.Contains(res.stdout, "dry run") {
		t.Errorf("--dry-run: %+v", res)
	}
	if got := r.fake.LastRequest(callDeleteDataset); got != nil {
		t.Fatalf("deleted without a confirmation: %v", got)
	}
	r.must("dataset", "snapshot", "delete", "lab1", "snap-old", "--yes")
	if res := r.run("dataset", "snapshot", "show", "lab1", "snap-old"); res.code != 4 {
		t.Errorf("after the delete: %+v", res)
	}
}

// TestPackageOfASnapshot guards "dataset package create --snapshot": the id
// reaches the plan and the package, and a set named beside it is refused.
func TestPackageOfASnapshot(t *testing.T) {
	r := snapshotRig(t)
	r.must("dataset", "package", "create", "lab1", "--snapshot", "snap-old", "--layout", "bagit", "--yes")
	req, _ := r.fake.LastRequest("/nopacs.v1.DownloadService/CreatePackage").(*v1.CreatePackageRequest)
	if req.GetDataset() != "snap-old" || len(req.GetReferences()) != 0 || req.GetLayout() != v1.PackageLayout_PACKAGE_LAYOUT_BAGIT {
		t.Errorf("the request: %v", req)
	}
	if res := r.run("dataset", "package", "create", "lab1", "pat-01", "--snapshot", "snap-old", "--yes"); res.code != 2 || !strings.Contains(res.stderr, "--snapshot") {
		t.Errorf("a reference beside a snapshot: %+v", res)
	}
}

// TestSnapshotToolAnswersWhatChanged guards the assistant's tool on a
// snapshot whose instances changed: the command's exit 1 is an answer there
// with the counts, not a failure without them; and a delete first answers the
// snapshot with a token and deletes nothing.
func TestSnapshotToolAnswersWhatChanged(t *testing.T) {
	r := maskedRig(t)
	r.fake.AddDataset("lab1", &v1.Dataset{Id: "snap-old"},
		&v1.ResolvedDatasetMember{State: v1.DatasetMemberState_DATASET_MEMBER_STATE_WITHDRAWN, Member: &v1.DatasetMember{SopInstanceUid: "2.25.1", Revision: 1}})
	m := startMCP(t, r.env)
	text, failed := m.tool("manage_datasets", `{"action":"dataset snapshot resolve","args":["lab1","snap-old"]}`)
	if failed || !strings.Contains(text, `"withdrawn":1`) || !strings.Contains(text, "1 of 1 instances are not as the snapshot names them") {
		t.Errorf("resolve through the tool (failed %v): %s", failed, text)
	}
	text, failed = m.tool("manage_datasets", `{"action":"dataset snapshot delete","args":["lab1","snap-old"]}`)
	if failed || !strings.Contains(text, "confirm") || r.fake.LastRequest(callDeleteDataset) != nil {
		t.Errorf("a delete without its token (failed %v): %s", failed, text)
	}
}
