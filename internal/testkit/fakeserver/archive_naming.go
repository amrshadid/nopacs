// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"errors"
	"slices"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// fakeHash is the text every hashed reference renders as in the fake, a
// hash's length and alphabet, answered as "<hash>" as the server answers it
// to a key without the admin role.
var fakeHash = strings.Repeat("z", naming.HashLength)

// fakeHasher is a naming.Hasher that answers fakeHash.
type fakeHasher struct{}

// Hash implements naming.Hasher.
func (fakeHasher) Hash([]byte) string { return fakeHash }

// fakeAttributes is a sample's values by tag.
type fakeAttributes map[naming.Tag]string

// Lookup implements naming.Attributes.
func (a fakeAttributes) Lookup(t naming.Tag) (string, bool) {
	v, ok := a[t]
	return v, ok
}

// specOf returns the rule a message gives, its preset written out.
func specOf(n *v1.NamingRule) (naming.Spec, error) {
	if p := n.GetPreset(); p != "" {
		spec, ok := naming.PresetSpec(p)
		if !ok {
			return naming.Spec{}, fault.New(fault.Invalid, "naming.preset: is not a preset")
		}
		return spec, nil
	}
	spec := naming.Spec{Patient: n.GetPatient(), Study: n.GetStudy(), Series: n.GetSeries()}
	for _, e := range n.GetExtractors() {
		spec.Extractors = append(spec.Extractors, naming.Extractor{Attribute: e.GetAttribute(), Pattern: e.GetPattern(), Optional: e.GetOptional()})
	}
	return spec, nil
}

// checkedNaming parses a rule as a receiver's change would, so a mistake is
// refused with the field, offset and fix the server names, and returns the
// rule as it is kept: a preset written out as the templates it spells. An
// import receiver's rule may also use the parts its path pattern and its map
// give (im).
func checkedNaming(n *v1.NamingRule, im *v1.ImportReceiver) (*v1.NamingRule, error) {
	if n == nil {
		return nil, nil
	}
	spec, err := specOf(n)
	if err != nil {
		return nil, err
	}
	// The rule's own text already begins "naming: ".
	if _, err := naming.ParseWithParts(spec, importParts(im)); err != nil {
		return nil, fault.New(fault.Invalid, err.Error())
	}
	out := &v1.NamingRule{Patient: spec.Patient, Study: spec.Study, Series: spec.Series}
	for _, e := range spec.Extractors {
		out.Extractors = append(out.Extractors, &v1.NamingExtractor{Attribute: e.Attribute, Pattern: e.Pattern, Optional: e.Optional})
	}
	return out, nil
}

// importParts returns the parts an import receiver's path pattern and map
// give a naming rule; none for another receiver or a pattern that does not
// compile.
func importParts(im *v1.ImportReceiver) []string {
	if im == nil {
		return nil
	}
	var parts []string
	if im.GetPathPattern() != "" {
		if _, p, err := naming.CompilePattern(im.GetPathPattern()); err == nil {
			parts = p
		}
	}
	if g := im.GetMapGives(); g != "" && !slices.Contains(parts, g) {
		parts = append(parts, g)
	}
	return parts
}

// TestNaming names the samples by the given rule, the receiver's, or the
// default, every hash answered as "<hash>" and every counter as 1.
func (h receiverHandler) TestNaming(_ context.Context, req *v1.TestNamingRequest) (*v1.TestNamingResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	r, ok := s.arch.receivers[key(req.GetTenant(), req.GetReceiver())]
	if !ok {
		return nil, fault.New(fault.NotFound, "the tenant has no receiver with that name")
	}
	if n := len(req.GetSamples()); n == 0 || n > 20 {
		return nil, fault.New(fault.Invalid, "samples: holds 1 to 20 samples")
	}
	n := req.GetNaming()
	if n == nil {
		n = r.GetNaming()
	}
	rule := naming.Default()
	if n != nil {
		spec, err := specOf(n)
		if err != nil {
			return nil, err
		}
		if rule, err = naming.ParseWithParts(spec, importParts(r.GetImporter())); err != nil {
			return nil, fault.New(fault.Invalid, err.Error())
		}
	}
	out := &v1.TestNamingResponse{}
	for _, sm := range req.GetSamples() {
		a := fakeAttributes{}
		for k, v := range sm.GetValues() {
			t, err := naming.ParseAttribute(k)
			if err != nil {
				return nil, fault.New(fault.Invalid, "samples: names "+k+", which is not an attribute")
			}
			a[t] = v
		}
		res := &v1.NamingResult{}
		path, err := rule.LabelsCounted(a, nil, fakeHasher{}, naming.FixedCounters{})
		var ne *naming.Error
		switch {
		case err == nil:
			mask := func(s string) string { return strings.ReplaceAll(s, fakeHash, "<hash>") }
			res.PatientLabel, res.StudyLabel, res.SeriesLabel = mask(path.Patient), mask(path.Study), mask(path.Series)
		case errors.As(err, &ne):
			word, ok := tenant.LabelFaultWord(ne.Fault)
			if !ok {
				return nil, fault.New(fault.Internal, "the naming rule cannot be run: "+ne.Fault.String())
			}
			res.FaultLabel, res.Fault = ne.Level, word
			if _, perr := naming.ParseAttribute(ne.Attribute); perr == nil {
				res.FaultAttribute = ne.Attribute
			}
		default:
			return nil, fault.Wrap(fault.Internal, err, "the naming rule failed")
		}
		if req.GetShowValues() {
			res.Parts = rule.Parts(a)
		}
		out.Results = append(out.Results, res)
	}
	return out, nil
}

// ListNamingPresets answers the server's presets.
func (h receiverHandler) ListNamingPresets(_ context.Context, req *v1.ListNamingPresetsRequest) (*v1.ListNamingPresetsResponse, error) {
	s := h.s
	err := s.begin(req.GetTenant())
	defer s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := &v1.ListNamingPresetsResponse{}
	for _, p := range naming.Presets() {
		m := &v1.NamingRule{Patient: p.Spec.Patient, Study: p.Spec.Study, Series: p.Spec.Series}
		for _, e := range p.Spec.Extractors {
			m.Extractors = append(m.Extractors, &v1.NamingExtractor{Attribute: e.Attribute, Pattern: e.Pattern, Optional: e.Optional})
		}
		out.Presets = append(out.Presets, &v1.NamingPreset{Name: p.Name, Description: p.About, Rule: m})
	}
	return out, nil
}
