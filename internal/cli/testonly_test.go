// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestTestOnlyPrintsDashForWhatWasNotSaved guards the table a --test-only
// create prints: nothing was made, so Created, Updated and Etag are "-", never
// a time or an etag that reads as if something had been saved.
func TestTestOnlyPrintsDashForWhatWasNotSaved(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("storage", "add", "lab1", "main", "--type", "dir", "--root", "fast")
	for _, args := range [][]string{
		{"receiver", "create", "lab1", "rx", "--storage", "main", "--port", "11112", "--aet", "RX", "--allow-aet", "A", "--test-only", "--verbose"},
		{"storage", "create", "lab1", "second", "--type", "dir", "--root", "fast", "--path", "second", "--test-only", "--verbose"},
	} {
		got := r.run(args...)
		if !strings.Contains(got.stdout, "Created:") {
			t.Fatalf("%v: no Created line: %+v", args, got)
		}
		for _, l := range []string{"Created:", "Updated:", "Etag:"} {
			for _, line := range strings.Split(got.stdout, "\n") {
				if strings.HasPrefix(line, l) && strings.TrimSpace(strings.TrimPrefix(line, l)) != "-" {
					t.Errorf("%v: %q must be a dash", args, line)
				}
			}
		}
	}
}

// TestEtagIsForTheVerbose guards what show prints: the etag a change can be
// guarded with and a feed's place only under --verbose, as a script has them
// in the JSON, so a person reading what a thing is sees neither.
func TestEtagIsForTheVerbose(t *testing.T) {
	r := newArchiveRig(t)
	plain := r.must("storage", "show", "lab1", "main").stdout
	if strings.Contains(plain, "Etag") {
		t.Errorf("storage show prints an etag without --verbose:\n%s", plain)
	}
	loud := r.must("storage", "show", "lab1", "main", "--verbose").stdout
	if !strings.Contains(loud, "Etag:") {
		t.Errorf("storage show --verbose has no etag:\n%s", loud)
	}
	if help := r.must("storage", "update", "--help").stdout; !strings.Contains(help, "show --verbose, or --json") {
		t.Errorf("--if-match's help does not say where the etag is:\n%s", help)
	}
}
