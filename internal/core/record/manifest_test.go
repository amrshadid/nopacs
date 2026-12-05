// SPDX-License-Identifier: Apache-2.0

package record

import (
	"bytes"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
)

// sealedSeries is the series the manifests of these tests list.
var sealedSeries = label.Path{Patient: "P1", Study: "S1", Series: "X1"}

// testManifest returns a manifest of two files of sealedSeries.
func testManifest(t testing.TB) manifest.Manifest {
	t.Helper()
	var m manifest.Manifest
	for i, u := range []string{"1.2.3.4", "1.2.3.5"} {
		k, err := layout.InstanceKey(sealedSeries, u)
		if err != nil {
			t.Fatal(err)
		}
		m.Files = append(m.Files, manifest.File{Key: k, Length: int64(10 + i), Size: int64(10 + i), SHA256: strings.Repeat("ab", 32), SOPInstanceUID: u})
	}
	return m
}

// testMetadata is the digest of the metadata file the manifests of these
// tests are sealed with; metadataBytes is the file the Python check reads.
var (
	metadataBytes = []byte(`{"version":3}` + "\n")
	testMetadata  = sha256.Sum256(metadataBytes)
)

// testManifestKey and otherManifestKey are two tenants' manifest keys, as
// tenantkey.Manifest derives them.
var (
	testManifestKey  = bytes.Repeat([]byte{0x5a}, 32)
	otherManifestKey = bytes.Repeat([]byte{0xa5}, 32)
)

// TestManifestSealVerifies guards a sealed manifest: it reads back through
// manifest.Decode with its seal, under the manifest key version, and
// verifies for its tenant under its key.
func TestManifestSealVerifies(t *testing.T) {
	b, err := SealManifest(testManifest(t), tenantA, testManifestKey, testMetadata)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if m.KeyVersion != ManifestKeyVersion || len(m.MAC) != 64 {
		t.Fatalf("the sealed manifest reads key version %d and MAC %q", m.KeyVersion, m.MAC)
	}
	if err := VerifyManifest(m, tenantA, testManifestKey, testMetadata); err != nil {
		t.Fatalf("the sealed manifest does not verify: %v", err)
	}
}

// TestManifestSealRefuses guards what a rebuild must never take as the
// archive's: a manifest with no seal, sealed for another tenant or under
// another tenant's key, with a file changed, a file added or a file taken
// out, with another MAC, under a key version no derivation has, beside
// another metadata file, or sealed with no key.
func TestManifestSealRefuses(t *testing.T) {
	b, err := SealManifest(testManifest(t), tenantA, testManifestKey, testMetadata)
	if err != nil {
		t.Fatal(err)
	}
	good, err := manifest.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	extra := testManifest(t).Files[0]
	extra.SOPInstanceUID = "1.2.3.6"
	extra.Key, _ = layout.InstanceKey(sealedSeries, extra.SOPInstanceUID)
	cases := map[string]func(m *manifest.Manifest){
		"no seal":        func(m *manifest.Manifest) { m.KeyVersion, m.MAC = 0, "" },
		"length changed": func(m *manifest.Manifest) { m.Files[0].Length, m.Files[0].Size = 99, 99 },
		"sha changed":    func(m *manifest.Manifest) { m.Files[1].SHA256 = strings.Repeat("cd", 32) },
		"file added":     func(m *manifest.Manifest) { m.Files = append(m.Files, extra) },
		"file removed":   func(m *manifest.Manifest) { m.Files = m.Files[:1] },
		"other mac":      func(m *manifest.Manifest) { m.MAC = strings.Repeat("0", 64) },
		"unknown key":    func(m *manifest.Manifest) { m.KeyVersion = 7 },
	}
	for name, change := range cases {
		m := good
		m.Files = append([]manifest.File(nil), good.Files...)
		change(&m)
		if err := VerifyManifest(m, tenantA, testManifestKey, testMetadata); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%s: VerifyManifest = %v, want ErrUnauthenticated", name, err)
		}
	}
	if err := VerifyManifest(good, tenantA, testManifestKey, NoMetadata); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("the manifest verifies beside another metadata file: %v", err)
	}
	if err := VerifyManifest(good, tenantB, testManifestKey, testMetadata); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("the manifest verifies for another tenant: %v", err)
	}
	if err := VerifyManifest(good, tenantA, otherManifestKey, testMetadata); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("the manifest verifies under another tenant's key: %v", err)
	}
	if _, err := SealManifest(testManifest(t), tenantA, nil, testMetadata); err == nil {
		t.Error("a manifest was sealed with no key")
	}
	if err := VerifyManifest(good, "", testManifestKey, testMetadata); err == nil || errors.Is(err, ErrUnauthenticated) {
		t.Errorf("a check with no tenant answered %v, want an error of the caller's", err)
	}
}

// TestManifestSealIsNotARecordMAC guards the message's id field: a
// manifest's id is "manifest", whose length no operation id has, so no
// manifest's message is ever a correction record's.
func TestManifestSealIsNotARecordMAC(t *testing.T) {
	if len(manifestID) == layout.OperationIDLength {
		t.Fatal("the manifest's id has an operation id's length")
	}
}

// TestManifestMACInPython guards the manifest's seal against another
// implementation: scripts/check/record-mac.py, written from the seal's
// description over Python's hmac and hashlib, computes the MAC of a
// manifest this package sealed under a key derived from a tenant's UID key
// (tenantkey.Manifest) with its series' metadata file, from the UID key and
// that file alone, finds it equal, and refuses the manifest for another
// tenant, changed, beside another metadata file and with its seal taken
// out. It runs only when NOPACS_CHECK_RECORD_MAC_PYTHON names
// an interpreter (make check-record-mac).
func TestManifestMACInPython(t *testing.T) {
	python, asked := os.LookupEnv(recordMACPythonEnv)
	if !asked {
		t.Skip(recordMACPythonEnv + " is not set; run make check-record-mac")
	}
	if python == "" {
		t.Fatal(recordMACPythonEnv + " is set but empty: name a Python interpreter")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "..", "scripts", "check", "record-mac.py"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // G302: a directory needs its execute bit to be entered.
		t.Fatal(err)
	}
	uid := bytes.Repeat([]byte{0x3c}, 32)
	keyFile := filepath.Join(dir, "uid.key")
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(uid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// tenantkey.Manifest's derivation, written out: that package imports
	// this one.
	keys, err := hkdf.Key(sha256.New, uid, []byte("nopacs manifest seal salt"), "nopacs manifest seal v1 hmac-sha256", 32)
	if err != nil {
		t.Fatal(err)
	}
	b, err := SealManifest(testManifest(t), tenantA, keys, sha256.Sum256(metadataBytes))
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyManifest(m, tenantA, keys, sha256.Sum256(metadataBytes)); err != nil {
		t.Fatalf("the manifest does not verify in Go: %v", err)
	}
	file := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	meta := filepath.Join(dir, "metadata.json")
	if err := os.WriteFile(meta, metadataBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, "-I", script, keyFile, tenantA, file, meta) //nolint:gosec // G702: the interpreter is the one the person running the test named.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		t.Logf("python: %s", line)
	}
	if err != nil {
		t.Fatalf("record-mac.py: %v\n%s", err, stderr.String())
	}
	if !strings.Contains(string(out), "mac "+m.MAC+"\n") || !strings.Contains(string(out), "refused with its MAC taken out") ||
		!strings.Contains(string(out), "refused beside another metadata file") {
		t.Fatalf("Python computed another MAC than the manifest's %s:\n%s", m.MAC, out)
	}
}

// TestVouchMetadata guards which metadata file read from a storage a writer
// may merge and seal beside: the one the catalog keeps, or one the manifest
// read beside it is sealed with; never another, whether the catalog keeps a
// digest or none, and never on a manifest sealed for another tenant.
func TestVouchMetadata(t *testing.T) {
	b, err := SealManifest(testManifest(t), tenantA, testManifestKey, testMetadata)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	edited := sha256.Sum256([]byte(`{"version":3} ` + "\n"))
	for _, c := range []struct {
		name      string
		got, kept [sha256.Size]byte
		tenant    string
		key       []byte
		vouched   bool
	}{
		{"the catalog's file", edited, edited, tenantA, testManifestKey, true},
		{"the file the manifest is sealed beside, the catalog keeping another", testMetadata, edited, tenantA, testManifestKey, true},
		{"the file the manifest is sealed beside, the catalog keeping none", testMetadata, NoMetadata, tenantA, testManifestKey, true},
		{"another file, the catalog keeping none", edited, NoMetadata, tenantA, testManifestKey, false},
		{"another file, the catalog keeping a third", edited, testMetadata, tenantA, otherManifestKey, false},
		{"the sealed file, for another tenant", testMetadata, NoMetadata, tenantB, testManifestKey, false},
		{"no keys, the catalog keeping none", edited, NoMetadata, tenantA, nil, true},
		{"no keys, the catalog keeping another", edited, testMetadata, tenantA, nil, false},
	} {
		err := VouchMetadata(c.got, c.kept, m, c.tenant, c.key)
		if c.vouched && err != nil {
			t.Errorf("%s: refused: %v", c.name, err)
		}
		if !c.vouched && !errors.Is(err, ErrMetadataUnvouched) {
			t.Errorf("%s: %v, want ErrMetadataUnvouched", c.name, err)
		}
	}
}
