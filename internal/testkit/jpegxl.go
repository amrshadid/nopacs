// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"encoding/json"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// CheckJPEGXL is the outside check of one JPEG XL frame: libjxl's djxl
// decodes the codestream (ISO/IEC 18181) and every sample must equal what
// pydicom reads from the native Part 10 file it was made from, as its bit
// pattern in Bits Stored (scripts/check/jxl-djxl.py). It needs djxl on the
// PATH and Python with pydicom and NumPy, the one NOPACS_PYTHON names or
// python3, and skips the test without them, so it is called after the
// checks that need neither.
func CheckJPEGXL(t testing.TB, codestream, native []byte) {
	t.Helper()
	djxl, err := osexec.LookPath("djxl")
	if err != nil {
		t.Skip("the outside check needs libjxl's djxl on the PATH")
	}
	py, named := os.LookupEnv("NOPACS_PYTHON")
	if !named {
		if py, err = osexec.LookPath("python3"); err != nil {
			t.Skip("no Python: set NOPACS_PYTHON to a Python with pydicom and NumPy")
		}
	}
	if out, err := osexec.Command(py, "-I", "-c", "import pydicom, numpy").CombinedOutput(); err != nil { // #nosec G204 -- the operator's interpreter.
		if named {
			t.Fatalf("NOPACS_PYTHON lacks pydicom or NumPy: %v %s", err, out)
		}
		t.Skip("python3 lacks pydicom or NumPy; set NOPACS_PYTHON for the outside check")
	}
	_, here, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("the source of this package cannot be located")
	}
	script := filepath.Join(filepath.Dir(here), "..", "..", "scripts", "check", "jxl-djxl.py")
	work := t.TempDir()
	stream, dcm := filepath.Join(work, "frame.jxl"), filepath.Join(work, "native.dcm")
	if err := os.WriteFile(stream, codestream, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dcm, native, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := osexec.Command(py, "-I", script, djxl, stream, work, dcm).CombinedOutput() // #nosec G204 -- the repository's script and the test's files.
	if err != nil {
		t.Fatalf("the outside check: %v %s", err, out)
	}
	var got struct {
		Shape, Want []int
		Samples     int
		Differ      int
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("the outside check's output %q: %v", out, err)
	}
	t.Logf("djxl against pydicom: %s", strings.TrimSpace(string(out)))
	if got.Samples == 0 || got.Differ != 0 {
		t.Errorf("djxl's decoding differs from pydicom's pixels of the native file: %s", out)
	}
}
