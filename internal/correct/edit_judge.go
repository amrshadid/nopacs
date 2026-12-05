// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// EditJudge judges each new revision an edit would write before it is
// written: the de-identification check of an edit. The server's runs the tenant's
// effective profile over the edited file (ProfileJudge).
type EditJudge interface {
	// JudgeEdit answers nil when the edited file f may be archived, and a
	// Precondition failure saying why when it may not, naming attributes
	// and causes, never a value. Any other error says nothing of the file.
	JudgeEdit(ctx context.Context, f EditedFile) error
}

// profileResolver is what a judge adds when it picks the profile version by
// the instance (ProfileJudge): the version it would run over the instance.
// A preview that judges one instance of each version asks it, so that
// instances of no version of their own, which come through receivers with
// different profiles, are not all taken for one.
type profileResolver interface {
	// EditProfile answers the version that judges the instance; the zero
	// ref for none.
	EditProfile(ctx context.Context, t tenant.EditTarget) (tenant.ProfileRef, error)
}

// EditedFile is one instance's new revision, as an edit would write it.
type EditedFile struct {
	// Target is the instance as the catalog holds it.
	Target tenant.EditTarget
	// File is the new revision's bytes.
	File []byte
	// Set are the tags the edit gives a value; Removed those it removes.
	Set, Removed []uint32
	// FromArchive says every value of Set was read from the tenant's own
	// archived files (a move's identity rewrite gives the moved files the
	// destination's): their archived form, which the profile made, so a
	// profile that would change them again does not refuse the file. The
	// file is still held, and refused, as the profile and the de-identification check
	// would hold it.
	FromArchive bool
}

// ProfileJudge judges an edited file by the tenant's effective profile, as
// a job that re-runs a profile over the archive judges an archived file
// (receive.TryFile): the file de-identified in memory and the de-identification check
// run over what that writes. A file it would hold is refused, and so is
// one where the profile would change, remove or replace an attribute the
// edit sets: the edit would put back a value de-identification takes out
// (but for values read from the archive, EditedFile.FromArchive).
// An instance whose effective profile is none (archived as received, by a
// receiver without one) is not judged.
type ProfileJudge struct {
	// Profile answers the version that judges an instance of no version of
	// its own (Target.Profile zero): the profile of the receiver it came
	// through, as one archived now would be; the zero ref for none. Nil
	// judges such an instance by none.
	Profile func(ctx context.Context, t tenant.EditTarget) (tenant.ProfileRef, error)
	// Engine compiles a version under keys the judge uses, nil when the
	// version cannot be run (which refuses the edit). Its lookups are
	// FixedLookups, never a tenant's tables: judging a file must not assign
	// a code to a value no archived file holds.
	Engine func(ctx context.Context, ref tenant.ProfileRef) (*engine.Engine, error)
	// Options are the trial's: keys, bounds and the de-identification check
	// (receive.TrialOptions.Check, required). NoValues is set.
	Options receive.TrialOptions
	// Labels returns the labels of the instance's series and its study's
	// visit number as the catalog holds them (receive.ArchivedLabels), which
	// a version's label and visit placeholders write; nil gives none, and
	// an edit judged by such a version is refused.
	Labels func(ctx context.Context, t tenant.EditTarget) (*engine.Labels, error)
}

// EditProfile implements profileResolver: the instance's own version, or,
// for an instance of none, the one Profile answers.
func (j ProfileJudge) EditProfile(ctx context.Context, t tenant.EditTarget) (tenant.ProfileRef, error) {
	if t.Profile.IsZero() && j.Profile != nil {
		return j.Profile(ctx, t)
	}
	return t.Profile, nil
}

// JudgeEdit implements EditJudge.
func (j ProfileJudge) JudgeEdit(ctx context.Context, f EditedFile) error {
	ref, err := j.EditProfile(ctx, f.Target)
	if err != nil {
		return err
	}
	if ref.IsZero() {
		return nil
	}
	if j.Engine == nil || j.Options.Check == nil {
		return fault.New(fault.Internal, "an edit's judge needs the profile's engine and the de-identification check")
	}
	en, err := j.Engine(ctx, ref)
	if err != nil {
		return err
	}
	if en == nil {
		return fault.New(fault.Precondition, "the profile version "+ref.String()+" that judges the instance cannot be run")
	}
	o := j.Options
	o.NoValues = true
	rec := engine.Reception{Receiver: f.Target.Receiver}
	if en.ReadsLabels() && j.Labels != nil {
		// The labels the archive holds for the instance, never made again.
		if rec.Labels, err = j.Labels(ctx, f.Target); err != nil && fault.KindOf(err) != fault.NotFound {
			return err
		}
	}
	t, err := receive.TryFile(ctx, en, f.File, rec, o)
	if err != nil {
		return err
	}
	if t.Hold != nil {
		return refusal("the de-identification check holds the edited file (" + holdText(t.Hold) + "), as " + ref.String() + " would")
	}
	// Undecided is a lookup whose table the engine read no code from: the
	// profile ran part way, the de-identification check not at all. A file never judged
	// is never archived.
	if t.Undecided || t.Record == nil {
		return fault.New(fault.Precondition, "the profile "+ref.String()+" could not judge the edited file: a lookup table it reads "+
			"decided nothing; an edit is never archived unjudged")
	}
	set, removed := map[string]uint32{}, map[string]uint32{}
	for _, s := range f.Set {
		set[fmt.Sprintf("%08X", s)] = s
	}
	for _, s := range f.Removed {
		removed[fmt.Sprintf("%08X", s)] = s
	}
	for _, e := range t.Record.Entries {
		if !e.Changed {
			continue
		}
		path := strings.ToUpper(e.Path)
		// A value read from the archive is the profile's own output: the
		// profile changes it again (the floor never keeps a Patient ID), and
		// that is no value put back.
		if s, ok := set[path]; ok && !f.FromArchive {
			return refusal("the tenant's profile " + ref.String() + " takes " + tagText(s) + " out (" + ruleText(e) +
				"): an edit does not put back what de-identification takes out")
		}
		// An attribute the profile writes (a marker it adds, a value it
		// replaces) is one de-identification put there: an edit does not
		// take it out.
		if s, ok := removed[path]; ok {
			return refusal("the tenant's profile " + ref.String() + " writes " + tagText(s) + " (" + ruleText(e) +
				"): an edit does not remove what de-identification writes")
		}
	}
	return nil
}

// FixedCode is the code FixedLookups answers for every value. It has the
// form of a code (tenant.ValidLookupCode).
const FixedCode = "UNASSIGNED"

// FixedLookups answers an edit judge's lookups as if every value had one
// code, FixedCode, and assigns none. What a profile decides for an
// attribute (kept, replaced by its table's code, removed) does not depend
// on the code, and an archived value is a code already; a judge that read
// or wrote the tenant's tables would assign codes to values no archived
// file holds, from a check that writes nothing.
type FixedLookups struct{}

// Code reports every value as having FixedCode.
func (FixedLookups) Code(context.Context, string, string) (string, bool, error) {
	return FixedCode, true, nil
}

// Assign answers FixedCode for every key; nothing is assigned.
func (FixedLookups) Assign(_ context.Context, keys []engine.LookupKey) ([]string, error) {
	out := make([]string, len(keys))
	for i := range out {
		out[i] = FixedCode
	}
	return out, nil
}

// refusalError is a refusal the judge made itself: its message names an
// attribute, a profile version, a rule and a check's cause, never a value,
// so it is the one message an edit may keep as its state reason. An error
// the trial returned (a read, a bound) is not one: it says nothing of
// which part of the file it was about, and is kept out of the record.
type refusalError struct{ err error }

// Error returns the refusal's message.
func (r *refusalError) Error() string { return r.err.Error() }

// Unwrap returns the Precondition failure the refusal is.
func (r *refusalError) Unwrap() error { return r.err }

// refusal makes the judge's own Precondition refusal with message.
func refusal(message string) error {
	return &refusalError{err: fault.New(fault.Precondition, message)}
}

// refusalReason returns the state reason an edit the judge refused is
// abandoned with: reasonRefused, then the judge's sentence when it made the
// refusal itself, cut at a character boundary to the longest state reason.
func refusalReason(err error) string {
	var r *refusalError
	if !errors.As(err, &r) {
		return reasonRefused
	}
	why := reasonRefused + ": " + fault.Message(r.err)
	if len(why) > tenant.MaxStateReasonLength {
		why = why[:tenant.MaxStateReasonLength]
		for !utf8.ValidString(why) {
			why = why[:len(why)-1]
		}
	}
	return why
}

// ruleText says what the profile did to an element and by which rule, for
// a refusal: the action, the rule's name when it has one, and the base it
// came from. Rule names are the profile author's words, never a value of a
// file.
func ruleText(e engine.Entry) string {
	out := e.Action
	if e.RuleName != "" {
		out += `, rule "` + e.RuleName + `"`
	}
	if e.Origin != "" {
		out += ", from the base " + e.Origin
	}
	return out
}

// holdText writes a trial's hold as reason/detail=value pairs, in order;
// a hold's details name causes, paths and kinds, never a value.
func holdText(h *receive.TrialHold) string {
	parts := []string{string(h.Reason)}
	keys := make([]string, 0, len(h.Details))
	for k := range h.Details {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		parts = append(parts, k+"="+h.Details[k])
	}
	return strings.Join(parts, " ")
}
