// SPDX-License-Identifier: Apache-2.0

package naming

// SpecReads returns whether the rule written as s reads the attribute at
// tag t from a file: an attribute a placeholder names, hashed or not; the
// Patient ID and the Issuer of Patient ID for the patient identity; an
// extractor's attribute; and every attribute of the group of a private
// extractor named by its creator, whose block is found through the
// group's creator elements (PS3.5 7.8.1). A preview that sends a file's
// attributes in place of the file sends these first, so a bound on how
// many it sends never cuts one the rule needs. The templates are read each
// alone, without checking their parts against the extractors, so a rule
// whose parts a receiver's layout gives is read too; a template or an
// extractor that does not parse adds nothing (setting the rule refuses
// it).
func SpecReads(s Spec) func(Tag) bool {
	tags := map[Tag]bool{}
	groups := map[uint16]bool{}
	for i, text := range []string{s.Patient, s.Study, s.Series} {
		t, err := parseTemplate(levels[i], text)
		if err != nil {
			continue
		}
		for _, p := range t.pieces {
			switch {
			case p.ident:
				tags[TagPatientID], tags[TagIssuerOfPatientID] = true, true
			case p.attr != "" && p.part == "":
				tags[p.tag] = true
			}
		}
	}
	for _, e := range s.Extractors {
		t, creator, err := parseExtractorAttribute(e.Attribute)
		switch {
		case err != nil:
		case creator != "":
			groups[t.Group()] = true
		default:
			tags[t] = true
		}
	}
	return func(t Tag) bool { return tags[t] || groups[t.Group()] }
}
