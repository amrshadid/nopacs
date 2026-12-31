// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strconv"
	"unicode"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/query"
)

// The bounds of a rule set's discard rules, the API contract's.
const (
	// MaxDiscardRules is the most discard rules of one rule set.
	MaxDiscardRules = 64
	// MaxDiscardRuleReason bounds a discard rule's reason, in characters.
	MaxDiscardRuleReason = 256
)

// PhaseDiscard is a discard rule: each file is judged by itself, on its
// header as received, before any archive rule, and dropped by the first
// that holds.
const PhaseDiscard RulePhase = "discard"

// DiscardRule is one rule of a rule set's discard phase: a file its
// condition holds for is dropped as it arrives, never archived. Only a
// condition that was read and holds drops a file: one that cannot be
// evaluated keeps it.
type DiscardRule struct {
	// Name names it in the rule set, under the rule of a tenant's name,
	// and in the counts, the audit entries and the events of what it
	// dropped.
	Name string
	// When is the condition, in the condition language (query.Parse). It
	// is required: no rule drops every file by saying nothing.
	When string
	// Reason says why such files are not kept, in the words of whoever
	// made the rule; required, one line of at most MaxDiscardRuleReason
	// characters, never a value of a file.
	Reason string
}

// validate returns an Invalid error unless d has a condition and a reason;
// its name and the condition itself are checked with the others' of its
// rule set (RuleSet.Validate). at names the rule.
func (d DiscardRule) validate(at string) error {
	if d.When == "" {
		return invalid(at + ": a discard rule has a condition; an empty one would drop every file")
	}
	if d.Reason == "" {
		return invalid(at + ": a discard rule says why its files are not kept (reason)")
	}
	if !utf8.ValidString(d.Reason) || utf8.RuneCountInString(d.Reason) > MaxDiscardRuleReason {
		return invalid(at + ": a reason is at most " + strconv.Itoa(MaxDiscardRuleReason) + " characters of text")
	}
	for _, r := range d.Reason {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return invalid(at + ": a reason is one line of text")
		}
	}
	return nil
}

// readable returns an Invalid error when the condition, which parses, names a
// field of the file meta information (PS3.10 7.1) other than the transfer
// syntax: rules read none, so the rule would never judge a file.
func (d DiscardRule) readable(at string) error {
	n, err := query.Parse(d.When)
	if err != nil {
		return invalid(at + ": its condition cannot be read")
	}
	return walkRouteLeaves(n, func(l *query.Leaf) error {
		if query.FileMeta(l.Field) && !query.TransferSyntax(l.Field) {
			return invalid(at + ": the field " + query.FieldString(l.Field) +
				" is in the file meta information, of which a rule reads TransferSyntaxUID alone")
		}
		return nil
	})
}

// DiscardEvaluation is what a rule set's discard rules gave over one file.
type DiscardEvaluation struct {
	// Rule is the place of the first discard rule that holds, from 0; -1
	// when none does, and the file is kept.
	Rule int
	// Unknown are the places of the rules whose value cannot be known (a
	// dry run over a de-identified header).
	Unknown []int
	// Unusable are the places of the rules that could not be evaluated:
	// each keeps the file as far as it goes, and the rules after it are
	// still judged.
	Unusable []int
	// Outcomes are the rules evaluated, in order, up to the one that holds.
	Outcomes []RuleOutcome
}

// Discards reports whether the rule set has a discard rule.
func (c *CompiledRules) Discards() bool { return len(c.set.Discard) > 0 }

// DiscardRule returns discard rule i.
func (c *CompiledRules) DiscardRule(i int) DiscardRule { return c.set.Discard[i] }

// EvaluateDiscard evaluates the discard rules over one file, in order, up to
// the first that holds. A rule is only ever a reason to drop a file when it
// was evaluated and holds: one that is unknown, or cannot be evaluated,
// drops nothing.
func (c *CompiledRules) EvaluateDiscard(s query.Input) DiscardEvaluation {
	ev := DiscardEvaluation{Rule: -1}
	s.Strict = true
	// A data set read from a file holds its numbers little endian, whatever
	// the file's own byte order is.
	s.BigEndian = false
	for i, d := range c.set.Discard {
		o := outcome(PhaseDiscard, d.Name, i, c.discard[i], s)
		if o.Unusable == "" && d.When == "" {
			// RuleSet.Validate refuses it; one that reached here all the
			// same holds for nothing, where an archive rule without a
			// condition holds for everything.
			o.Truth, o.Unusable = query.False, "it has no condition"
		}
		ev.Outcomes = append(ev.Outcomes, o)
		switch {
		case o.Unusable != "":
			ev.Unusable = append(ev.Unusable, i)
		case o.Truth == query.Unknown:
			ev.Unknown = append(ev.Unknown, i)
		case o.Truth == query.True:
			ev.Rule = i
			return ev
		}
	}
	return ev
}

// DiscardReads are the attributes a rule set's discard rules read of a file,
// at the top level of its data set.
type DiscardReads struct {
	tags map[uint32]bool
	// groups are the private groups read whole: an element named by its
	// creator is found through the block the creator reserves (PS3.5 7.8.1).
	groups map[uint32]bool
}

// Reads reports whether the rules read the attribute, or need it to find one.
func (r DiscardReads) Reads(tag uint32) bool { return r.tags[tag] || r.groups[tag>>16] }

// DiscardReads returns the attributes the discard rules read.
func (c *CompiledRules) DiscardReads() DiscardReads {
	r := DiscardReads{tags: map[uint32]bool{}, groups: map[uint32]bool{}}
	for _, d := range c.discard {
		if d.node == nil {
			continue
		}
		for _, l := range query.Leaves(d.node) {
			if len(l.Field.Path) == 0 {
				continue
			}
			if first := l.Field.Path[0]; first.Creator != "" {
				r.groups[first.Tag>>16] = true
			} else {
				r.tags[first.Tag] = true
			}
		}
	}
	return r
}
