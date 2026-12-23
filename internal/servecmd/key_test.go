// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/servecmd"
)

// serveReal starts the real server on dir and returns its socket's client
// and what stops it cleanly.
func serveReal(t *testing.T, dir string) (hc *http.Client, stop func()) {
	t.Helper()
	c := startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", dir)
	waitServing(t, dir, c)
	hc = socketClient(dir)
	return hc, func() {
		t.Helper()
		hc.CloseIdleConnections()
		if err := c.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if code := childExit(t, c); code != 0 {
			t.Fatalf("serve exited %d:\n%s", code, c.logText())
		}
	}
}

// TestKeyRotateCommand guards the commands a person runs, with the real
// server before and after: both refuse while the server runs; status says
// version 1 seals everything; rotate says what it added, what to copy and
// what to change, with no secret and no key; then the server starts, sends
// the sender's credential it opens as it was given, and the audit logs
// verify whole across the two versions.
func TestKeyRotateCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stopping the real server cleanly needs SIGTERM, which Windows cannot send")
	}
	const credential = "a-token-of-the-test"
	var sent atomic.Int64
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+credential {
			sent.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer peer.Close()
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	hc, stop := serveReal(t, dir)
	set := func(name, value string) {
		post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"`+name+`","scope":{"installation":{}},"value":`+quoted(value)+`}}`)
	}
	set("sender.destinations", "127.0.0.1")
	set("sender.allow-plain-http", "true")
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"lab","databaseType":"DATABASE_TYPE_SQLITE"}`)
	post(t, hc, "/nopacs.v1.SenderService/CreateSender", `{"tenant":"lab","sender":{"name":"web","enabled":true,"stow":{"url":`+quoted(peer.URL)+
		`,"authentication":"STOW_AUTHENTICATION_BEARER","credential":"`+credential+`"}}}`)
	for _, verb := range []string{"status", "rotate"} {
		if _, err := run(t, nil, "key", verb, "--data-dir", dir); fault.KindOf(err) != fault.Conflict {
			t.Errorf("key %s beside a running server: %v, want a conflict", verb, err)
		}
	}
	stop()

	out, err := run(t, nil, "key", "status", "--data-dir", dir)
	if err != nil || !strings.Contains(out, "The key file holds version 1; version 1 seals.") || !strings.Contains(out, "tenant lab  version 1: ") {
		t.Fatalf("key status: %v\n%s", err, out)
	}
	out, err = run(t, nil, "key", "rotate", "--data-dir", dir)
	if err != nil {
		t.Fatalf("key rotate: %v", err)
	}
	for _, want := range []string{"Added version 2 to the key file", "The key file holds version 1, 2; version 2 seals.", "tenant lab  version 2: ",
		"Copy the key file to its safe place now", "the credential of each sender and each node"} {
		if !strings.Contains(out, want) {
			t.Errorf("key rotate does not say %q:\n%s", want, out)
		}
	}
	text, err := os.ReadFile(filepath.Join(dir, servecmd.KeyFileName)) //nolint:gosec // G304: the test's own key file.
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(text)), "\n") {
		if key := line[strings.LastIndex(line, " ")+1:]; strings.Contains(out, key) || strings.Contains(out, credential) {
			t.Error("key rotate printed a key or a secret")
		}
	}

	hc, stop = serveReal(t, dir)
	if got := string(post(t, hc, "/nopacs.v1.SenderService/TestSender", `{"tenant":"lab","name":"web"}`)); sent.Load() == 0 {
		t.Errorf("the sender's credential was not sent as it was given after the rotation: %s", got)
	}
	for _, scope := range []string{`{"installation":{}}`, `{"tenant":"lab"}`} {
		if got := string(post(t, hc, "/nopacs.v1.AuditSealService/VerifyAudit", `{"scope":`+scope+`}`)); !strings.Contains(got, `"intact":true`) {
			t.Errorf("the audit log %s after the rotation: %s", scope, got)
		}
	}
	stop()
}

// TestKeyRotateLeavesATenant guards the command's end when a tenant's
// database is not there: it prints what it did and fails, unavailable,
// naming the tenant, so a script does not take it for finished; run again
// with the file back, it finishes, says that it added no version and how to
// replace a key file someone may have seen, which this run did not, and
// exits ExitFinishedEarlier with no error line, its JSON saying the same, so
// a script tells it from a rotation that added a version without reading the
// text.
func TestKeyRotateLeavesATenant(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stopping the real server cleanly needs SIGTERM, which Windows cannot send")
	}
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	hc, stop := serveReal(t, dir)
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"lab","databaseType":"DATABASE_TYPE_SQLITE"}`)
	stop()
	path := filepath.Join(dir, driver.TenantsDir, "lab.db")
	if err := os.Rename(path, path+".away"); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, nil, "key", "rotate", "--data-dir", dir)
	if fault.KindOf(err) != fault.Unavailable || !strings.Contains(fault.Message(err), "tenant lab was left") || !strings.Contains(out, "Added version 2") {
		t.Fatalf("key rotate without a tenant's database: %v\n%s", err, out)
	}
	if err := os.Rename(path+".away", path); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := servecmd.Run(t.Context(), []string{"key", "rotate", "--data-dir", dir}, servecmd.Env{Stdout: &stdout, Stderr: &stderr, Getenv: func(string) string { return "" }})
	out = stdout.String()
	if code != servecmd.ExitFinishedEarlier || stderr.Len() != 0 || !strings.Contains(out, "Finished the rotation to version 2") {
		t.Fatalf("key rotate with it back exits %d, writes %q to standard error:\n%s", code, stderr.String(), out)
	}
	for _, want := range []string{"no version was added", "New download links are signed with version 2", "run key rotate again now: it adds version 3"} {
		if !strings.Contains(out, want) {
			t.Errorf("a rotation that added no version does not say %q:\n%s", want, out)
		}
	}
	stdout.Reset()
	code = servecmd.Run(t.Context(), []string{"key", "rotate", "--data-dir", dir, "--json"}, servecmd.Env{Stdout: &stdout, Stderr: &stderr, Getenv: func(string) string { return "" }})
	var doc struct {
		Schema   int      `json:"schemaVersion"`
		Added    bool     `json:"addedVersion"`
		Earlier  bool     `json:"finishedEarlier"`
		Version  uint32   `json:"version"`
		Older    int64    `json:"valuesOlder"`
		Left     []string `json:"tenantsLeft"`
		KeyFile  string   `json:"keyFile"`
		Resealed *int64   `json:"resealed"`
	}
	if code != 0 || json.Unmarshal(stdout.Bytes(), &doc) != nil || doc.Schema == 0 || !doc.Added || doc.Earlier || doc.Version != 3 || doc.Older != 0 ||
		doc.Left == nil || len(doc.Left) != 0 || doc.KeyFile == "" || doc.Resealed == nil {
		t.Errorf("key rotate --json run again exits %d and prints %+v:\n%s", code, doc, stdout.String())
	}
}

// TestKeyRotateJSONSaysItFinishedEarlier guards the JSON of a rotation that
// only finished an earlier one: addedVersion false, finishedEarlier true,
// the version it sealed under, and the exit status ExitFinishedEarlier; and
// of a rotation that left a tenant: its document on standard output and its
// error as one JSON line on standard error, in nopacs --json's shape, with
// the exit status of its kind.
func TestKeyRotateJSONSaysItFinishedEarlier(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stopping the real server cleanly needs SIGTERM, which Windows cannot send")
	}
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	hc, stop := serveReal(t, dir)
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"lab","databaseType":"DATABASE_TYPE_SQLITE"}`)
	stop()
	path := filepath.Join(dir, driver.TenantsDir, "lab.db")
	if err := os.Rename(path, path+".away"); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := servecmd.Run(t.Context(), []string{"key", "rotate", "--data-dir", dir, "--json"}, servecmd.Env{Stdout: &stdout, Stderr: &stderr, Getenv: func(string) string { return "" }})
	var failed struct {
		Schema int `json:"schemaVersion"`
		Error  struct {
			Message  string `json:"message"`
			ExitCode int    `json:"exitCode"`
			Code     string `json:"code"`
			Reason   string `json:"reason"`
		} `json:"error"`
	}
	if err := json.Unmarshal(stderr.Bytes(), &failed); err != nil || strings.Count(stderr.String(), "\n") != 1 {
		t.Fatalf("a rotation that left a tenant writes no one JSON line on standard error (%v):\n%s", err, stderr.String())
	}
	if code != 9 || failed.Schema == 0 || failed.Error.ExitCode != 9 || failed.Error.Code != "unavailable" || failed.Error.Reason != "UNAVAILABLE" ||
		!strings.Contains(failed.Error.Message, "lab") || !strings.Contains(stdout.String(), `"addedVersion": true`) {
		t.Errorf("a rotation that left a tenant exits %d, writes %+v on standard error and on standard output:\n%s", code, failed, stdout.String())
	}
	if err := os.Rename(path+".away", path); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	code = servecmd.Run(t.Context(), []string{"key", "rotate", "--data-dir", dir, "--json"}, servecmd.Env{Stdout: &stdout, Stderr: &stderr, Getenv: func(string) string { return "" }})
	got := map[string]any{}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("not one JSON document: %v\n%s", err, stdout.String())
	}
	if code != servecmd.ExitFinishedEarlier || stderr.Len() != 0 || got["addedVersion"] != false || got["finishedEarlier"] != true || got["version"] != float64(2) {
		t.Errorf("exits %d, standard error %q, prints %v", code, stderr.String(), got)
	}
}

// spoilSender seals the credential of a tenant's sender again under another
// key file, as an import of an earlier version left it.
func spoilSender(t *testing.T, dir, id, name string) {
	t.Helper()
	st, err := driver.SQLiteTenants{DataDir: dir}.Open(t.Context(), id, name, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	_, foreign, err := secret.NewTransferKey()
	if err != nil {
		t.Fatal(err)
	}
	n, err := st.(master.SealedStore).ResealValues(t.Context(), func(v master.SealedValue) ([]byte, error) {
		if v.Kind != master.SealedSenderCredential {
			return nil, nil
		}
		return foreign.Seal("another place", []byte("a credential"))
	}, master.AuditEntry{ID: "spoil", Time: time.Now().UTC(), LocalUser: "test", Method: "Test", Outcome: master.OutcomeDone})
	if err != nil || n != 1 {
		t.Fatalf("spoiled %d credentials: %v", n, err)
	}
}

// TestKeyRotateSaysWhatToDo guards what the program prints about a value that
// does not open, in status and in rotate: the steps on standard output, each
// on a line of its own, and one line on standard error, with exit code 5. In
// a tenant that is fenced the first step is to take it back: the server
// refuses the remedy until then, and after it and the remedy the rotation
// goes through.
func TestKeyRotateSaysWhatToDo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stopping the real server cleanly needs SIGTERM, which Windows cannot send")
	}
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	hc, stop := serveReal(t, dir)
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"sender.destinations","scope":{"installation":{}},"value":"127.0.0.1"}}`)
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"lab","databaseType":"DATABASE_TYPE_SQLITE"}`)
	post(t, hc, "/nopacs.v1.SenderService/CreateSender", `{"tenant":"lab","sender":{"name":"web","stow":{"url":"https://127.0.0.1:9/dicom",`+
		`"authentication":"STOW_AUTHENTICATION_BEARER","credential":"a-token"}}}`)
	stop()
	m, err := driver.OpenMaster(t.Context(), driver.SQLiteScheme+filepath.Join(dir, "master.db"))
	if err != nil {
		t.Fatal(err)
	}
	row, err := m.TenantByName(t.Context(), "lab")
	if err != nil {
		t.Fatal(err)
	}
	spoilSender(t, dir, row.ID, "lab")
	err = m.SetTenantState(t.Context(), row.ID, master.StateFenced, "another installation owns a storage",
		master.AuditEntry{ID: "fence", Time: time.Now().UTC(), LocalUser: "test", Method: "Test", Outcome: master.OutcomeDone}, master.LocalOperator())
	if err = errors.Join(err, m.Close()); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"status", "rotate"} {
		var out, errs bytes.Buffer
		code := servecmd.Run(t.Context(), []string{"key", verb, "--data-dir", dir}, servecmd.Env{Stdout: &out, Stderr: &errs, Getenv: func(string) string { return "" }})
		if code != 5 || strings.Count(errs.String(), "\n") != 1 || strings.Contains(errs.String(), "?") {
			t.Errorf("key %s exits %d and writes to standard error %q, want 5 and one whole line", verb, code, errs.String())
		}
		lines := strings.Split(out.String(), "\n")
		for _, want := range []string{"  does not open: tenant lab: sender credential web", "  Start the server.",
			"    nopacs tenant reclaim lab, on the server's machine, when its storages are still this installation's",
			"    sender credential: nopacs sender update TENANT NAME --credential-file FILE, or nopacs sender delete TENANT NAME",
			"  Then stop the server and run nopacs-server key rotate."} {
			if !slices.Contains(lines, want) {
				t.Errorf("key %s does not print the line %q:\n%s", verb, want, out.String())
			}
		}
	}

	hc, stop = serveReal(t, dir)
	const give = `{"tenant":"lab","sender":{"name":"web","stow":{"credential":"a-token"}},"updateMask":"stow.credential"}`
	if status, body := postOnce(t, hc, "/nopacs.v1.SenderService/UpdateSender", give); status == http.StatusOK || !strings.Contains(string(body), "TENANT_FENCED") {
		t.Errorf("giving the credential again in a fenced tenant answered %d %s, want it refused", status, body)
	}
	post(t, hc, "/nopacs.v1.TenantService/ReclaimTenant", `{"name":"lab"}`)
	post(t, hc, "/nopacs.v1.SenderService/UpdateSender", give)
	stop()
	if out, err := run(t, nil, "key", "rotate", "--data-dir", dir); err != nil || !strings.Contains(out, "Added version 2") {
		t.Errorf("key rotate after what it said: %v\n%s", err, out)
	}
}
