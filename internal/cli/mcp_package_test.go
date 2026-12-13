// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestMCPPackagesPreviewThePlanThenMakeTheLink guards manage_packages: making
// a package first answers the server's plan (files, bytes, each archive's
// length) and a token and makes nothing; the confirmed call makes it and its
// answer holds the link, once; showing and listing run at once and never hold
// a link; revoking previews the package it ends; and a flag that would reach
// this computer is refused.
func TestMCPPackagesPreviewThePlanThenMakeTheLink(t *testing.T) {
	r := changeRig(t)
	r.fake.StrictPackages()
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "ser-1", InstanceCount: 2, ArchiveTime: timestamppb.New(fixedNow)},
		inst("1.2.3.9.1", 100), inst("1.2.3.9.2", 200))
	config := filepath.Join(t.TempDir(), "contexts.json")
	r.env["NOPACS_CONFIG"] = config
	m := startMCP(t, r.env)

	create := `{"action":"dataset package create","args":["lab1","pat-01/stu-01/ser-1"],"flags":{"layout":"bagit","description":"for the viewer"}}`
	p := m.toolDoc("manage_packages", create)
	token, _ := p["confirmToken"].(string)
	if p["preview"] != true || token == "" || r.fake.LastRequest("/nopacs.v1.DownloadService/CreatePackage") != nil {
		t.Fatalf("create preview: %v", p)
	}
	plan := fmt.Sprint(p["serverPreview"])
	if !strings.Contains(plan, "files:2") || !strings.Contains(plan, "bytes:300") || !strings.Contains(plan, "archiveBytes") {
		t.Errorf("the preview does not hold the server's plan: %v", p["serverPreview"])
	}
	if !strings.Contains(fmt.Sprint(p["commandLine"]), "--yes") || strings.Contains(fmt.Sprint(p), "faketoken") {
		t.Errorf("the preview's command line or content: %v", p)
	}

	done := m.toolDoc("manage_packages", withToken(create, token))
	answer := fmt.Sprint(done["answer"])
	if done["done"] != true || !strings.Contains(answer, "pkg_0001") || strings.Contains(fmt.Sprint(done), "faketoken") || strings.Contains(fmt.Sprint(done), "/packages/lab1/") {
		t.Fatalf("create confirmed holds the link or lacks the package: %v", done)
	}
	// The link is in a private file beside the contexts file, which the
	// answer names, and nowhere in the conversation.
	made, _ := done["answer"].(map[string]any)
	path, _ := made["linkFile"].(string)
	if path == "" || filepath.Dir(path) != filepath.Join(filepath.Dir(config), "package-links") || !strings.Contains(fmt.Sprint(done["next"]), "linkFile") {
		t.Fatalf("the answer does not name the link file: %v", done)
	}
	// Windows keeps no Unix permission bits; the file's privacy there is its
	// folder's access list, so only the file's presence is checked.
	if st, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
		t.Errorf("link file: %v %v", st, err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "/packages/lab1/faketoken0001/1") {
		t.Errorf("the link file holds %q", b)
	}
	if text, isErr := m.tool("manage_packages", `{"action":"dataset package create","args":["lab1","pat-01"],"flags":{"link-file":"x"}}`); !isErr || strings.Contains(text, "faketoken") {
		t.Errorf("a flag that would choose the link's file: %s", text)
	}
	req, _ := r.fake.LastRequest("/nopacs.v1.DownloadService/CreatePackage").(*v1.CreatePackageRequest)
	if req.GetLayout() != v1.PackageLayout_PACKAGE_LAYOUT_BAGIT || req.GetDescription() != "for the viewer" {
		t.Errorf("the request: %v", req)
	}

	// Reading answers at once and never shows the link again.
	show := m.toolDoc("manage_packages", `{"action":"dataset package show","args":["lab1","pkg_0001"]}`)
	if show["preview"] != nil || !strings.Contains(fmt.Sprint(show["answer"]), "pkg_0001") || strings.Contains(fmt.Sprint(show), "faketoken") {
		t.Errorf("show: %v", show)
	}
	if list := m.toolDoc("manage_packages", `{"action":"dataset package list","args":["lab1"]}`); !strings.Contains(fmt.Sprint(list["answer"]), "pkg_0001") || strings.Contains(fmt.Sprint(list), "faketoken") {
		t.Errorf("list: %v", list)
	}

	// Revoking shows the package it ends, then ends it.
	revoke := `{"action":"dataset package revoke","args":["lab1","pkg_0001"]}`
	p = m.toolDoc("manage_packages", revoke)
	if p["preview"] != true || !strings.Contains(fmt.Sprint(p["current"]), "pkg_0001") || r.fake.LastRequest("/nopacs.v1.DownloadService/RevokePackage") != nil {
		t.Fatalf("revoke preview: %v", p)
	}
	if done := m.toolDoc("manage_packages", withToken(revoke, p["confirmToken"].(string))); done["done"] != true || !strings.Contains(fmt.Sprint(done["answer"]), "revokeTime") {
		t.Errorf("revoke confirmed: %v", done)
	}

	// A flag that reads this computer, and a command that is not an action.
	if text, isErr := m.tool("manage_packages", `{"action":"dataset package create","args":["lab1","pat-01"],"flags":{"out":"x"}}`); !isErr {
		t.Errorf("a flag the tools do not take: %s", text)
	}
	if text, isErr := m.tool("manage_packages", `{"action":"dataset download","args":["lab1","pat-01"]}`); !isErr {
		t.Errorf("a command that moves data: %s", text)
	}
}
