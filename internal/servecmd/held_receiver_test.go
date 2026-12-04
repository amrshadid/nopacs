// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestAMovedTenantReleasesItsPort guards a tenant handed away by nopacs
// tenant export: its DICOM receiver stops listening, so another program
// (the installation that imports the tenant) can bind the port and a
// modality's storescu is refused at connection instead of being answered
// a transient reject it retries without end; its health says down, naming
// the move. A reclaim starts the receiver again, and it archives.
func TestAMovedTenantReleasesItsPort(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and sends a study over the network; left out under -short")
	}
	scu := storescu(t)
	ct := corpusFile(t, "ct2n-6293.dcm")
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	roots := filepath.Join(filepath.Dir(dir), "roots")
	if err := os.MkdirAll(roots, 0o700); err != nil {
		t.Fatal(err)
	}
	const tn = "lab1"
	port := freePort(t)
	srv := startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", dir)
	waitServing(t, dir, srv)
	hc := socketClient(dir)
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"storage.directory-roots","scope":{"installation":{}},"value":`+quoted("fast="+roots)+`}}`)
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+tn+`","databaseType":"DATABASE_TYPE_SQLITE"}`)
	for name, value := range map[string]string{"receiver.ports": strconv.Itoa(port), "receiver.allow-as-received": "true"} {
		post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"`+name+`","scope":{"tenant":"`+tn+`"},"value":"`+value+`"}}`)
	}
	post(t, hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+tn+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tn+`","receiver":{"name":"scanner","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","dimse":{"port":`+strconv.Itoa(port)+`,"aeTitle":"ARCHIVE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]}}}}`)
	receivers := func() []byte {
		return post(t, hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+tn+`"}`)
	}
	waitWithin(t, "the receiver to be up", 10*time.Second, func() bool { return bytes.Contains(receivers(), []byte(`"RECEIVER_STATE_UP"`)) })

	exportFile, keyFile := filepath.Join(t.TempDir(), "lab1.export"), filepath.Join(t.TempDir(), "lab1.key")
	if code, out, errOut := nopacs(t.Context(), dir, "tenant", "export", tn, "--out", exportFile, "--key-out", keyFile); code != 0 {
		t.Fatalf("tenant export: exit %d\n%s\n%s", code, out, errOut)
	}
	// The supervisor looks at the tenant's state at least every 5 seconds;
	// 15 leaves room for a loaded machine.
	waitWithin(t, "the receiver to be down naming the move", 15*time.Second, func() bool {
		b := receivers()
		return bytes.Contains(b, []byte(`"RECEIVER_STATE_DOWN"`)) && bytes.Contains(b, []byte("handed to another installation"))
	})
	// The address the receiver bound, every interface: on macOS a bind to
	// one address beside another program's bind to every interface succeeds,
	// and would prove nothing.
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		t.Fatalf("the moved tenant's port is still held: %v", err)
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	sendConnectionRefused(t, scu, port, ct)

	if code, out, errOut := nopacs(t.Context(), dir, "tenant", "reclaim", tn); code != 0 {
		t.Fatalf("tenant reclaim: exit %d\n%s\n%s", code, out, errOut)
	}
	waitWithin(t, "the receiver to be up after the reclaim", 15*time.Second, func() bool { return bytes.Contains(receivers(), []byte(`"RECEIVER_STATE_UP"`)) })
	sendFiles(t, scu, port, ct)
	hc.CloseIdleConnections()
	stopServer(t, srv)
}

// sendConnectionRefused sends a file with storescu to port and fails the
// test unless the connection itself is refused: no association is
// answered, accepted or rejected.
func sendConnectionRefused(t *testing.T, scu string, port int, file string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, scu, "-v", "-aet", "STORESCU", "-aec", "ARCHIVE", "127.0.0.1", strconv.Itoa(port), file).CombinedOutput() //nolint:gosec // G204: a test's own tool and file.
	if err == nil || !strings.Contains(strings.ToLower(string(out)), "connection refused") || bytes.Contains(out, []byte("Association Accepted")) || bytes.Contains(out, []byte("Association Rejected")) {
		t.Fatalf("storescu was not refused at connection: %v\n%s", err, out)
	}
}
