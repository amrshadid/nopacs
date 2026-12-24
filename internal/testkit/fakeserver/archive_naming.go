// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"context"
	"errors"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/profile"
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

// identifyingRefusal refuses, as the server does, a receiver r that archives
// as received whose naming rule puts a value identifying a person into its
// labels (naming.Rule.Identifying over PS3.15 Table E.1-1), unless allow; nil
// otherwise. The rule is one checkedNaming kept.
func identifyingRefusal(r *v1.Receiver, allow bool) error {
	if allow || r.GetNaming() == nil || r.GetProfile() != nil {
		return nil
	}
	spec, err := specOf(r.GetNaming())
	if err != nil {
		return err
	}
	rule, err := naming.ParseWithParts(spec, importParts(r.GetImporter()))
	if err != nil {
		return nil
	}
	names := rule.Identifying(func(t naming.Tag) bool { return profile.Identifies(uint32(t)) })
	if len(names) == 0 {
		return nil
	}
	return fault.New(fault.Precondition, "receiver.naming: the rule puts "+strings.Join(names, ", ")+
		" into labels as received, and each identifies a person; write each hashed, such as {#PatientID}, or set allow_identifying_labels to keep the labels readable")
}

// ruleSetIdentifying refuses, as the server does, a rule set one of whose
// archive rules' naming rules would put a value identifying a person into
// the labels of rcv, a receiver that archives as received, unless allow.
func ruleSetIdentifying(rcv *v1.Receiver, rs *v1.RuleSet, allow bool) error {
	for _, a := range rs.GetArchiveRules() {
		if a.GetNaming() == nil {
			continue
		}
		withRule := &v1.Receiver{Naming: a.GetNaming(), Deidentification: rcv.GetDeidentification(), Type: rcv.GetType()}
		if err := identifyingRefusal(withRule, allow); err != nil {
			return fault.New(fault.Precondition, "rule_set: archive rule "+a.GetName()+": "+fault.Message(err))
		}
	}
	return nil
}

// importParts returns the parts an import receiver's path pattern and map
// give a naming rule; none for another receiver or a pattern that does not
// compile.
func importParts(im *v1.ImportReceiver) []string {
	if im == nil {
		return nil
	}
	return naming.ImportGiven(im.GetPathPattern(), im.GetMapGives())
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
	} else if names := output.IdentifyingLabels(withNaming(r, n)); len(names) > 0 && !req.GetAllowIdentifyingLabels() {
		// A rule given to test is judged as saving it would judge it.
		return nil, fault.New(fault.Precondition, "receiver.naming: the rule puts "+strings.Join(names, ", ")+" into labels as received; set allow_identifying_labels to keep them")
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

// withNaming returns a copy of r whose rule is n: the receiver as a change of
// its rule would leave it.
func withNaming(r *v1.Receiver, n *v1.NamingRule) *v1.Receiver {
	c := proto.Clone(r).(*v1.Receiver)
	c.Naming = n
	return c
}
