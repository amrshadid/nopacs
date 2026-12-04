// SPDX-License-Identifier: Apache-2.0

package ruleset

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestParseReadsARuleSetStrictly guards the strict reading of a rule set file:
// the API's RuleSet in JSON is read, the schemaVersion that "route export"
// writes is checked and dropped, and a misspelled field, a schemaVersion of
// another number, a document that is not an object and a file past its bound
// are each refused with a message that names the file.
func TestParseReadsARuleSetStrictly(t *testing.T) {
	rs, err := Parse("rules.json", []byte(`{"schemaVersion":`+strconv.Itoa(output.SchemaVersion)+`,"archiveRules":[{"name":"a","storage":"main"}],"comment":"c"}`))
	if err != nil || len(rs.GetArchiveRules()) != 1 || rs.GetComment() != "c" {
		t.Fatalf("a rule set as export writes it: %v, %v", rs, err)
	}
	for name, c := range map[string]struct {
		content string
		want    string
	}{
		"misspelled": {`{"archiveRule":[]}`, "is not a rule set"},
		"version":    {`{"schemaVersion":999}`, "is not of schemaVersion"},
		"not object": {`[1]`, "is not a JSON object"},
		"too large":  {strings.Repeat(" ", MaxFile+1), "is larger than 4MiB"},
	} {
		_, err := Parse("rules.json", []byte(c.content))
		if err == nil || fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), "rules.json") || !strings.Contains(fault.Message(err), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// TestReadFileReadsAPathAndRefusesAMissingOne guards ReadFile: a file on disk is
// parsed as Parse parses it, and one that is not there says it cannot be read.
func TestReadFileReadsAPathAndRefusesAMissingOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.json")
	if err := os.WriteFile(path, []byte(`{"quarantineUnmatched":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rs, err := ReadFile(path)
	if err != nil || !rs.GetQuarantineUnmatched() {
		t.Fatalf("read: %v, %v", rs, err)
	}
	if _, err := ReadFile(filepath.Join(t.TempDir(), "absent.json")); err == nil || !strings.Contains(fault.Message(err), "cannot read") {
		t.Fatalf("a file that is not there: %v", err)
	}
}
