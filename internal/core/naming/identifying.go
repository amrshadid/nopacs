// SPDX-License-Identifier: Apache-2.0

package naming

import "strings"

// Identifying returns the placeholders Plain lists whose value is read from
// an attribute that identifies reports true for, as Plain writes them
// ("PatientID", or "site of PatientComments" for an extractor's part), each
// once, in the order of the labels. A label is never withheld: it reaches
// every key that may list the archive, a masked one's included, every log,
// event, audit entry and webhook. So a receiver that archives as received,
// which may put values into labels as they are, is told which of them
// identify a person before such a rule is set. Whether an attribute
// identifies is the caller's to say (the attributes PS3.15 Table E.1-1 has
// the Basic Profile remove, empty or replace, read from the DICOM library's
// copy of the table); the core keeps no list of its own. A part an import's
// path gives names no attribute and is not listed; a filtered placeholder is,
// since a year of birth still narrows who a patient is.
func (r *Rule) Identifying(identifies func(Tag) bool) []string {
	var out []string
	seen := map[string]bool{}
	r.eachPlain(func(_ template, p piece, name string) bool {
		var t Tag
		switch {
		case p.given:
			return true
		case p.part != "":
			t = r.extractors[p.ext].tag
		default:
			t = p.tag
		}
		if identifies(t) && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
		return true
	})
	return out
}

// PlaceholderForms writes a placeholder as Plain and Identifying name it
// ("PatientID", or "site of PatientComments" for an extractor's part) as a
// template writes it plainly and hashed.
func PlaceholderForms(name string) (plain, hashed string) {
	if part, attr, ok := strings.Cut(name, " of "); ok {
		return "{" + part + "} (a part of " + attr + ")", "{#" + part + "}"
	}
	return "{" + name + "}", "{#" + name + "}"
}
