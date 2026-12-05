// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestAuditExportWritesAPrivateFileAndKeepsAnExistingOne guards the export at
// three sizes: the file is written whole and readable by its owner alone, the
// screen says its path and counts, and an export to a path that holds a file
// is refused in the command line's words with the file untouched, whatever
// is typed: as with the command line's --out, an export never replaces one.
func TestAuditExportWritesAPrivateFileAndKeepsAnExistingOne(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		path := filepath.Join(t.TempDir(), "audit.jsonl")
		r := newRig(t, w, h, addAuditMix)
		r.key("4", "x")
		r.expect("Export the audit log of the installation", "$ nopacs audit export [--from-seq SEQ]", "File")
		r.submit()
		r.expect("name the file to write")
		r.put(lblExportFile, path)
		r.submit()
		r.expect("Exported the audit log of the installation", "Entries", "Checkpoints", "Last digest")
		first, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("the export was not written: %v", err)
		}
		if !strings.Contains(string(first), `"installationId"`) || strings.Count(string(first), "\n") < 2 {
			t.Errorf("the file is not an export (a header, entries, checkpoints):\n%s", first)
		}
		if err := testkit.CheckPrivateFile(path); err != nil {
			t.Errorf("the export is not readable by its owner alone: %v", err)
		}
		if got := r.calls("ExportAudit"); got != 1 {
			t.Fatalf("%d exports were asked for", got)
		}
		// The same path again: kept, said so, nothing asked of the server.
		r.key("esc", "x")
		r.put(lblExportFile, path)
		r.submit()
		r.expectJoined("writing the export never replaces a file")
		r.refuse("Replace", "type replace")
		if err := os.WriteFile(path, []byte("earlier\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r.submit()
		if got, _ := os.ReadFile(path); string(got) != "earlier\n" {
			t.Errorf("an export replaced a file: %q", got)
		}
		if got := r.calls("ExportAudit"); got != 1 {
			t.Errorf("a refused export asked the server %d times", got)
		}
		left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".*.part"))
		if len(left) != 0 {
			t.Errorf("temporary files were left: %v", left)
		}
	})
}

// TestAuditExportRefusesWhatIsWrongBeforeAsking guards the checks made before
// anything is sent: a range backwards, a seq that is not a number, a path that
// is a directory.
func TestAuditExportRefusesWhatIsWrongBeforeAsking(t *testing.T) {
	r := newRig(t, 100, 30, addAuditMix)
	r.key("4", "x")
	r.put(lblExportFile, filepath.Join(t.TempDir(), "a.jsonl"))
	r.put(lblExportFrom, "9")
	r.put(lblExportTo, "3")
	r.submit()
	r.expect("the last seq is below the first")
	r.put(lblExportFrom, "x")
	r.submit()
	r.expect("whole number of 0 or more")
	r = newRig(t, 100, 30, addAuditMix)
	r.key("4", "x")
	r.put(lblExportFile, t.TempDir())
	r.submit()
	r.expectJoined("writing the export never replaces a file")
	if got := r.calls("ExportAudit"); got != 0 {
		t.Errorf("refused exports asked the server %d times", got)
	}
}

// TestAuditExportIsNotOfferedToAMaskedKey guards that a key masked by its
// holder is offered the public keys but not the export, whose entries name who
// did what.
func TestAuditExportIsNotOfferedToAMaskedKey(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(addLab))
	r.key("enter", "enter")
	r.expect("Tenant lab1")
	r.key("A")
	r.expect("Audit log of tenant lab1")
	r.key("x")
	r.refuse("Export the audit log")
	r.key("p")
	r.expect("Audit public keys")
}

// TestAuditPublicKeysShowThePEM guards the keys' screen: each key with its
// installation, its version and whether it signs now, and the PEM a person
// copies, one line to a row.
func TestAuditPublicKeysShowThePEM(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addAuditMix)
		r.key("4", "p")
		r.expect("Audit public keys", "inst-fake-1", "signs the checkpoints made now", "BEGIN PUBLIC KEY", "$ nopacs audit public-key")
	})
}
