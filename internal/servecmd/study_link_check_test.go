// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The variable of the study link outside check, listed in
// docs/develop/testing.md: the Python, with pydicom and dicomweb-client, that
// runs scripts/check/study-link.py.
const pythonStudyLinkEnv = "NOPACS_CHECK_STUDY_LINK_PYTHON"

// TestStudyLinksWithOutsideTools guards study links against tools that are
// not NoPACs, on a real server process that archives two studies: curl,
// dicomweb-client and pydicom read the one a link opens, in both of its
// forms, with the pixels that were sent; the other study is answered as one
// not held; a store is refused; a forged, an expired and a revoked link are
// refused alike.
func TestStudyLinksWithOutsideTools(t *testing.T) {
	python, asked := os.LookupEnv(pythonStudyLinkEnv)
	if !asked {
		t.Skip(pythonStudyLinkEnv + " is not set; `make check-study-link` runs this check with curl, pydicom and dicomweb-client")
	}
	if python == "" {
		t.Fatal(pythonStudyLinkEnv + " names an interpreter with pydicom and dicomweb-client")
	}
	if testing.Short() {
		t.Skip("runs a server process and outside tools; left out under -short")
	}
	s := newStudyLinkSite(t)
	s.neverBlock()
	const origin = "https://viewer.example.org"
	post(t, s.hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"api.cors-origins","scope":{"installation":{}},"value":`+quoted(origin)+`}}`)

	path := func(name string) string {
		p, err := filepath.Abs(filepath.Join("..", "receive", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	var originals []string
	for _, f := range ctStudy {
		originals = append(originals, path(f))
	}
	cfg, err := json.Marshal(map[string]any{"base": "http://" + s.listen, "tenant": s.tenant, "key": s.key, "origin": origin,
		"study": ctStudyUID, "originals": originals, "other": otherStudyUID, "other_file": path("MR_small.dcm")})
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", filepath.Join("..", "..", "scripts", "check", "study-link.py"), cfgPath) //nolint:gosec // G204: the operator's interpreter.
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatalf("study-link.py: %v", err)
	}
	// No line of the server's log holds a token, which sits in the path of
	// half the requests the script made.
	if log := s.child.logText(); strings.Contains(log, "nopacslink_") {
		t.Error("the server's log holds a link's token")
	}
}
