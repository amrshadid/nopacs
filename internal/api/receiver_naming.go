// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

const (
	// MaxNamingSamples is the most sample files one TestNaming names: a
	// test of a rule, not a batch job.
	MaxNamingSamples = 20
	// MaxNamingSampleValues is the most attributes one sample gives: the
	// text attributes of a file's top level, which the command line sends
	// in place of the file; a rule reads far fewer.
	MaxNamingSampleValues = 512
	// maskedHash is what a hashed reference is answered as to a key
	// without the tenant's admin role: the hash of a value the caller
	// gives would let it test guesses of a patient's identifiers against
	// the archive's labels.
	maskedHash = "<hash>"
)

// standInHash is the hash text a test of a rule renders for every hashed
// reference when the caller may not see hashes, replaced by maskedHash in
// the answer: a hash's length and alphabet, so the label is held to the
// same rule it would meet with the real key.
var standInHash = strings.Repeat("z", naming.HashLength)

// standInHasher is a naming.Hasher that answers standInHash for every
// value.
type standInHasher struct{}

// Hash implements naming.Hasher.
func (standInHasher) Hash([]byte) string { return standInHash }

// sampleAttributes is one sample's values, by tag, as naming.Attributes.
type sampleAttributes map[naming.Tag]string

// Lookup implements naming.Attributes.
func (a sampleAttributes) Lookup(t naming.Tag) (string, bool) {
	v, ok := a[t]
	return v, ok
}

// mayReadHashes reports whether the caller of d may be answered the keyed
// hash of a value it gives: an admin on the tenant the request is in, or on
// the installation, and never a masked key. A hash of a guessed value
// compared with a label confirms the guess, which is a code lookup's power
// (DeidService.Code), an admin's.
func mayReadHashes(d access.Decision) bool {
	if d.Masked() {
		return false
	}
	p := d.Principal()
	if p.Role(master.Installation).Includes(master.RoleAdmin) {
		return true
	}
	ref, ok := d.Tenant()
	return ok && p.Role(master.TenantScope(ref.ID)).Includes(master.RoleAdmin)
}

// TestNaming runs a naming rule over the caller's sample values and answers
// the labels each would get, or the fault that would hold it. It writes
// nothing and reserves no number.
func (s receiverService) TestNaming(ctx context.Context, req *v1.TestNamingRequest) (*v1.TestNamingResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.ReceiverServiceTestNamingProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := itemName("receiver", req.GetReceiver()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if n := len(req.GetSamples()); n == 0 || n > MaxNamingSamples {
		return nil, c.failIn(d, st, invalid("samples", "holds 1 to "+strconv.Itoa(MaxNamingSamples)+" samples"))
	}
	rcv, err := lookupReceiver(ctx, p, req.GetReceiver())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if n := req.GetNaming(); n != nil {
		spec, err := namingSpecOf("naming", n)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		// Checked as a change of the receiver would check it: the parts
		// its type gives, and no plain value at a receiver that
		// de-identifies.
		rcv.Naming = &spec
		if err := rcv.Validate(); err != nil {
			return nil, c.failIn(d, st, fieldOf("naming", err))
		}
	}
	rule, err := rcv.NamingRule()
	if err != nil {
		return nil, c.failIn(d, st, fault.Wrap(fault.Internal, err, "the receiver's naming rule does not parse"))
	}
	samples := make([]sampleAttributes, len(req.GetSamples()))
	given := make([]map[string]string, len(req.GetSamples()))
	for i, sm := range req.GetSamples() {
		if samples[i], given[i], err = sampleOf("samples["+strconv.Itoa(i)+"].values", sm.GetValues(), rule.GivenParts()); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	hashes := mayReadHashes(d)
	var h naming.Hasher = standInHasher{}
	if hashes {
		if h, err = c.reg.NamingHasher(ctx, req.GetTenant()); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	show := req.GetShowValues() && !d.Masked()
	out := &v1.TestNamingResponse{}
	for i, a := range samples {
		res, err := namingResult(rule, a, given[i], h, hashes)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		if show {
			res.Parts = rule.Parts(a)
		}
		out.Results = append(out.Results, res)
	}
	c.done(d, st)
	return out, nil
}

// sampleOf returns one sample's values as attributes, and the values given
// under the name of a part the receiver's paths give (an import
// receiver's) as those parts: each key is a keyword or a tag as a template
// writes it, or one of parts.
func sampleOf(field string, values map[string]string, parts []string) (sampleAttributes, map[string]string, error) {
	if len(values) > MaxNamingSampleValues {
		return nil, nil, invalid(field, "holds at most "+strconv.Itoa(MaxNamingSampleValues)+" values")
	}
	a := sampleAttributes{}
	var given map[string]string
	for k, v := range values {
		if len(v) > naming.MaxValueLength {
			return nil, nil, invalid(field+"["+strconv.Quote(k)+"]", "is at most 64 KiB")
		}
		t, err := naming.ParseAttribute(k)
		if err == nil {
			a[t] = v
			continue
		}
		if !naming.ValidPartName(k) || !slices.Contains(parts, k) {
			return nil, nil, invalid(field, "names "+strconv.Quote(k)+", which is neither a keyword nor a tag (gggg,eeee) a template writes")
		}
		if given == nil {
			given = map[string]string{}
		}
		given[k] = v
	}
	return a, given, nil
}

// namingResult names one sample: its labels, or the label, attribute and
// fault word a quarantine record would name (tenant.LabelFaultWord). With
// hashes false every hashed reference is answered as maskedHash. A fault of
// the server's (no hasher, a hash that is not one) is an error.
func namingResult(rule *naming.Rule, a sampleAttributes, given map[string]string, h naming.Hasher, hashes bool) (*v1.NamingResult, error) {
	path, err := rule.LabelsCounted(a, given, h, naming.FixedCounters{})
	if err == nil {
		mask := func(s string) string {
			if hashes {
				return s
			}
			return strings.ReplaceAll(s, standInHash, maskedHash)
		}
		return &v1.NamingResult{PatientLabel: mask(path.Patient), StudyLabel: mask(path.Study), SeriesLabel: mask(path.Series)}, nil
	}
	var ne *naming.Error
	if !errors.As(err, &ne) {
		return nil, fault.Wrap(fault.Internal, err, "the naming rule failed")
	}
	word, ok := tenant.LabelFaultWord(ne.Fault)
	if !ok {
		return nil, fault.New(fault.Internal, "the naming rule cannot be run: "+ne.Fault.String())
	}
	res := &v1.NamingResult{FaultLabel: ne.Level, Fault: word}
	if _, perr := naming.ParseAttribute(ne.Attribute); perr == nil {
		res.FaultAttribute = ne.Attribute
	}
	return res, nil
}

// ListNamingPresets answers the naming rules the server knows by name.
func (s receiverService) ListNamingPresets(ctx context.Context, req *v1.ListNamingPresetsRequest) (*v1.ListNamingPresetsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.ReceiverServiceListNamingPresetsProcedure)
	if err != nil {
		return nil, err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	out := &v1.ListNamingPresetsResponse{}
	for _, p := range naming.Presets() {
		spec := p.Spec
		out.Presets = append(out.Presets, &v1.NamingPreset{Name: p.Name, Description: p.About, Rule: namingRuleMessage(&spec)})
	}
	c.done(d, st)
	return out, nil
}
