// SPDX-License-Identifier: Apache-2.0

package naming

// Preset is a ready-made rule a person starts from and adapts: picked by
// name, shown in full, and stored as the rule it spells out, so a later
// change of a preset never changes a receiver's labels.
type Preset struct {
	// Name picks it: "default", "subject-visit-comments", "bids".
	Name string
	// About says in one line what labels it makes, and when to pick it.
	About string
	// Spec is the rule.
	Spec Spec
}

// The presets' names.
const (
	// PresetDefault is the rule a receiver has until one is set.
	PresetDefault = "default"
	// PresetSubjectVisit reads a subject and a visit an operator typed
	// into Patient Comments as "SUBJECT^VISIT".
	PresetSubjectVisit = "subject-visit-comments"
	// PresetBIDS names labels the way a BIDS dataset names its folders.
	PresetBIDS = "bids"
	// BIDSHashedSeries is the series template a receiver that
	// de-identifies uses in place of the BIDS preset's: it holds no value
	// as received (Rule.Plain), and still numbers the study's series
	// run-01, run-02.
	BIDSHashedSeries = "series_run-{@run:2}"
)

// Presets returns the ready-made rules, in the order a list shows them.
// Each parses (its test rules out one that does not).
func Presets() []Preset {
	return []Preset{
		{
			Name:  PresetDefault,
			About: "keyed hashes only: no label holds a value the sender gave; the rule for a receiver that de-identifies",
			Spec:  DefaultSpec(),
		},
		{
			Name: PresetSubjectVisit,
			About: "the subject and the visit an operator typed into Patient Comments as SUBJECT^VISIT; " +
				"the series by its description, numbered when two share one; both hold values as received that can name a person, " +
				"so a receiver that archives as received takes it only when a person allows identifying labels",
			Spec: Spec{
				Patient: "{subject:clean}",
				Study:   "{subject:clean}_{visit:clean}",
				Series:  "{SeriesDescription:clean:max=64|series}_{@run}",
				Extractors: []Extractor{{
					Attribute: "PatientComments",
					Pattern:   `(?P<subject>[^^]+)\^(?P<visit>[^^]+)`,
				}},
			},
		},
		{
			Name: PresetBIDS,
			About: "sub-<hash of the patient>, ses-01, ses-02 by order of arrival, <description>_run-01 (the BIDS folder words); " +
				"the series label holds the Series Description as received, which can name a person (PS3.15 Table E.1-1), " +
				"so a receiver that archives as received takes it only when a person allows identifying labels, and a receiver " +
				"that de-identifies takes no value unhashed into a label: give either the series template " + BIDSHashedSeries +
				" instead; adapt sub- to a part when the subject is typed into a header",
			Spec: Spec{
				Patient: "sub-{#" + IdentityPlaceholder + "}",
				Study:   "ses-{@visit:2}",
				Series:  "{SeriesDescription:clean:max=64|series}_run-{@run:2}",
			},
		},
	}
}

// PresetSpec returns the rule of the preset named name, and false for a
// name no preset has.
func PresetSpec(name string) (Spec, bool) {
	for _, p := range Presets() {
		if p.Name == name {
			return p.Spec.Clone(), true
		}
	}
	return Spec{}, false
}
