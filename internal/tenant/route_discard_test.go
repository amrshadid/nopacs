// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
)

// localizers is a discard rule that holds for a localizer (PS3.3
// C.7.6.1.1.2, the third value of Image Type).
func localizers() DiscardRule {
	return DiscardRule{Name: "localizers", When: `ImageType[2] == "LOCALIZER"`, Reason: "scouts are not kept"}
}

// TestADiscardRuleIsCheckedWhenItIsMade guards what a discard rule must
// have before any file is judged by it: a condition, since an empty one
// would drop every file; a reason of one bounded line; a name no other rule
// of the set has; and a condition that names no attribute identifying a
// patient, as any rule's.
func TestADiscardRuleIsCheckedWhenItIsMade(t *testing.T) {
	many := RuleSet{Receiver: "recv"}
	for i := range MaxDiscardRules + 1 {
		d := localizers()
		d.Name = fmt.Sprintf("r%d", i)
		many.Discard = append(many.Discard, d)
	}
	with := func(change func(*DiscardRule)) RuleSet {
		d := localizers()
		change(&d)
		return RuleSet{Receiver: "recv", Discard: []DiscardRule{d}}
	}
	twice := RuleSet{Receiver: "recv", Discard: []DiscardRule{localizers()}, Archive: []ArchiveRule{{Name: "localizers", When: `Modality == "CT"`, Storage: "a"}}}
	for name, c := range map[string]struct {
		set  RuleSet
		want string
	}{
		"no condition":        {with(func(d *DiscardRule) { d.When = "" }), "would drop every file"},
		"no reason":           {with(func(d *DiscardRule) { d.Reason = "" }), "says why"},
		"a reason of 2 lines": {with(func(d *DiscardRule) { d.Reason = "a\nb" }), "one line"},
		"a line separator":    {with(func(d *DiscardRule) { d.Reason = "a\u2028b" }), "one line"},
		"too long a reason":   {with(func(d *DiscardRule) { d.Reason = strings.Repeat("é", MaxDiscardRuleReason+1) }), "at most 256"},
		"no name":             {with(func(d *DiscardRule) { d.Name = "" }), "discard rule 1"},
		"a name used twice":   {twice, "names each rule once"},
		"not a condition":     {with(func(d *DiscardRule) { d.When = "ImageType ==" }), "localizers"},
		"the patient's name":  {with(func(d *DiscardRule) { d.When = `PatientName == "DOE^JANE"` }), "PatientName"},
		"a file meta field":   {with(func(d *DiscardRule) { d.When = `not (MediaStorageSOPClassUID prefix "1.2")` }), "TransferSyntaxUID alone"},
		"too many":            {many, "at most 64"},
	} {
		if err := c.set.Validate(); fault.KindOf(err) != fault.Invalid || !strings.Contains(fmt.Sprint(err), c.want) {
			t.Errorf("%s: %v, want an invalid argument that holds %q", name, err, c.want)
		}
	}
	for name, s := range map[string]RuleSet{
		"a rule":             with(func(*DiscardRule) {}),
		"a transfer syntax":  with(func(d *DiscardRule) { d.When = `TransferSyntaxUID == "1.2.840.10008.1.2.2"` }),
		"the longest reason": with(func(d *DiscardRule) { d.Reason = strings.Repeat("é", MaxDiscardRuleReason) }),
		"the most rules":     {Receiver: "recv", Discard: many.Discard[:MaxDiscardRules]},
	} {
		if err := s.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestOnlyARuleThatHoldsDropsAFile guards the one decision that loses a
// file: the first rule that was read and holds, and nothing else. A rule
// whose condition cannot be parsed, has no condition, compares a number the
// file does not hold as one (also under not), or reads what
// de-identification took out, drops nothing, is named, and does not keep
// the rules after it from being judged.
func TestOnlyARuleThatHoldsDropsAFile(t *testing.T) {
	file := routeFile(el(0x0008, 0x0008, dataelem.CS, `ORIGINAL\PRIMARY\LOCALIZER`), el(0x0020, 0x0013, dataelem.IS, "x7"))
	rule := func(name, when string) DiscardRule { return DiscardRule{Name: name, When: when, Reason: "r"} }
	for name, c := range map[string]struct {
		rules             []DiscardRule
		removed           bool
		rule              int
		unusable, unknown []int
	}{
		"the first that holds": {rules: []DiscardRule{rule("a", `Modality == "MR"`), localizers(), rule("b", `ImageType[0] == "ORIGINAL"`)}, rule: 1},
		"none":                 {rules: []DiscardRule{rule("a", `ImageType[2] == "AXIAL"`)}, rule: -1},
		"none of none":         {rule: -1},
		"no condition":         {rules: []DiscardRule{rule("a", "")}, rule: -1, unusable: []int{0}},
		"not a condition":      {rules: []DiscardRule{rule("a", "ImageType =="), localizers()}, rule: 1, unusable: []int{0}},
		"not a number":         {rules: []DiscardRule{rule("a", "InstanceNumber > 5")}, rule: -1, unusable: []int{0}},
		"not a number denied":  {rules: []DiscardRule{rule("a", "not (InstanceNumber > 5)")}, rule: -1, unusable: []int{0}},
		"what was taken out":   {rules: []DiscardRule{rule("a", `ImageType[2] == "LOCALIZER"`)}, removed: true, rule: -1, unknown: []int{0}},
	} {
		in := input(file, Caller{})
		if c.removed {
			in.Removed = func(query.Field) bool { return true }
		}
		compiled := RuleSet{Receiver: "recv", Discard: c.rules}.Compile()
		ev := compiled.EvaluateDiscard(in)
		if ev.Rule != c.rule || !slices.Equal(ev.Unusable, c.unusable) || !slices.Equal(ev.Unknown, c.unknown) {
			t.Errorf("%s: rule %d, unusable %v, unknown %v; want %d, %v, %v", name, ev.Rule, ev.Unusable, ev.Unknown, c.rule, c.unusable, c.unknown)
		}
		if compiled.Discards() != (len(c.rules) > 0) {
			t.Errorf("%s: Discards %v", name, compiled.Discards())
		}
	}
}

// TestDiscardReadsNamesWhatTheRulesNeed guards the list by which a dry run
// says "unknown" instead of "kept": an attribute a rule reads, and the whole
// private group of an element named by its creator, whose block the creator
// element reserves (PS3.5 7.8.1); no other attribute.
func TestDiscardReadsNamesWhatTheRulesNeed(t *testing.T) {
	r := RuleSet{Receiver: "recv", Discard: []DiscardRule{localizers(), {Name: "p", When: `(0019,"SIEMENS MR HEADER",0C) == "1"`, Reason: "r"}},
		Archive: []ArchiveRule{{Name: "a", When: `Modality == "MR"`}}}.Compile().DiscardReads()
	for tag, want := range map[uint32]bool{0x00080008: true, 0x00190010: true, 0x0019100C: true, 0x00080060: false, 0x00200013: false} {
		if r.Reads(tag) != want {
			t.Errorf("(%04X,%04X): reads %v, want %v", tag>>16, tag&0xFFFF, !want, want)
		}
	}
}
