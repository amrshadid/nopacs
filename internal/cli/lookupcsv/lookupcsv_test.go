// SPDX-License-Identifier: Apache-2.0

package lookupcsv_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/cli/lookupcsv"
)

// TestReadFileReadsHeaderIssuerAndNamespaceAndNamesNoValue guards the file
// format: a header row is skipped, issuer and namespace are kept, and the
// refusal of a bad line names the line and never a value of the file.
func TestReadFileReadsHeaderIssuerAndNamespaceAndNamesNoValue(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.csv")
	if err := os.WriteFile(good, []byte("value,code,issuer,namespace\nP-1,AA1,HOSP,\nP-2,AA2,,ns\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	es, err := lookupcsv.ReadFile(good)
	if err != nil || len(es) != 2 || es[0].GetIssuer().GetIssuer() != "HOSP" || es[1].GetNamespace() != "ns" || es[1].GetCode() != "AA2" {
		t.Fatalf("read %v, %v", es, err)
	}
	bad := filepath.Join(dir, "bad.csv")
	if err := os.WriteFile(bad, []byte("secret-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = lookupcsv.ReadFile(bad)
	if err == nil || strings.Contains(err.Error(), "secret-value") || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("a bad line must be named by its number only: %v", err)
	}
}
