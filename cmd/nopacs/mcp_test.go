// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// mcpTestKey is a made-up key the fake accepts because the test says so; it
// is not a credential.
const mcpTestKey = "nopacs_k00000000001_" + "SSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSS"

// buildNopacs builds the command line into a temporary directory.
func buildNopacs(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "nopacs")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// mcpFake serves a fake over TLS whose caller is key k00000000001, masked
// or not, with the reader role on lab1 and one series, and returns the
// environment that reaches it.
func mcpFake(t *testing.T, masked bool) []string {
	t.Helper()
	fake := fakeserver.New()
	fake.RequireKey = mcpTestKey
	fake.CallerKeyID = "k00000000001"
	fake.AddKey(&v1.Key{Id: "k00000000001", Holder: "review agent", Masked: masked})
	fake.SetCallerMasked(masked)
	fake.AddTenant(&v1.Tenant{Name: "lab1", DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE, State: v1.TenantState_TENANT_STATE_READY})
	fake.AddGrant("k00000000001", &v1.Scope{Kind: &v1.Scope_Tenant{Tenant: "lab1"}}, v1.Role_ROLE_READER)
	fake.AddPatient("lab1", &v1.Patient{Label: "pat-01", StudyCount: 1})
	fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "3", Modality: "MR", SeriesDescription: "t1 mprage"},
		&fakeserver.Instance{ID: "i1", JSON: `{"00080060":{"vr":"CS","Value":["MR"]},"0008103E":{"vr":"LO","Value":["t1 mprage"]}}`})
	fake.SetSearchRows(nil, nil, []*v1.Series{{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "3", Modality: "MR"}})
	addr := fake.ServeTLS(t)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, fake.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	return []string{"NOPACS_SERVER=" + addr, "NOPACS_KEY=" + mcpTestKey, "NOPACS_CA_FILE=" + ca, "HOME=" + t.TempDir(), "XDG_CONFIG_HOME=" + t.TempDir()}
}

// TestMCPOverStdio guards "nopacs mcp" as a host runs it: the built binary as
// a child process with a masked key, driven over its standard streams by
// the earlier revisions' handshake (initialize, then tools and resources
// without _meta) and by the stateless revision (server/discover with
// _meta). Standard output holds only protocol messages, each one line; the
// process ends with exit 0 when its input closes. With a key that is not
// masked it refuses to start: exit 3, nothing on standard output.
func TestMCPOverStdio(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary; skipped with -short")
	}
	bin := buildNopacs(t)

	cmd := exec.Command(bin, "mcp")
	cmd.Env = mcpFake(t, true)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	out := bufio.NewScanner(stdoutPipe)
	out.Buffer(make([]byte, 0, 1<<20), 4<<20)
	exchange := func(line string) map[string]any {
		t.Helper()
		t.Logf("-> %s", line)
		if _, err := io.WriteString(stdin, line+"\n"); err != nil {
			t.Fatalf("writing: %v", err)
		}
		if !out.Scan() {
			t.Fatalf("no answer; stderr:\n%s", stderr.String())
		}
		shown := out.Text()
		if len(shown) > 300 {
			shown = shown[:300] + "..."
		}
		t.Logf("<- %s", shown)
		var m map[string]any
		if err := json.Unmarshal(out.Bytes(), &m); err != nil {
			t.Fatalf("standard output holds a line that is not JSON: %q", out.Text())
		}
		return m
	}
	text := func(m map[string]any) string {
		t.Helper()
		res, ok := m["result"].(map[string]any)
		if !ok {
			t.Fatalf("not a result: %v", m)
		}
		return res["content"].([]any)[0].(map[string]any)["text"].(string)
	}

	init := exchange(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	if v := init["result"].(map[string]any)["protocolVersion"]; v != "2025-11-25" {
		t.Errorf("initialize answered %v", v)
	}
	if _, err := io.WriteString(stdin, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if n := len(exchange(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)["result"].(map[string]any)["tools"].([]any)); n != 56 {
		t.Errorf("%d tools, want 56 (the reads, the views, the prepared records, the study links, the dataset snapshots, the disc tools, upload_files, the local tools, download_data, send_data, the command runners, command_help)", n)
	}
	if s := text(exchange(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_patients","arguments":{"tenant":"lab1"}}}`)); !strings.Contains(s, `"label":"pat-01"`) {
		t.Errorf("list_patients: %s", s)
	}
	if s := text(exchange(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"search","arguments":{"tenant":"lab1","condition":"Modality == \"MR\""}}}`)); !strings.Contains(s, `"modality":"MR"`) {
		t.Errorf("search: %s", s)
	}
	if s := text(exchange(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"series_metadata","arguments":{"tenant":"lab1","patient":"pat-01","study":"stu-01","series":"3","attributes":["SeriesDescription"]}}}`)); !strings.Contains(s, `"0008103E"`) || strings.Contains(s, `"00080060"`) {
		t.Errorf("series_metadata: %s", s)
	}
	refused := exchange(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"list_series","arguments":{"tenant":"other"}}}`)
	if s := text(refused); refused["result"].(map[string]any)["isError"] != true || !strings.Contains(s, "list series: ") {
		t.Errorf("a refused call: %v", refused)
	}
	read := exchange(`{"jsonrpc":"2.0","id":7,"method":"resources/read","params":{"uri":"nopacs://guide/conditions"}}`)
	if c := read["result"].(map[string]any)["contents"].([]any)[0].(map[string]any); c["mimeType"] != "text/markdown" || !strings.Contains(c["text"].(string), "every LEVEL") {
		t.Errorf("resources/read: %v", c)
	}
	disc := exchange(`{"jsonrpc":"2.0","id":8,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	if res := disc["result"].(map[string]any); res["resultType"] != "complete" || res["supportedVersions"].([]any)[0] != "2026-07-28" {
		t.Errorf("server/discover: %v", res)
	}
	_ = stdin.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("nopacs mcp ended with %v; stderr:\n%s", err, stderr.String())
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("nopacs mcp did not end after its input closed")
	}
	t.Logf("standard error:\n%s", stderr.String())
	if strings.Contains(stderr.String(), "mprage") || strings.Contains(stderr.String(), mcpTestKey) {
		t.Errorf("standard error holds a value or the key:\n%s", stderr.String())
	}

	plain := exec.Command(bin, "mcp")
	plain.Env = mcpFake(t, false)
	var pout, perr bytes.Buffer
	plain.Stdin, plain.Stdout, plain.Stderr = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), &pout, &perr
	err = plain.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 || pout.Len() != 0 || !strings.Contains(perr.String(), "is not masked") {
		t.Errorf("a plain key: %v, stdout %q, stderr %q", err, pout.String(), perr.String())
	}
}
