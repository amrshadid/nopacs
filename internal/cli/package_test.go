// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli"
)

// packageRig is a rig whose tenant lab1 holds two series of one study.
func packageRig(t *testing.T) *rig {
	t.Helper()
	r := newNetworkRig(t)
	r.fake.StrictPackages()
	r.must("tenant", "create", "lab1")
	for _, s := range []string{"ser-1", "ser-2"} {
		r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-l", StudyLabel: "stu-1", Label: s, InstanceCount: 2, ArchiveTime: timestamppb.New(fixedNow)},
			inst("1.2.3."+s+".1", 100), inst("1.2.3."+s+".2", 200))
	}
	return r
}

// TestPackageCreateShowsThePlanAsksAndPrintsTheLinkOnce guards "dataset package
// create": a script without a terminal is refused and nothing is made; --dry-run
// shows the plan (files, bytes, archive length) and makes nothing; --yes makes
// the package and prints each part's whole link, joined to the server's
// address, with the warning that it is shown only once; every flag reaches the
// request.
func TestPackageCreateShowsThePlanAsksAndPrintsTheLinkOnce(t *testing.T) {
	r := packageRig(t)

	if res := r.run("dataset", "package", "create", "lab1", "pat-l/stu-1"); res.code != 2 || !strings.Contains(res.stderr, "--yes") || !strings.Contains(res.stderr, "plan: 4 files") {
		t.Fatalf("without a terminal or --yes: %+v", res)
	}
	if got := r.fake.LastRequest("/nopacs.v1.DownloadService/CreatePackage"); got != nil {
		t.Fatalf("a package was made without a confirmation: %v", got)
	}

	dry := r.run("dataset", "package", "create", "lab1", "pat-l/stu-1/ser-1", "--dry-run")
	if dry.code != 0 || !strings.Contains(dry.stdout, "dry run: this would make a download package of 2 files (300 B)") || !strings.Contains(dry.stdout, "PART") {
		t.Fatalf("--dry-run: %+v", dry)
	}
	if got := r.fake.LastRequest("/nopacs.v1.DownloadService/CreatePackage"); got != nil {
		t.Fatalf("--dry-run made a package: %v", got)
	}
	dj := document(t, r.run("dataset", "package", "create", "lab1", "pat-l", "--dry-run", "--json"))
	if pkg, _ := dj["package"].(map[string]any); pkg["files"] != "4" {
		t.Errorf("--dry-run --json: %v", dj)
	}

	res := r.run("dataset", "package", "create", "lab1", "pat-l/stu-1", "--exclude", "pat-l/stu-1/ser-2", "--format", "zip", "--layout", "bagit",
		"--path-template", "{patient}/{series}/{instance}.dcm", "--part-bytes", "64MiB", "--lifetime", "2d", "--description", "for the viewer", "--yes")
	if res.code != 0 {
		t.Fatalf("create --yes: %+v", res)
	}
	base := r.env["NOPACS_SERVER"]
	for _, want := range []string{"made package pkg_0001: 2 files (300 B), 1 part", "LINK", base + "/packages/lab1/faketoken0001/1", "shown only now"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("create output lacks %q:\n%s", want, res.stdout)
		}
	}
	req, _ := r.fake.LastRequest("/nopacs.v1.DownloadService/CreatePackage").(*v1.CreatePackageRequest)
	if req.GetTenant() != "lab1" || req.GetReferences()[0] != "pat-l/stu-1" || req.GetExclude()[0] != "pat-l/stu-1/ser-2" || req.GetFormat() != v1.PackageFormat_PACKAGE_FORMAT_ZIP ||
		req.GetLayout() != v1.PackageLayout_PACKAGE_LAYOUT_BAGIT || req.GetPathTemplate() != "{patient}/{series}/{instance}.dcm" || req.GetPartBytes() != 64<<20 ||
		req.GetLifetime().AsDuration() != 48*time.Hour || req.GetDescription() != "for the viewer" {
		t.Errorf("the request: %v", req)
	}

	j := document(t, r.run("dataset", "package", "create", "lab1", "pat-l/stu-1/ser-1", "--yes", "--json"))
	parts, _ := j["parts"].([]any)
	if len(parts) != 1 || !strings.HasPrefix(parts[0].(map[string]any)["url"].(string), base+"/packages/lab1/") || j["id"] != "pkg_0002" {
		t.Errorf("create --json: %v", j)
	}

	for _, bad := range [][]string{
		{"lab1"}, // nothing named
		{"lab1", "pat-l", "--format", "rar"},
		{"lab1", "pat-l", "--layout", "dvd"},
		{"lab1", "pat-l", "--lifetime", "soon"},
		{"lab1", "pat-l", "--part-bytes", "lots"},
	} {
		if res := r.run(append([]string{"dataset", "package", "create"}, append(bad, "--yes")...)...); res.code != 2 {
			t.Errorf("%v: %+v", bad, res)
		}
	}
	if res := r.run("dataset", "package", "create", "lab1", "pat-nobody", "--yes"); res.code != 4 {
		t.Errorf("a reference naming nothing: %+v", res)
	}
}

// TestPackageCreateTypedConfirmation guards the question: a terminal types the
// tenant's name again, and a different name makes nothing.
func TestPackageCreateTypedConfirmation(t *testing.T) {
	r := packageRig(t)
	if res := typed(r.env, "lab2\n", "dataset", "package", "create", "lab1", "pat-l/stu-1/ser-1"); res.code == 0 || r.fake.LastRequest("/nopacs.v1.DownloadService/CreatePackage") != nil {
		t.Fatalf("a wrong name made a package: %+v", res)
	}
	res := typed(r.env, "lab1\n", "dataset", "package", "create", "lab1", "pat-l/stu-1/ser-1")
	if res.code != 0 || !strings.Contains(res.stdout, "made package pkg_0001") || !strings.Contains(res.stderr, "plan: 2 files (300 B)") {
		t.Fatalf("the name typed: %+v", res)
	}
}

// TestPackageShowListRevoke guards the rest of the command: show says where a
// package stands and what it left out (a preparing and a gone package are said
// as such, a revoked and an ended one by their own word), list narrows by state
// and leaves ended packages out unless asked, and revoke asks for the id,
// ends the link, and says so.
func TestPackageShowListRevoke(t *testing.T) {
	r := packageRig(t)
	r.must("dataset", "package", "create", "lab1", "pat-l/stu-1/ser-1", "--yes", "--description", "first")
	r.fake.AddPackage("lab1", &v1.DownloadPackage{Id: "pkg_prep", State: v1.PackageState_PACKAGE_STATE_PREPARING, Files: 9, Bytes: 4096, Parts: 1,
		CreateTime: timestamppb.New(fixedNow), ExpireTime: timestamppb.New(fixedNow.Add(time.Hour)), KeyId: "k1"})
	r.fake.AddPackage("lab1", &v1.DownloadPackage{Id: "pkg_gone", State: v1.PackageState_PACKAGE_STATE_GONE, GoneReason: "a member was deleted", Files: 1, Parts: 1,
		CreateTime: timestamppb.New(fixedNow), ExpireTime: timestamppb.New(fixedNow.Add(time.Hour)), KeyId: "k1",
		LeftOut: []*v1.PackageLeftOut{{Reference: "pat-x", Reason: "purged"}}})
	r.fake.AddPackage("lab1", &v1.DownloadPackage{Id: "pkg_old", State: v1.PackageState_PACKAGE_STATE_READY, Files: 1, Parts: 1,
		CreateTime: timestamppb.New(fixedNow.Add(-48 * time.Hour)), ExpireTime: timestamppb.New(fixedNow.Add(-time.Hour)), KeyId: "k1"})

	list := mustOut(r, "dataset", "package", "list", "lab1")
	if !strings.Contains(list, "pkg_0001  ready") || !strings.Contains(list, "pkg_prep  preparing") || !strings.Contains(list, "pkg_gone  gone") || strings.Contains(list, "pkg_old") {
		t.Errorf("list:\n%s", list)
	}
	if out := mustOut(r, "dataset", "package", "list", "lab1", "--expired"); !strings.Contains(out, "pkg_old") || !strings.Contains(out, "ended") {
		t.Errorf("list --expired lacks the ended package")
	}
	if out := mustOut(r, "dataset", "package", "list", "lab1", "--state", "preparing"); strings.Contains(out, "pkg_gone") || !strings.Contains(out, "pkg_prep") {
		t.Errorf("list --state preparing:\n%s", out)
	}
	if res := r.run("dataset", "package", "list", "lab1", "--state", "weird"); res.code != 2 {
		t.Errorf("an unknown state: %+v", res)
	}

	if out := mustOut(r, "dataset", "package", "show", "lab1", "pkg_prep"); !strings.Contains(field(out, "Status"), "preparing: being written") {
		t.Errorf("show of a preparing package:\n%s", out)
	}
	gone := mustOut(r, "dataset", "package", "show", "lab1", "pkg_gone")
	if field(gone, "Gone because") != "a member was deleted" || !strings.Contains(gone, "pat-x") || !strings.Contains(gone, "purged") {
		t.Errorf("show of a gone package:\n%s", gone)
	}
	if res := r.run("dataset", "package", "show", "lab1", "pkg_nobody"); res.code != 4 {
		t.Errorf("show of a package that is not there: %+v", res)
	}

	if res := r.run("dataset", "package", "revoke", "lab1", "pkg_0001"); res.code != 2 {
		t.Errorf("revoke without --yes or a terminal: %+v", res)
	}
	if res := r.run("dataset", "package", "revoke", "lab1", "pkg_0001", "--dry-run"); res.code != 0 || !strings.Contains(res.stdout, "nothing was sent") {
		t.Errorf("revoke --dry-run: %+v", res)
	}
	if out := mustOut(r, "dataset", "package", "show", "lab1", "pkg_0001"); !strings.HasPrefix(field(out, "Status"), "ready") {
		t.Errorf("dry run revoked it:\n%s", out)
	}
	if res := typed(r.env, "pkg_0001\n", "dataset", "package", "revoke", "lab1", "pkg_0001"); res.code != 0 || !strings.Contains(res.stdout, "revoked package pkg_0001") || !strings.Contains(res.stdout, "410 Gone") {
		t.Errorf("revoke typed: %+v", res)
	}
	if out := mustOut(r, "dataset", "package", "show", "lab1", "pkg_0001"); field(out, "Status") != "revoked" || field(out, "Revoked") == "-" {
		t.Errorf("show after the revoke:\n%s", out)
	}
	if res := r.run("dataset", "package", "revoke", "lab1", "pkg_0001", "--yes"); res.code != 0 {
		t.Errorf("revoking a revoked package: %+v", res)
	}
}

// TestPackageCreateMediaMetadataAndLinkFile guards the file-set layout, the
// metadata table and --link-file: the layout and the table reach the request;
// a file-set with a path template, or an unknown table, is refused before
// anything is made; --link-file writes each part's link to a new file private
// to its owner, never overwrites a file, and the output names the file
// without the link; a file that cannot be made stops the command before the
// package exists.
func TestPackageCreateMediaMetadataAndLinkFile(t *testing.T) {
	r := packageRig(t)
	if res := r.run("dataset", "package", "create", "lab1", "pat-l", "--layout", "media", "--metadata", "jsonl", "--yes"); res.code != 0 {
		t.Fatalf("media: %+v", res)
	}
	req, _ := r.fake.LastRequest("/nopacs.v1.DownloadService/CreatePackage").(*v1.CreatePackageRequest)
	if req.GetLayout() != v1.PackageLayout_PACKAGE_LAYOUT_MEDIA || req.GetMetadata() != v1.PackageMetadata_PACKAGE_METADATA_JSONL {
		t.Errorf("the request: %v", req)
	}
	if res := r.run("dataset", "package", "create", "lab1", "pat-l", "--metadata", "xml", "--yes"); res.code == 0 || !strings.Contains(res.stderr, "none, csv, jsonl") {
		t.Errorf("an unknown table: %+v", res)
	}

	file := filepath.Join(t.TempDir(), "links.txt")
	res := r.run("dataset", "package", "create", "lab1", "pat-l/stu-1/ser-1", "--yes", "--link-file", file)
	if res.code != 0 || strings.Contains(res.stdout, "faketoken") || !strings.Contains(res.stdout, file) {
		t.Fatalf("--link-file output: %+v", res)
	}
	b, err := os.ReadFile(file)
	st, _ := os.Stat(file)
	if err != nil || !strings.Contains(string(b), r.env["NOPACS_SERVER"]+"/packages/lab1/faketoken0002/1") || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
		t.Errorf("the link file: %q %v %v", b, st, err)
	}
	j := document(t, r.run("dataset", "package", "create", "lab1", "pat-l/stu-1/ser-1", "--yes", "--json", "--link-file", filepath.Join(t.TempDir(), "again.txt")))
	if parts, _ := j["parts"].([]any); len(parts) != 1 || parts[0].(map[string]any)["url"] != "" || j["linkFile"] == nil {
		t.Errorf("--json with --link-file: %v", j)
	}

	// A file that is there is never overwritten, and nothing is made.
	before, _ := r.fake.LastRequest("/nopacs.v1.DownloadService/CreatePackage").(*v1.CreatePackageRequest)
	last := func() *v1.CreatePackageRequest {
		req, _ := r.fake.LastRequest("/nopacs.v1.DownloadService/CreatePackage").(*v1.CreatePackageRequest)
		return req
	}
	if res := r.run("dataset", "package", "create", "lab1", "pat-l", "--yes", "--link-file", file); res.code == 0 || !proto.Equal(last(), before) {
		t.Errorf("an existing link file: %+v", res)
	}
	if after, _ := os.ReadFile(file); string(after) != string(b) {
		t.Errorf("the existing file was changed: %q", after)
	}
}

// TestPlanSentenceCountsWhatIsLeftOut guards the count a plan gives: the
// references it names, or, when its last row only says how many more there
// are, that there are more than those, never the number of rows.
func TestPlanSentenceCountsWhatIsLeftOut(t *testing.T) {
	t.Parallel()
	p := &v1.DownloadPackage{LeftOut: []*v1.PackageLeftOut{{Reference: "a/b/c", Reason: "x"}, {Reference: "a/b/d", Reason: "x"}}}
	if s := cli.PlanSentence(p); !strings.HasSuffix(s, "; 2 references are left out") {
		t.Errorf("two named: %q", s)
	}
	p.LeftOut = append(p.LeftOut, &v1.PackageLeftOut{Reason: "9 more left out"})
	if s := cli.PlanSentence(p); !strings.HasSuffix(s, "; more than 2 references are left out") {
		t.Errorf("two named and nine more: %q", s)
	}
}
