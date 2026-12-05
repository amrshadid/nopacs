// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/naming"
)

// namingSpecOf returns the naming rule a message gives: its templates and
// extractors, or the preset it names written out (NamingRule.preset), which
// comes alone. Whether the rule parses is the receiver's to check
// (tenant.Receiver.Validate), with the parts its type gives.
func namingSpecOf(field string, n *v1.NamingRule) (naming.Spec, error) {
	if name := n.GetPreset(); name != "" {
		if n.GetPatient() != "" || n.GetStudy() != "" || n.GetSeries() != "" || len(n.GetExtractors()) > 0 {
			return naming.Spec{}, invalid(field+".preset", "comes alone, with no template and no extractor")
		}
		spec, ok := naming.PresetSpec(name)
		if !ok {
			var names []string
			for _, p := range naming.Presets() {
				names = append(names, p.Name)
			}
			return naming.Spec{}, invalid(field+".preset", "is not a preset; the presets are "+strings.Join(names, ", "))
		}
		return spec, nil
	}
	if len(n.GetExtractors()) > naming.MaxExtractors {
		return naming.Spec{}, invalid(field+".extractors", "holds at most "+strconv.Itoa(naming.MaxExtractors)+" extractors")
	}
	spec := naming.Spec{Patient: n.GetPatient(), Study: n.GetStudy(), Series: n.GetSeries()}
	for _, e := range n.GetExtractors() {
		spec.Extractors = append(spec.Extractors, naming.Extractor{Attribute: e.GetAttribute(), Pattern: e.GetPattern(), Optional: e.GetOptional()})
	}
	return spec, nil
}

// namingRuleMessage returns a naming rule as the contract writes it; nil
// for none.
func namingRuleMessage(s *naming.Spec) *v1.NamingRule {
	if s == nil {
		return nil
	}
	n := &v1.NamingRule{Patient: s.Patient, Study: s.Study, Series: s.Series}
	for _, e := range s.Extractors {
		n.Extractors = append(n.Extractors, &v1.NamingExtractor{Attribute: e.Attribute, Pattern: e.Pattern, Optional: e.Optional})
	}
	return n
}
