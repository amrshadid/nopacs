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

// The variable of the download package outside check, listed in
// docs/develop/testing.md: the Python, with bagit.py, that runs
// scripts/check/download-package.py.
const pythonPackageEnv = "NOPACS_CHECK_PACKAGE_PYTHON"

// TestDownloadPackagesWithOutsideTools guards download packages against
// tools that are not NoPACs, on a real server process: a tenant that
// archives a public CT study as received makes a tar, a ZIP and a BagIt bag
// of it, and curl (a plain fetch, a resume with -C -, ranges and If-Range),
// tar, unzip, shasum -c, bagit.py --validate and dcmdump read what is
// served; a revoked package answers 410, a token that names nothing 404, and
// a link with a key or a query parameter 401. It runs on SQLite.
func TestDownloadPackagesWithOutsideTools(t *testing.T) {
	python, asked := os.LookupEnv(pythonPackageEnv)
	if !asked {
		t.Skip(pythonPackageEnv + " is not set; `make check-download-package` runs this check with curl, tar, unzip, shasum and bagit.py")
	}
	if python == "" {
		t.Fatal(pythonPackageEnv + " names an interpreter with bagit.py")
	}
	if testing.Short() {
		t.Skip("runs a server process and outside tools; left out under -short")
	}
	scu := storescu(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)

	dataDir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dataDir); err != nil {
		t.Fatal(err)
	}
	listen := "127.0.0.1:" + strconv.Itoa(freePort(t))
	child := startChildEnv(t, []string{childRealEnv + "=1"}, "serve", "--data-dir", dataDir, "--listen", listen)
	waitServing(t, dataDir, child)
	hc := socketClient(dataDir)
	t.Cleanup(hc.CloseIdleConnections)
	roots := filepath.Join(filepath.Dir(dataDir), "roots")
	if err := os.MkdirAll(roots, 0o700); err != nil {
		t.Fatal(err)
	}
	const tenantName = "pkg1"
	post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"storage.directory-roots","scope":{"installation":{}},"value":`+quoted("fast="+roots)+`}}`)
	post(t, hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"`+tenantName+`","databaseType":"DATABASE_TYPE_SQLITE"}`)
	port := freePort(t)
	setting := func(name, value string) {
		post(t, hc, "/nopacs.v1.SettingsService/SetSetting", `{"setting":{"name":"`+name+`","scope":{"tenant":"`+tenantName+`"},"value":`+quoted(value)+`}}`)
	}
	setting("receiver.ports", strconv.Itoa(port))
	setting("receiver.allow-as-received", "true")
	post(t, hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"`+tenantName+`","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(t, hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"`+tenantName+`","receiver":{"name":"scanner","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","asReceived":{},"dimse":{"port":`+strconv.Itoa(port)+`,"aeTitle":"ARCHIVE","allowedCallers":{"rules":[{"callingAeTitle":"STORESCU"}]}}}}`)
	waitWithin(t, "the receiver to be up", 20*time.Second, func() bool {
		return bytes.Contains(post(t, hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"`+tenantName+`"}`), []byte(`"RECEIVER_STATE_UP"`))
	})

	args := []string{"-aet", "STORESCU", "-aec", "ARCHIVE", "127.0.0.1", strconv.Itoa(port)}
	var originals []string
	for _, f := range ctStudy {
		p, err := filepath.Abs(filepath.Join("..", "receive", "testdata", f))
		if err != nil {
			t.Fatal(err)
		}
		originals = append(originals, p)
	}
	if out, err := exec.CommandContext(ctx, scu, append(args, originals...)...).CombinedOutput(); err != nil { //nolint:gosec // G204: a test's own tool and files.
		t.Fatalf("storescu: %v\n%s", err, out)
	}
	waitWithin(t, "the files to be archived", 90*time.Second, func() bool {
		var list struct {
			Receptions []struct {
				Step   string `json:"step"`
				Counts struct {
					FilesArchived string `json:"filesArchived"`
				} `json:"counts"`
			} `json:"receptions"`
		}
		if err := json.Unmarshal(post(t, hc, "/nopacs.v1.ReceptionService/ListReceptions", `{"tenant":"`+tenantName+`","pageSize":1000}`), &list); err != nil {
			t.Fatal(err)
		}
		archived := 0
		for _, x := range list.Receptions {
			if x.Step != "RECEPTION_STEP_DONE" {
				return false
			}
			n, _ := strconv.Atoi(x.Counts.FilesArchived)
			archived += n
		}
		return archived == len(originals)
	})

	var patients struct {
		Patients []struct {
			Label string `json:"label"`
		} `json:"patients"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.CatalogService/ListPatients", `{"tenant":"`+tenantName+`"}`), &patients); err != nil || len(patients.Patients) == 0 {
		t.Fatalf("the catalog's patients: %v, %v", patients, err)
	}
	var refs []string
	for _, p := range patients.Patients {
		refs = append(refs, p.Label)
	}
	var made struct {
		Key    struct{ ID string } `json:"key"`
		Secret string              `json:"secret"`
	}
	if err := json.Unmarshal(post(t, hc, "/nopacs.v1.AccessService/CreateKey", `{"holder":"package check"}`), &made); err != nil || made.Secret == "" {
		t.Fatalf("CreateKey: %v", err)
	}
	post(t, hc, "/nopacs.v1.AccessService/SetGrant", `{"keyId":"`+made.Key.ID+`","scope":{"tenant":"`+tenantName+`"},"role":"ROLE_READER"}`)

	cfg, err := json.Marshal(map[string]any{"base": "http://" + listen, "tenant": tenantName, "key": made.Secret, "originals": originals,
		"references": refs, "dcmdump": filepath.Join(filepath.Dir(scu), "dcmdump")})
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, python, "-I", filepath.Join("..", "..", "scripts", "check", "download-package.py"), cfgPath) //nolint:gosec // G204: the operator's interpreter.
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatalf("download-package.py: %v\n%s", err, child.stderr.String())
	}
	// No line of the server's log holds a link's token, which sits in the
	// path of every request the script made.
	if m := regexp.MustCompile(`/packages/[^"\s]*[A-Za-z0-9_-]{43}`).FindString(child.stderr.String()); m != "" {
		t.Errorf("the server's log holds a link's token: %s", m)
	}
	if !strings.Contains(child.stderr.String(), "GET /packages/{tenant}/{token}/{part}") {
		t.Error("the server's log has no line of a package fetch; the check of the token's absence proved nothing")
	}
}
