// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/servecmd"
)

// TestInitJSON guards "init --json": one JSON document with a schema version,
// the data directory, the key file and the master database; it names the
// environment variable of an external master but never its address, and it
// never holds the key, so a script can keep the output in a log.
func TestInitJSON(t *testing.T) {
	dir := shortDir(t)
	out, err := run(t, nil, "init", "--data-dir", dir, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		SchemaVersion int    `json:"schemaVersion"`
		DataDir       string `json:"dataDir"`
		KeyFile       string `json:"keyFile"`
		ServeCommand  string `json:"serveCommand"`
		Master        struct {
			Kind string `json:"kind"`
			Path string `json:"path"`
			Env  string `json:"env"`
		} `json:"master"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("the output is not one JSON document: %v\n%s", err, out)
	}
	if doc.SchemaVersion < 1 || doc.DataDir != dir || doc.KeyFile != filepath.Join(dir, servecmd.KeyFileName) ||
		doc.Master.Kind != "sqlite" || doc.Master.Path != filepath.Join(dir, servecmd.MasterFileName) || doc.Master.Env != "" ||
		!strings.Contains(doc.ServeCommand, "serve --data-dir "+dir) {
		t.Errorf("the report is wrong: %+v", doc)
	}
	keyText, err := os.ReadFile(doc.KeyFile) //nolint:gosec // G304: the test's own key file.
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range strings.Fields(string(keyText)) {
		if len(f) > 16 && strings.Contains(out, f) {
			t.Fatal("init --json printed the key")
		}
	}
	if strings.Contains(out, "Losing it") {
		t.Errorf("the text form leaked into the JSON output:\n%s", out)
	}
}

// TestInitJSONExternalMaster guards that an external master is reported by
// the variable's name only: its address may hold a password.
func TestInitJSONExternalMaster(t *testing.T) {
	dir := shortDir(t)
	other := filepath.Join(filepath.Dir(dir), "elsewhere.db")
	out, err := run(t, map[string]string{"MASTER": "sqlite:" + other}, "init", "--data-dir", dir, "--master-env", "MASTER", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Master struct {
			Kind, Path, Env string
		} `json:"master"`
		ServeCommand string `json:"serveCommand"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if doc.Master.Kind != "external" || doc.Master.Env != "MASTER" || doc.Master.Path != "" || !strings.HasSuffix(doc.ServeCommand, "--master-env MASTER") {
		t.Errorf("the report is wrong: %+v", doc)
	}
	if strings.Contains(out, other) {
		t.Errorf("the address is in the output:\n%s", out)
	}
}

// TestInitRefusesWithoutAsking guards that init takes its answer from its
// flags alone: a directory that already holds an installation is refused
// with an error at once, with the JSON flag too, and nothing is written to
// standard output.
func TestInitRefusesWithoutAsking(t *testing.T) {
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir, "--json"); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, nil, "init", "--data-dir", dir, "--json")
	if err == nil || !strings.Contains(err.Error(), "already holds an installation") {
		t.Fatalf("a second init: %v", err)
	}
	if out != "" {
		t.Errorf("a refused init wrote %q", out)
	}
}
