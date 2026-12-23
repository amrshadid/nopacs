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
	"github.com/amrshadid/nopacs/internal/deid/profile"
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
		// And as saving it would judge it: a rule whose labels hold a value
		// identifying a person at a receiver that archives as received is
		// refused here with the same words, unless the request carries the
		// allowance saving takes, so a preview passes exactly the rules the
		// save would.
		if _, err := checkIdentifyingLabels(rcv, req.GetAllowIdentifyingLabels()); err != nil {
			return nil, c.failIn(d, st, err)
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

// detailIdentifyingLabels is the audit detail of a receiver change that set,
// with allow_identifying_labels, a naming rule whose labels hold values that
// identify a person: the placeholders, never a value.
const detailIdentifyingLabels = "identifying_labels"

// identifyingLabels returns the placeholders of r's naming rule that put a
// value identifying a person into its labels as received
// (naming.Rule.Identifying, judged by PS3.15 Table E.1-1 through
// profile.Identifies). None for a receiver that de-identifies, whose rule
// may hold no plain placeholder at all (tenant.Receiver.Validate), nor for
// a rule that does not parse, which Validate refuses.
func identifyingLabels(r tenant.Receiver) []string {
	if r.Deidentifies() || r.Naming == nil {
		return nil
	}
	rule, err := r.NamingRule()
	if err != nil {
		return nil
	}
	return rule.Identifying(func(t naming.Tag) bool { return profile.Identifies(uint32(t)) })
}

// checkIdentifyingLabels refuses a receiver r, added or with its naming rule
// changed, that archives as received and whose rule puts identifying values
// into labels (identifyingLabels), unless allow says a person meant it: a
// label is never withheld, so such a value reaches every key that lists the
// archive, a masked one's included, every log, event, audit entry and
// webhook. It returns the placeholders the change's audit entry records when
// allow let them through, nil otherwise. The refusal names placeholders
// only, never a value of a file.
func checkIdentifyingLabels(r tenant.Receiver, allow bool) ([]string, error) {
	names := identifyingLabels(r)
	if len(names) == 0 {
		return nil, nil
	}
	if allow {
		return names, nil
	}
	return nil, identifyingRefusal("receiver.naming: the rule", names)
}

// identifyingRefusal is the refusal of a naming rule, named by what (the
// receiver's, or an archive rule's), whose labels would hold names as
// received: the placeholders and their hashed forms, never a value.
func identifyingRefusal(what string, names []string) error {
	plain, hashed := make([]string, len(names)), make([]string, len(names))
	for i, n := range names {
		plain[i], hashed[i] = placeholderForms(n)
	}
	return fault.New(fault.Precondition, what+" puts "+strings.Join(plain, ", ")+
		" into labels as received, and each identifies a person (PS3.15 Table E.1-1); labels are never withheld: "+
		"they reach every key that lists the archive, a masked key's too, and the logs, events, audit entries and webhooks. "+
		"Write each hashed ("+strings.Join(hashed, ", ")+"), or set allow_identifying_labels to keep the labels readable")
}

// placeholderForms writes a placeholder as naming.Rule.Plain names it
// ("PatientID", or "site of PatientComments" for an extractor's part) as a
// template writes it plainly and hashed.
func placeholderForms(name string) (plain, hashed string) {
	if part, attr, ok := strings.Cut(name, " of "); ok {
		return "{" + part + "} (a part of " + attr + ")", "{#" + part + "}"
	}
	return "{" + name + "}", "{#" + name + "}"
}

// withIdentifyingLabels returns details with the placeholders a change let
// through recorded, details itself when there are none.
func withIdentifyingLabels(details map[string]string, names []string) map[string]string {
	if len(names) == 0 {
		return details
	}
	if details == nil {
		details = map[string]string{}
	}
	details[detailIdentifyingLabels] = clip(strings.Join(names, ","), 256)
	return details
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
