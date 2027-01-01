// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/amrshadid/go-dicom/dataelem"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// patternVRs are the VRs a value pattern reads and redact cuts: the text
// the file's character set governs (PS3.5 6.1.2.3), as the profile
// language lists them.
var patternVRs = map[string]bool{"SH": true, "LO": true, "UC": true, "ST": true, "LT": true, "UT": true, "PN": true}

// maxPatternWork bounds what one file's value patterns and redacts may
// run: the bytes each reads times its compiled size (repattern.Measure),
// summed over the file. RE2 is linear in the value, but its constant is
// the pattern's size: a pattern near the bound of 10,000 takes seconds
// over one 64 KiB value, and a profile may hold many. Past the bound the
// file is refused (too_large) before the work is done, as clean's work is
// bounded; about a second of matching at the slowest measured rate.
const maxPatternWork = 1 << 27

// patternWorkFailure is the failure of a file whose patterns would pass
// maxPatternWork.
func patternWorkFailure(path string) error { return &Failure{Cause: CauseTooLarge, Path: path} }

// spend counts n bytes read at cost against the file's maxPatternWork,
// and reports whether the work stays within it.
func (r *run) spend(n int, cost int64) bool {
	r.patternWork += int64(n) * cost
	return r.patternWork <= maxPatternWork
}

// withValue gives loc the element's value for a value pattern, when the
// profile has one and the element is of a VR it reads: as text, its
// padding removed. The library has already decoded the value into UTF-8
// from the file's character set, or the value is of the default
// repertoire (checkText refuses any other). A value it cannot give is
// marked unread, with the cause the file is refused for should a value
// pattern have read it (unreadFailure): one longer than
// profile.MaxPatternValue (too_large), one not in memory, or one holding
// the escape of an ISO 2022 code extension no decoder turned into UTF-8,
// whose text a pattern would not see (bad_value).
//
// Reading spends the value's length times every value pattern's size from
// the file's budget, before any pattern runs, since Decide runs each value
// pattern once over the value; twice when the file is explained, whose
// explanation runs them again. Past the budget the file is refused.
func (r *run) withValue(loc *profile.Location, elem *dataelem.DataElement, path string) (Cause, error) {
	if r.en.valueCost == 0 || !patternVRs[loc.VR] {
		return "", nil
	}
	b, ok := elem.Bytes()
	switch {
	case !ok:
		loc.ValueUnread = true
		return CauseBadValue, nil
	case len(b) > profile.MaxPatternValue:
		loc.ValueUnread = true
		return CauseTooLarge, nil
	case bytes.IndexByte(b, esc) >= 0:
		loc.ValueUnread = true
		return CauseBadValue, nil
	}
	passes := int64(1)
	if r.locs != nil {
		passes = 2
	}
	if !r.spend(len(b), passes*r.en.valueCost) {
		return "", patternWorkFailure(path)
	}
	loc.Value = naming.TrimValue(loc.VR, string(b))
	return "", nil
}

// patternFailure refuses the file when a value pattern could not read the
// element's value (Decision.PatternUnread: a value passed unread could be
// what the pattern was written to catch), or matched more distinct texts
// than the bound (PatternOver: a needle dropped would let a copy stay);
// nil otherwise.
func patternFailure(dec Decision, unread Cause, path, rule string) error {
	switch {
	case dec.PatternUnread:
		return &Failure{Cause: unread, Path: path}
	case dec.PatternOver:
		return &Failure{Cause: CauseTooManyMatches, Path: path, Rule: rule}
	}
	return nil
}

// patternNeedles keeps as identifier needles what a rule's value pattern
// matched in a value the rule's action removes or changes: a person's rule
// chose those texts as identifying. A redact's own cuts are its needles
// (actRedact), not what its selector matched, since redact keeps what it
// does not cut and a needle of kept text would hold every file.
func (r *run) patternNeedles(dec Decision, act Action, vr, value, path string) {
	if dec.Rule < 0 || len(dec.PatternMatches) == 0 || act.Kind == ActRedact || !changesValue(act, vr, value) {
		return
	}
	for _, m := range dec.PatternMatches {
		r.patternNeedle(m, path)
	}
}

// patternNeedle keeps a text a pattern took out of a value as an
// identifier needle: whole, since it comes from one value; and taken only
// as a whole word when it begins or ends with a letter, so a cut name or
// code is not found inside a longer word ("Smith" in "Smithson"). One that
// begins and ends with a digit is held to digit edges by the check
// already.
func (r *run) patternNeedle(text, path string) {
	text = strings.Trim(text, " \x00")
	if text == "" {
		return
	}
	edge := EdgeAny
	first, _ := utf8.DecodeRuneInString(text)
	last, _ := utf8.DecodeLastRuneInString(text)
	if unicode.IsLetter(first) || unicode.IsLetter(last) {
		edge = EdgeWord
	}
	r.record.Needles = append(r.record.Needles, Needle{Kind: NeedleText, Value: text, Path: path, Edge: edge, Whole: true})
}

// actRedact cuts the matches of the rule's pattern out of a text value
// and keeps the rest. Each text cut is an identifier needle, so a copy of
// it kept anywhere in the file holds the file.
func (r *run) actRedact(c *target, a Action) error {
	out, count, err := r.redacted(c, a)
	if err != nil || count == 0 {
		return err
	}
	return r.write(c, out)
}

// redacted returns an element's value with the matches of a redact's pattern
// and lists cut out and how many were, recording the count and keeping each
// text cut as a needle; the value is not written.
func (r *run) redacted(c *target, a Action) (string, int, error) {
	if !patternVRs[c.vr] || (a.Pattern == nil && a.Lists == 0) {
		return "", 0, c.fail(CauseBadValue)
	}
	orig, err := r.text(c.ds, c.tag, c.vr)
	switch {
	case err != nil || strings.IndexByte(orig, esc) >= 0:
		return "", 0, c.fail(CauseBadValue)
	case len(orig) > profile.MaxPatternValue:
		return "", 0, c.fail(CauseTooLarge)
	}
	out, cuts, count, cause := redactValue(a.Pattern, a.Replacement, c.vr, orig, func(n int) bool { return r.spend(n, a.PatternCost) },
		r.listCutter(a))
	if cause != "" {
		return "", 0, c.fail(cause)
	}
	if count == 0 {
		return orig, 0, nil
	}
	r.record.Entries[c.entry].Redactions = count
	for _, cut := range cuts {
		r.patternNeedle(cut, c.path)
	}
	return out, count, nil
}

// redactValue cuts the matches of re out of a value of VR vr, each match
// becoming repl, and returns what is left and the texts cut, or the cause
// of a refusal. It cuts part by part (profile.ValueParts), so no match
// spans the backslash between two values; a PN part component by
// component, each between its "^" and "=" (PS3.5 6.2.1), so no match
// removes a delimiter. Each piece is cut again until the pattern no longer
// matches it, so cutting cannot join two halves into a new match. Only then is
// the padding at its ends removed (naming.TrimValue), as it is when the file
// is read again, and the piece cut on: a pattern that reads a space at an
// end finds it first, and one bound to an end of the value finds here what it
// would find then. A pass that changes nothing but padding cuts nothing: it
// met that, or the replacement an earlier one wrote. Past
// profile.MaxRedactMatches matches in all it refuses (CauseTooManyMatches),
// and when what is left is not a value of the VR or does not fit its
// length field (CauseRedactInvalid). cuts are the texts cut, each once
// (past MaxRedactMatches distinct ones it refuses, CauseTooManyMatches);
// count is every match cut.
// Each pass over a piece first asks spend for its length, and refuses
// (CauseTooLarge) when spend says the file's budget is gone.
//
// The value is cut in NFC (profile.NFC), the form value patterns match: a
// name written with combining marks is cut by a pattern that writes it
// composed, and what is left is written in NFC. A value with nothing cut
// is not written (count is 0), so it stays as it came.
//
// lists, when not nil, cuts the terms of the rule's text lists from each
// piece before the pattern (re may then be nil, for a redact of lists
// alone), each term becoming repl too, in the same
// repeated passes; what it cuts counts in count and is not in cuts (the
// check after searches for every term already). Past its budget it
// refuses (CauseTooLarge).
func redactValue(re *regexp.Regexp, repl, vr, value string, spend func(n int) bool, lists func(s string) (string, int, bool)) (out string, cuts []string, count int, cause Cause) {
	value = profile.NFC(value)
	seen := map[string]bool{}
	var over bool
	cut := func(s string) (string, bool) {
		for {
			was, found := s, []string(nil)
			if !spend(len(s)) {
				over = true
				return "", false
			}
			var b strings.Builder
			last, n := 0, 0
			listed := 0
			if lists != nil {
				var ok bool
				if s, listed, ok = lists(s); !ok {
					over = true
					return "", false
				}
			}
			var matches [][]int
			if re != nil {
				matches = re.FindAllStringIndex(s, -1)
			}
			for _, m := range matches {
				if m[1] == m[0] {
					continue
				}
				n++
				found = append(found, s[m[0]:m[1]])
				b.WriteString(s[last:m[0]])
				b.WriteString(repl)
				last = m[1]
			}
			bare := naming.TrimValue(vr, was)
			if n == 0 && listed == 0 {
				if bare == was {
					return was, true
				}
				s = bare
				continue
			}
			b.WriteString(s[last:])
			if s = b.String(); naming.TrimValue(vr, s) == bare {
				if bare == was || s == was {
					return bare, true
				}
				continue
			}
			count += n + listed
			for _, t := range found {
				if seen[t] {
					continue
				}
				if len(cuts) == profile.MaxRedactMatches {
					return "", false
				}
				seen[t] = true
				cuts = append(cuts, t)
			}
		}
	}
	parts := profile.ValueParts(vr, value)
	for i, part := range parts {
		if vr != "PN" {
			var ok bool
			if parts[i], ok = cut(part); !ok {
				return "", nil, 0, tooMuch(over)
			}
			continue
		}
		groups := strings.Split(part, "=")
		for g, group := range groups {
			comps := strings.Split(group, "^")
			for k, comp := range comps {
				var ok bool
				if comps[k], ok = cut(comp); !ok {
					return "", nil, 0, tooMuch(over)
				}
			}
			groups[g] = strings.Join(comps, "^")
		}
		parts[i] = strings.Join(groups, "=")
	}
	out = strings.Join(parts, `\`)
	if count > 0 && (!validText(vr, out) || int64(len(out)) > maxLengthField(vr)) {
		return "", nil, 0, CauseRedactInvalid
	}
	return out, cuts, count, ""
}

// listCutter returns what cuts the terms of a redact's lists from a piece
// of a value, each standing term (profile.TermStands) becoming the
// replacement, terms that overlap cut as one; nil when the rule names no
// list. It reports the pieces cut, and false past the file's budget for
// the lists' work, the bound clean's lists share (maxCleanWork).
func (r *run) listCutter(a Action) func(s string) (string, int, bool) {
	if a.Lists == 0 || r.en.lists == nil {
		return nil
	}
	return func(s string) (string, int, bool) {
		runes := []rune(s)
		if r.listWork += int64(len(runes)); r.listWork > maxCleanWork {
			return "", 0, false
		}
		left := maxCleanWork - r.listWork
		spans, err := r.en.lists.Find(r.ctx, runes, a.Lists, &left)
		r.listWork = maxCleanWork - left
		if err != nil {
			return "", 0, false
		}
		if len(spans) == 0 {
			return s, 0, true
		}
		cut := make([]bool, len(runes))
		for _, sp := range spans {
			for j := sp[0]; j < sp[1]; j++ {
				cut[j] = true
			}
		}
		var b strings.Builder
		n := 0
		for i, rn := range runes {
			switch {
			case !cut[i]:
				b.WriteRune(rn)
			case i == 0 || !cut[i-1]:
				b.WriteString(a.Replacement)
				n++
			}
		}
		return b.String(), n, true
	}
}

// maxLengthField is the longest value an element of VR vr can be written
// with in explicit VR: 65,534 bytes (the even length under 0xFFFF) for a
// VR of a 16-bit length field, and 2^32-2 for UC and UT, whose field is
// 32 bits (PS3.5 7.1.2). Every value of a multi-valued element may be
// valid alone and the whole still not fit.
func maxLengthField(vr string) int64 {
	if vr == "UC" || vr == "UT" {
		return 1<<32 - 2
	}
	return 0xFFFE
}

// tooMuch is the cause of a cut stopped part way: the file's pattern
// budget, or the matches' bound.
func tooMuch(overBudget bool) Cause {
	if overBudget {
		return CauseTooLarge
	}
	return CauseTooManyMatches
}

// redactNeedles keeps as identifier needles what a redact would cut from a
// value inside a sequence that is removed: the value goes with the
// sequence, and what the rule would have cut where it stood is still a
// text a person's rule chose as identifying, searched for in what the
// file keeps. A value redact would refuse for its matches or its validity
// gives none here, the sequence's removal taking it out; past the file's
// pattern budget the file is refused, as where the value stands.
func (r *run) redactNeedles(act Action, vr, value, path string) error {
	if act.Kind != ActRedact || act.Pattern == nil || !patternVRs[vr] || len(value) > profile.MaxPatternValue {
		return nil
	}
	// The lists' terms are no needle of their own: the check after
	// searches for every term of every list already.
	_, cuts, _, cause := redactValue(act.Pattern, act.Replacement, vr, value, func(n int) bool { return r.spend(n, act.PatternCost) }, nil)
	switch cause {
	case "":
		for _, cut := range cuts {
			r.patternNeedle(cut, path)
		}
	case CauseTooLarge:
		return patternWorkFailure(path)
	}
	return nil
}
