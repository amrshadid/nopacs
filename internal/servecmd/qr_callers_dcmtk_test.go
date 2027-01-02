// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestEachCallerMovesWhereItsRuleSaysWithDcmtk guards a Query/Retrieve block
// whose callers have destinations of their own, on a real server process with
// dcmtk's programs: two callers from one address, told apart by title, each
// moves a study to its own destination, whose storescp is called by the title
// the caller called and not the sender's, and each is answered A801 for the
// other's (PS3.4 C.4.2.1.5) as for a title nobody has, with the same words,
// while the audit says which of the two it was. It runs on SQLite.
func TestEachCallerMovesWhereItsRuleSaysWithDcmtk(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and dcmtk's programs; left out under -short")
	}
	scu := storescu(t)
	dcmtk := filepath.Dir(scu)
	for _, tool := range []string{"movescu", "storescp"} {
		if _, err := os.Stat(filepath.Join(dcmtk, tool)); err != nil {
			t.Skip("dcmtk's " + tool + " is not beside storescu")
		}
	}
	dataDir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dataDir); err != nil {
		t.Fatal(err)
	}
	child := startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", dataDir, "--listen", "127.0.0.1:"+strconv.Itoa(freePort(t)))
	waitServing(t, dataDir, child)
	hc := socketClient(dataDir)
	defer hc.CloseIdleConnections()
	roots := filepath.Join(filepath.Dir(dataDir), "roots")
	if err := os.MkdirAll(roots, 0o700); err != nil {
		t.Fatal(err)
	}
	const tenantName = "qrown"
	setting := func(scope, name, value string) {
		post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"`+name+`","scope":`+scope+`,"value":`+quoted(value)+`}}`)
	}
	port := freePort(t)
	setting(`{"installation":{}}`, "storage.directory-roots", "fast="+roots)
	setting(`{"installation":{}}`, "sender.destinations", "127.0.0.1")
	// The one small file fits a disk fuller than the default reserve allows.
	setting(`{"installation":{}}`, "storage.reserve", "1%,1GiB")
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+tenantName+`","databaseType":"DATABASE_TYPE_SQLITE"}`)
	setting(`{"tenant":"`+tenantName+`"}`, "receiver.ports", strconv.Itoa(port))
	setting(`{"tenant":"`+tenantName+`"}`, "receiver.allow-as-received", "true")
	post(t, hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+tenantName+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// The two destinations: dcmtk's storescp, whose debug output names who
	// called it.
	said := map[string]string{}
	for _, d := range []string{"A", "B"} {
		to := freePort(t)
		post(t, hc, "/nopacs.v1.SenderService/CreateSender", `{"tenant":"`+tenantName+`","sender":{"name":"`+strings.ToLower(d)+`","enabled":true,"allowIdentified":true,`+
			`"dimse":{"host":"127.0.0.1","port":`+strconv.Itoa(to)+`,"calledAeTitle":"WS`+d+`","callingAeTitle":"GATEWAY"}}}`)
		dir := t.TempDir()
		said[d] = filepath.Join(dir, "said")
		log, err := os.Create(said[d])
		if err != nil {
			t.Fatal(err)
		}
		scp := exec.CommandContext(ctx, filepath.Join(dcmtk, "storescp"), "-d", "-aet", "WS"+d, "-od", dir, strconv.Itoa(to)) //nolint:gosec // G204: a test's own tool.
		scp.Stdout, scp.Stderr = log, log
		if err := scp.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = scp.Process.Kill(); _ = scp.Wait(); _ = log.Close() }()
	}
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"scanner","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","asReceived":{},"dimse":{"port":`+strconv.Itoa(port)+`,"aeTitle":"ARCHIVE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]},`+
		`"queryRetrieve":{"move":true,"studyRoot":true,"allowIdentified":true,"moveAsCalled":true,"destinations":["a","b"],"callers":[`+
		`{"callingAeTitle":"ONE","addressRange":"127.0.0.1/32","moveDestinations":{"senders":["a"]}},`+
		`{"callingAeTitle":"TWO","addressRange":"127.0.0.1/32","moveDestinations":{"senders":["b"]}}]}}}}`)
	waitWithin(t, "the receiver to be up", 10*time.Second, func() bool {
		return bytes.Contains(post(t, hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+tenantName+`"}`), []byte(`"RECEIVER_STATE_UP"`))
	})
	if out, err := exec.CommandContext(ctx, scu, "-aet", "STORESCU", "-aec", "ARCHIVE", "127.0.0.1", strconv.Itoa(port), //nolint:gosec // G204: a test's own tool.
		filepath.Join("..", "receive", "testdata", "MR_small.dcm")).CombinedOutput(); err != nil {
		t.Fatalf("storescu: %v\n%s", err, out)
	}
	waitArchived(t, hc, tenantName, 1, child)
	var studies struct {
		Studies []struct {
			StudyInstanceUID string `json:"studyInstanceUid"`
		} `json:"studies"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.CatalogService/ListStudies", `{"tenant":"`+tenantName+`","pageSize":100}`), &studies); err != nil || len(studies.Studies) != 1 {
		t.Fatalf("the tenant holds %+v, %v; want the one study", studies, err)
	}

	status := regexp.MustCompile(`DIMSE Status +: (0x[0-9a-f]+)`)
	comment := regexp.MustCompile(`\(0000,0902\) LO \[([^\]]*)\]`)
	move := func(calling, dest string) (last, words string) {
		t.Helper()
		out, _ := exec.CommandContext(ctx, filepath.Join(dcmtk, "movescu"), "-d", "-S", "-aet", calling, "-aec", "ARCHIVE", "-aem", dest, //nolint:gosec // G204: a test's own tool.
			"-k", "QueryRetrieveLevel=STUDY", "-k", "StudyInstanceUID="+studies.Studies[0].StudyInstanceUID, "127.0.0.1", strconv.Itoa(port)).CombinedOutput()
		if m := status.FindAllStringSubmatch(string(out), -1); m != nil {
			last = m[len(m)-1][1]
		} else {
			t.Errorf("movescu of %s to %s read no status:\n%s", calling, dest, out)
		}
		if m := comment.FindStringSubmatch(string(out)); m != nil {
			words = m[1]
		}
		t.Logf("movescu -aet %s -aem %s: status %s, error comment %q", calling, dest, last, words)
		return last, words
	}
	_, unknown := move("ONE", "NOBODY")
	for _, c := range []struct{ calling, dest, want string }{
		{"ONE", "WSA", "0x0000"}, {"ONE", "WSB", "0xa801"}, {"TWO", "WSB", "0x0000"}, {"TWO", "WSA", "0xa801"}, {"ONE", "NOBODY", "0xa801"},
	} {
		got, words := move(c.calling, c.dest)
		if got != c.want {
			t.Errorf("a move of %s to %s is answered %s, want %s", c.calling, c.dest, got, c.want)
		}
		if c.want == "0xa801" && words != unknown {
			t.Errorf("a move of %s to %s is told %q, and one to a title nobody has %q: the caller learns the destination exists", c.calling, c.dest, words, unknown)
		}
	}
	for d, file := range said {
		b, err := os.ReadFile(file) // #nosec G304 -- the test's own file.
		if err != nil {
			t.Fatal(err)
		}
		// storescp names its caller in the request it read and in its answer.
		callers := regexp.MustCompile(`Calling Application Name: +(\S+)`).FindAllSubmatch(b, -1)
		if bytes.Count(b, []byte("Received Store Request")) != 1 || len(callers) == 0 {
			t.Errorf("storescp WS%s was not sent the one instance once:\n%s", d, b)
		}
		for _, c := range callers {
			if string(c[1]) != "ARCHIVE" {
				t.Errorf("storescp WS%s was called by %s, want the title the caller called, ARCHIVE", d, c[1])
			}
		}
	}
	// A refusal's entry is written in batches.
	waitWithin(t, "the audit to say which destinations the callers' rules do not list", 20*time.Second, func() bool {
		audit := post(t, hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"tenant":"`+tenantName+`"},"pageSize":1000}`)
		return bytes.Contains(audit, []byte("does not list the move destination a")) && bytes.Contains(audit, []byte("does not list the move destination b"))
	})
}
