// SPDX-License-Identifier: Apache-2.0

package engine

import "github.com/amrshadid/nopacs/internal/deid/profile"

// Retired concept names of a content item.
//
// PS3.15 E.3.4 (Note 3) says the codes of Table E.3.4-1 change as the
// standard and the external coding schemes are maintained, that an
// implementation may keep sending the retired ones, and that a
// de-identifier must still recognize them. Its notable example is the
// change from "SNOMED-RT style" Code Values under the Coding Scheme
// Designators SRT, SNM3 and 99SDM to SNOMED CT numeric Code Values under
// SCT; PS3.16 Annex O, Table O-1 (SNOMED Concept ID to SNOMED ID Mapping)
// gives the equivalence. Only the equivalences of the SCT concepts the
// table lists are kept here: a retired code of any other concept names a
// concept the table does not list under either spelling. The standard
// gives no equivalence for any other retired code (a retired DCM code, say),
// which stays unlisted.

// retiredSchemes are the Coding Scheme Designators PS3.15 E.3.4 names for
// the SNOMED-RT style codes.
var retiredSchemes = map[string]bool{"SRT": true, "SNM3": true, "99SDM": true}

// retiredSNOMED maps the SNOMED ID (SRT) of Table O-1 to its SNOMED CT
// Concept ID, for each SCT concept of Table E.3.4-1.
var retiredSNOMED = map[string]string{
	"DD-60002": "116224001", // Complication of procedure
	"F-02455":  "160476009", // Social / personal history observable
	"F-00033":  "271921002", // Electrocardiogram finding
	"G-C0E3":   "363698007", // Finding site
	"R-42B89":  "371524004", // Clinical report
	"G-D320":   "397898000", // Stop time
	"DF-0070B": "398164008", // Anesthesia finish time
	"G-D321":   "398201009", // Start time
	"DF-0068E": "398325003", // Anesthesia start time
	"PA-30029": "440252007", // Administration of radiopharmaceutical
}

// currentConcept is the concept Table E.3.4-1 knows c by: the SNOMED CT
// concept of a retired SNOMED-RT style code, c itself otherwise.
func currentConcept(c *profile.Concept) *profile.Concept {
	if c == nil || !retiredSchemes[c.Scheme] {
		return c
	}
	if v, ok := retiredSNOMED[c.Value]; ok {
		return &profile.Concept{Scheme: "SCT", Value: v}
	}
	return c
}
