// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestServeRecordsTheClientRun guards the header Nopacs-Client-Run on the
// real server: a change sent with it is answered, and its audit entry, as
// ListAuditEntries answers it, names the run in client_run and not among
// its details; a value of 129 bytes, one that is not printable ASCII (a
// tab, a letter outside ASCII), an empty one, and the header sent twice
// are each refused as invalid before anything runs, so none of them makes
// the tenant it asked for.
func TestServeRecordsTheClientRun(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process; left out under -short")
	}
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	c := startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", dir)
	waitServing(t, dir, c)
	hc := socketClient(dir)
	defer hc.CloseIdleConnections()
	post := func(procedure, body string, runs ...string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, "http://local"+procedure, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for _, r := range runs {
			req.Header.Add("Nopacs-Client-Run", r)
		}
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	const create = "/nopacs.v1.TenantService/CreateTenant"
	if status, body := post(create, `{"name":"lab","databaseType":"DATABASE_TYPE_SQLITE"}`, "assistant session 7"); status != http.StatusOK {
		t.Fatalf("a change with a client run: %d %s\n%s", status, body, c.logText())
	}
	for name, runs := range map[string][]string{
		"129 bytes":       {strings.Repeat("r", 129)},
		"not ASCII":       {"s\u00e9ance"},
		"a tab":           {"run\tone"},
		"sent twice":      {"one", "two"},
		"an empty header": {""},
	} {
		status, body := post(create, `{"name":"other","databaseType":"DATABASE_TYPE_SQLITE"}`, runs...)
		if status != http.StatusBadRequest || !strings.Contains(body, "invalid_argument") || !strings.Contains(body, "Nopacs-Client-Run") {
			t.Errorf("a client run of %s: %d %s", name, status, body)
		}
	}
	status, body := post("/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"installation":{}},"pageSize":100}`)
	if status != http.StatusOK {
		t.Fatalf("listing the audit: %d %s", status, body)
	}
	var page struct {
		Entries []struct {
			Method    string            `json:"method"`
			Object    string            `json:"object"`
			ClientRun string            `json:"clientRun"`
			Details   map[string]string `json:"details"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatal(err)
	}
	made := 0
	for _, e := range page.Entries {
		if e.Method != create {
			continue
		}
		if e.Object != "tenant/lab" {
			t.Errorf("a refused request made an entry of %q", e.Object)
			continue
		}
		made++
		if e.ClientRun != "assistant session 7" {
			t.Errorf("the change's entry names the run %q, want \"assistant session 7\"", e.ClientRun)
		}
		if _, ok := e.Details["client_run"]; ok {
			t.Errorf("the run is also among the details: %v", e.Details)
		}
	}
	if made != 1 {
		t.Errorf("%d entries of the change, want 1:\n%s", made, body)
	}
}
