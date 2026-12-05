// SPDX-License-Identifier: Apache-2.0

package cli

import (
	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/profiledoc"
)

// A profile's file form is JSON with "//" comments allowed; the reading of
// it, the commented template and the wording of a refused document are
// profiledoc's, shared with the interactive program, so a document reads
// the same whichever opens it.

// stripComments removes the "//" comments of a document, leaving every
// character inside a string alone, and keeps the line breaks so an error's
// line still points at the line the person wrote.
func stripComments(b []byte) []byte { return profiledoc.StripComments(b) }

// parseDocument reads a document in its file form, comments allowed.
func parseDocument(b []byte) (*v1.ProfileDocument, error) { return profiledoc.Parse(b) }

// profileExample is a document to start from, for a profile that has no rules
// of its own: its bases, an empty list of rules, and comments that say what a
// rule holds and show one. The comments are not part of the document.
func profileExample(bases []string) []byte { return profiledoc.Example(bases) }

// documentProblem words the refusal of a document's file form for a person:
// the library's prefixes dropped; and for a field the message does not have,
// the place it was written at and the fields that place does have, then where
// the page that explains them is.
func documentProblem(raw []byte, err error) string { return profiledoc.Problem(raw, err) }
