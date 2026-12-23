// SPDX-License-Identifier: Apache-2.0

package output

import (
	"errors"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// NamingSpec returns the naming rule n as written: a preset's rule as this
// program knows it, the default rule for none; false for a preset it does
// not know. The command line and the program read a rule through this one
// conversion.
func NamingSpec(n *v1.NamingRule) (naming.Spec, bool) {
	if n == nil {
		return naming.DefaultSpec(), true
	}
	if n.GetPreset() != "" {
		return naming.PresetSpec(n.GetPreset())
	}
	spec := naming.Spec{Patient: n.GetPatient(), Study: n.GetStudy(), Series: n.GetSeries()}
	for _, e := range n.GetExtractors() {
		spec.Extractors = append(spec.Extractors, naming.Extractor{Attribute: e.GetAttribute(), Pattern: e.GetPattern(), Optional: e.GetOptional()})
	}
	return spec, true
}

// IdentifyingPlaceholders returns the placeholders of the naming rule n that
// put a value identifying a person into labels as received, as the server
// judges them (naming.Rule.Identifying over PS3.15 Table E.1-1). The rule of
// an import receiver im is read with the parts its path pattern and map
// give. The error says why the rule could not be read here: a rule that uses
// a part im does not give (the error names it), or a preset this program does
// not know, which the server alone judges.
func IdentifyingPlaceholders(n *v1.NamingRule, im *v1.ImportReceiver) ([]string, error) {
	spec, ok := NamingSpec(n)
	if !ok {
		return nil, errUnknownPreset
	}
	rule, err := naming.ParseWithParts(spec, naming.ImportGiven(im.GetPathPattern(), im.GetMapGives()))
	if err != nil {
		return nil, err
	}
	return rule.Identifying(func(t naming.Tag) bool { return profile.Identifies(uint32(t)) }), nil
}

// errUnknownPreset is a ready-made rule this program does not list.
var errUnknownPreset = errors.New("a ready-made rule this program does not know")

// IdentifyingLabels returns the placeholders of the naming rule of r that
// put a value identifying a person into its labels as received: none for a
// receiver that de-identifies (its labels take no plain value at all) or
// that has no rule of its own. A receiver with no profile archives as
// received, as the server judges it.
func IdentifyingLabels(r *v1.Receiver) []string {
	if r.GetProfile() != nil || r.GetNaming() == nil {
		return nil
	}
	names, _ := IdentifyingPlaceholders(r.GetNaming(), r.GetImporter())
	return names
}

// IdentifyingWords says what the stored naming rule of a receiver that
// archives as received lets every reader of its labels see, empty when it
// puts nothing identifying into them: labels are never withheld, so a masked
// key, the logs, events, audit entries and webhooks read them as they are.
func IdentifyingWords(r *v1.Receiver) string {
	names := IdentifyingLabels(r)
	if len(names) == 0 {
		return ""
	}
	return "labels hold " + strings.Join(names, ", ") + " as received, read by every key that lists the archive, a masked key's too, " +
		"and by the logs, events, audit entries and webhooks; a hashed placeholder, such as {#" + strings.SplitN(names[0], " of ", 2)[0] + "}, would not"
}
