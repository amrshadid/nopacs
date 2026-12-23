// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"regexp"
	"strings"
	"testing"
)

// sectionOf returns the text of one flag section of a help page: from its
// heading to the blank line that ends it, or "" when the heading is absent.
func sectionOf(help, heading string) string {
	_, rest, ok := strings.Cut(help, "\n"+heading+":\n")
	if !ok {
		return ""
	}
	body, _, _ := strings.Cut(rest, "\n\n")
	return body
}

// TestReceiverCreateHelpGroupsFlagsByPurpose guards the sections of the
// receiver's flags: about sixty flags are listed under headings in a fixed
// order, the five a first receiver needs come first, and no flag is lost to an
// unnamed place.
func TestReceiverCreateHelpGroupsFlagsByPurpose(t *testing.T) {
	help := runWith(nil, "receiver", "create", "--help").stdout
	headings := []string{
		"Needed for a first receiver", "DICOM (DIMSE)", "STOW-RS", "Import", "De-identification and routing",
		"Query/Retrieve", "Worklist and MPPS", "Storage commitment", "Rejection notes (IHE IOCM)", "TLS", "Limits", "Other flags",
	}
	last := -1
	for _, h := range headings {
		at := strings.Index(help, "\n"+h+":\n")
		if at < 0 {
			t.Fatalf("the heading %q is missing:\n%s", h, help)
		}
		if at < last {
			t.Errorf("the heading %q is out of order", h)
		}
		last = at
	}
	first := sectionOf(help, "Needed for a first receiver")
	for _, flag := range []string{"--storage", "--port", "--aet", "--allow-aet ", "--enabled"} {
		if !strings.Contains(first, flag) {
			t.Errorf("%s is not under the first section:\n%s", flag, first)
		}
	}
	if strings.Contains(first, "--qr-find") {
		t.Errorf("a Query/Retrieve flag is under the first section")
	}
	if got := sectionOf(help, "Query/Retrieve"); !strings.Contains(got, "--qr-find") || strings.Contains(got, "--wl-find") {
		t.Errorf("Query/Retrieve section wrong:\n%s", got)
	}
	// Only the flags every create shares are left over.
	other := sectionOf(help, "Other flags")
	for _, flag := range regexp.MustCompile(`(?m)^\s+(?:-\w, )?(--[a-z-]+)`).FindAllStringSubmatch(other, -1) {
		switch flag[1] {
		case "--exists-ok", "--help", "--idempotency-key", "--test-only":
		default:
			t.Errorf("%s is not in any section", flag[1])
		}
	}
	if strings.Count(help, "--qr-find")+strings.Count(help, "--wl-mpps") < 2 {
		t.Errorf("a flag disappeared from the help")
	}
}

// TestSenderAndStorageHelpGroupFlags guards the sections of the other two
// commands with flags for more than one type: a directory's and a bucket's
// flags are not one list.
func TestSenderAndStorageHelpGroupFlags(t *testing.T) {
	for _, c := range []struct {
		args     []string
		sections map[string][]string
	}{
		{[]string{"storage", "create", "--help"}, map[string][]string{
			"Both": {"--type", "--capacity"}, "Directory": {"--path", "--root"}, "S3": {"--bucket", "--region", "--endpoint"},
		}},
		{[]string{"storage", "update", "--help"}, map[string][]string{
			"Both": {"--capacity"}, "Directory": {"--path"}, "S3": {"--bucket"},
		}},
		{[]string{"sender", "create", "--help"}, map[string][]string{
			"DICOM (DIMSE)": {"--host", "--called-aet"}, "STOW-RS": {"--url", "--username"}, "TLS": {"--tls-ca-file"},
		}},
		{[]string{"receiver", "update", "--help"}, map[string][]string{
			"Most changed": {"--storage"}, "TLS": {"--no-tls", "--tls-certificate-file"},
		}},
	} {
		help := runWith(nil, c.args...).stdout
		for heading, flags := range c.sections {
			body := sectionOf(help, heading)
			for _, f := range flags {
				// A boolean flag is printed as --flag[=true|false].
				if !strings.Contains(body, f+" ") && !strings.Contains(body, f+"\n") && !strings.Contains(body, f+"[") {
					t.Errorf("%v: %s is not under %q:\n%s", c.args, f, heading, body)
				}
			}
		}
	}
	// Directory flags are not among the bucket's.
	if s3 := sectionOf(runWith(nil, "storage", "create", "--help").stdout, "S3"); strings.Contains(s3, "--path ") {
		t.Errorf("a directory flag is under S3:\n%s", s3)
	}
}

// TestUnsectionedHelpKeepsOneFlagList guards every other command: its flags
// stay under the one heading cobra gives them, with no section heading.
func TestUnsectionedHelpKeepsOneFlagList(t *testing.T) {
	for _, args := range [][]string{{"tenant", "create", "--help"}, {"receiver", "list", "--help"}, {"key", "create", "--help"}} {
		help := runWith(nil, args...).stdout
		if !strings.Contains(help, "\nFlags:\n") || strings.Contains(help, "Other flags:") || strings.Contains(help, "Needed for a first receiver:") {
			t.Errorf("%v: the flag list changed:\n%s", args, help)
		}
		if !strings.Contains(help, "\nGlobal Flags:\n") {
			t.Errorf("%v: the global flags are gone", args)
		}
	}
}

// TestBareNopacsPrintsTheNounMapOffATerminal guards the output of nopacs run
// with no command and no terminal: the usage line, then the commands by task,
// on standard error and exit 2; with --json only the JSON error, which a
// program parses whole.
func TestBareNopacsPrintsTheNounMapOffATerminal(t *testing.T) {
	res := runWith(nil)
	if res.code != 2 || res.stdout != "" {
		t.Fatalf("exit %d, stdout %q", res.code, res.stdout)
	}
	if !strings.HasPrefix(res.stderr, "nopacs: no command (usage: ") {
		t.Errorf("the usage line is not first: %q", res.stderr)
	}
	for _, want := range []string{"The commands, by task:", "Set up a tenant:", "tenant storage profile receiver", "Find and read:", "catalog search topic patient study series", "The installation:", "nopacs <noun> --help"} {
		if !strings.Contains(res.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, res.stderr)
		}
	}
	if js := runWith(nil, "--json"); js.code != 2 || strings.Contains(js.stderr, "The commands, by task") {
		t.Errorf("--json: exit %d, stderr %q", js.code, js.stderr)
	}
}
