// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

// TestStripComments guards the reading of a document with comments: a line
// from // to its end is dropped, a // inside a string (a URL in a reason) is
// kept, an escaped quote does not end a string, and the line breaks stay so
// an error's line is the line the person wrote.
func TestStripComments(t *testing.T) {
	in := "{\n  // note\n  \"reason\": \"see http://x // y \\\" // z\", // trailing\n  \"a\": 1\n}\n"
	want := "{\n  \n  \"reason\": \"see http://x // y \\\" // z\", \n  \"a\": 1\n}\n"
	if got := string(stripComments([]byte(in))); got != want {
		t.Errorf("stripComments:\n%q\nwant\n%q", got, want)
	}
}
