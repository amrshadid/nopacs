// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMCPLocalCommandErrorNamesNoPath guards what an assistant is answered
// when a command of this computer's own files fails: the command and the kind
// of failure, never a path (a key file's, the configuration folder's, the
// home folder's); the person's standard error holds the full text.
func TestMCPLocalCommandErrorNamesNoPath(t *testing.T) {
	r := maskedRig(t)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "conf", "contexts.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dir, "keys", "secret-place", "pending.key")
	// The key file's path goes in as JSON text: a Windows path holds
	// backslashes, which a bare string would leave as invalid escapes.
	qKey, err := json.Marshal(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	doc := `{"version":1,"current":"p","contexts":{"p":{"server":"` + r.env["NOPACS_SERVER"] + `","keyFile":` + string(qKey) + `,"pending":true}}}`
	if err := os.WriteFile(cfg, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"NOPACS_CONFIG": cfg}
	for k, v := range r.env {
		env[k] = v
	}
	m := startMCP(t, env)
	text, isErr := m.tool("key_request_status", `{"action":"key request status"}`)
	if !isErr {
		t.Fatalf("a missing key file was answered as success: %s", text)
	}
	home, _ := os.UserHomeDir()
	for _, leak := range []string{keyFile, "secret-place", filepath.Dir(cfg), dir, home} {
		if leak != "" && strings.Contains(text, leak) {
			t.Errorf("the answer holds %q: %s", leak, text)
		}
	}
	if !strings.Contains(text, "key request status") {
		t.Errorf("the answer does not name the command: %s", text)
	}
	if !strings.Contains(m.stderr.String(), keyFile) {
		t.Errorf("standard error lacks the full text: %s", m.stderr.String())
	}
}

// TestMCPContextsToolRefusesCheck guards the contexts tool: --check reads
// every saved context's key file and calls each server with it, so the
// assistant is told the person runs it.
func TestMCPContextsToolRefusesCheck(t *testing.T) {
	r := maskedRig(t)
	cfg := filepath.Join(t.TempDir(), "contexts.json")
	env := map[string]string{"NOPACS_CONFIG": cfg}
	addContext(t, env, r, "first")
	for k, v := range r.env {
		env[k] = v
	}
	m := startMCP(t, env)
	text, isErr := m.tool("contexts", `{"action":"context list","flags":{"check":true}}`)
	if !isErr || !strings.Contains(text, "nopacs context list --check") {
		t.Errorf("check was not refused with the command: %v %s", isErr, text)
	}
}
