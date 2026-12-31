// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// preparedPythonEnv names the Python, with pydicom, that
// TestAMintedUIDIsArchivedForPydicom runs.
const preparedPythonEnv = "NOPACS_CHECK_PREPARED_PYTHON"

// TestAMintedUIDIsArchivedForPydicom guards a study prepared without a UID
// against another implementation: scripts/check/prepared-pydicom.py writes a
// synthetic file under the UID minted for it, the pipeline archives it under
// the given labels, and pydicom reads the archived file as the one it wrote,
// its Study Instance UID the one minted. It runs when
// NOPACS_CHECK_PREPARED_PYTHON names an interpreter; set, even to nothing, a
// missing interpreter is a failure.
func TestAMintedUIDIsArchivedForPydicom(t *testing.T) {
	python, asked := os.LookupEnv(preparedPythonEnv)
	if !asked {
		t.Skip(preparedPythonEnv + " is not set")
	}
	if python == "" {
		t.Fatal(preparedPythonEnv + " is set but empty: name a Python interpreter with pydicom")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "check", "prepared-pydicom.py"))
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		out, err := exec.Command(python, append([]string{"-I", script}, args...)...).CombinedOutput() //nolint:gosec // G204 G702: the interpreter is the one the person running the test named.
		if err != nil {
			t.Fatalf("prepared-pydicom.py %s: %v\n%s", args[0], err, out)
		}
		if len(out) > 0 {
			t.Logf("pydicom: %s", out)
		}
	}
	e := newPreparedEnv(t, true, envOptions{})
	mint := prepared.Mint(testDeidKeys.UID, tenant.NewStudyID())
	s := e.prepare("cohort-7", "visit-1", mint)
	written := filepath.Join(t.TempDir(), "written.dcm")
	run("write", mint, written)
	b, err := os.ReadFile(written) // #nosec G304 -- the test's own file.
	if err != nil {
		t.Fatal(err)
	}
	_, seriesUID, _ := fileUIDs(t, b)
	e.sendBytes(b, Received)
	e.settle(1)
	e.archivedAt("cohort-7", "visit-1", mint, s.PatientID, s.ID)
	insts, _, err := e.store.SeriesInstances(e.ctx, seriesUID, master.Page{Limit: 10})
	if err != nil || len(insts) != 1 {
		t.Fatalf("%d archived instances, %v; want 1", len(insts), err)
	}
	archived := filepath.Join(t.TempDir(), "archived.dcm")
	if err := os.WriteFile(archived, readObject(t, e.storage, insts[0].Key), 0o600); err != nil {
		t.Fatal(err)
	}
	run("check", written, archived)
}
