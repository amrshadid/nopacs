// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"errors"
	"regexp"
	"regexp/syntax"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/repattern"
)

// MaxCreatorLength is the longest private creator an extractor names: a
// private creator element is LO, at most 64 characters (PS3.5 6.2, 7.8.1).
const MaxCreatorLength = 64

// extractor is one parsed Extractor.
type extractor struct {
	attr string // as written
	tag  Tag    // the attribute's tag; for a private one, its group and element byte
	// creator, when not empty, makes the attribute a private one: the
	// element ee of the block its group reserves for this creator (PS3.5
	// 7.8.1).
	creator  string
	re       *regexp.Regexp
	tree     *syntax.Regexp // the pattern as parsed, to tell what a group can hold
	names    []string
	optional bool
}

// extractorField names extractor i (from 0) in a SyntaxError.
func extractorField(i int) string { return "extractor " + strconv.Itoa(i+1) }

// parseExtractors checks and compiles the rule's extractors and gathers
// their parts' names, each unique across them.
func (r *Rule) parseExtractors(list []Extractor) error {
	if len(list) > MaxExtractors {
		return &SyntaxError{Field: "extractors", Offset: -1, Msg: "a rule has at most " + strconv.Itoa(MaxExtractors) + " extractors",
			Fix: "take several parts out of one attribute with one pattern"}
	}
	for i, e := range list {
		x, err := parseExtractor(i, e)
		if err != nil {
			return err
		}
		for _, n := range x.names {
			if j, ok := r.partOf[n]; ok {
				return &SyntaxError{Field: extractorField(i), Offset: -1, Msg: "group name " + strconv.Quote(n) + " is also a group of " + extractorField(j),
					Fix: "give each part a name of its own, such as " + n + strconv.Itoa(i+1)}
			}
			r.partOf[n] = len(r.extractors)
		}
		r.extractors = append(r.extractors, x)
	}
	return nil
}

// parseExtractor checks and compiles extractor i.
func parseExtractor(i int, e Extractor) (extractor, error) {
	fail := func(msg, fix string) error {
		return &SyntaxError{Field: extractorField(i), Offset: -1, Msg: msg, Fix: fix}
	}
	switch {
	case e.Attribute == "":
		return extractor{}, fail("names no attribute to read", "name it by keyword (PatientComments), tag (0010,4000) or private tag (0019,\"CREATOR\",10)")
	case e.Pattern == "":
		return extractor{}, fail("has no pattern", "write a regular expression with a named group, such as (?P<subject>[^^]+)")
	case len(e.Pattern) > MaxPatternLength:
		return extractor{}, fail("its pattern is longer than "+strconv.Itoa(MaxPatternLength)+" bytes", "")
	}
	x := extractor{attr: e.Attribute, optional: e.Optional}
	tag, creator, err := parseExtractorAttribute(e.Attribute)
	if err != nil {
		return extractor{}, fail("attribute "+strconv.Quote(e.Attribute)+" "+err.Error(), "name it by keyword, (gggg,eeee) or (gggg,\"CREATOR\",ee)")
	}
	x.tag, x.creator = tag, creator
	// The bounds every pattern a person writes is held to: repetition
	// counts and compiled size, so one rule's matching is bounded however
	// it is written; the length is this package's own, longer than a
	// search's.
	if _, err := repattern.MeasureWithin(e.Pattern, MaxPatternLength); err != nil {
		return extractor{}, fail(err.Error(), "")
	}
	re, names, err := CompilePattern(e.Pattern)
	if err != nil {
		return extractor{}, fail("its pattern "+err.Error(), "")
	}
	tree, err := syntax.Parse(e.Pattern, syntax.Perl)
	if err != nil {
		return extractor{}, fail("its pattern "+err.Error(), "")
	}
	x.re, x.names, x.tree = re, names, tree
	return x, nil
}

// parseExtractorAttribute reads an extractor's attribute: what
// ParseAttribute reads, or a private tag by its creator written
// (gggg,"CREATOR",ee) as the condition language writes one, its group odd
// and above 0007 and its element a byte (PS3.5 7.8.1).
func parseExtractorAttribute(s string) (Tag, string, error) {
	if !strings.Contains(s, `"`) {
		t, err := ParseAttribute(s)
		return t, "", err
	}
	bad := errors.New(`is not a private tag by creator: (gggg,"CREATOR",ee)`)
	if len(s) < 13 || s[0] != '(' || s[5] != ',' || s[6] != '"' || s[len(s)-1] != ')' || s[len(s)-4] != ',' || s[len(s)-5] != '"' {
		return 0, "", bad
	}
	if !hex4(s[1:5]) || !hexN(s[len(s)-3:len(s)-1], 2) {
		return 0, "", bad
	}
	g, _ := strconv.ParseUint(s[1:5], 16, 16)
	e, _ := strconv.ParseUint(s[len(s)-3:len(s)-1], 16, 8)
	creator := s[7 : len(s)-5]
	switch {
	case g%2 == 0 || g <= 0x0007 || g == 0xFFFF:
		return 0, "", errors.New("is a private tag by creator, whose group is odd and above 0007")
	case creator == "" || len(creator) > MaxCreatorLength || !utf8.ValidString(creator) ||
		strings.ContainsAny(creator, "\\\"") || strings.TrimSpace(creator) != creator || hasControl(creator):
		return 0, "", errors.New("names a creator that is not 1 to " + strconv.Itoa(MaxCreatorLength) +
			" characters of text without a backslash, a quote or a space at either end")
	}
	return NewTag(uint16(g), uint16(e)), creator, nil
}

// hexN reports whether s is exactly n hexadecimal digits.
func hexN(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// hasControl reports whether s holds a control character.
func hasControl(s string) bool {
	for _, c := range s {
		if c < 0x20 || c == 0x7F {
			return true
		}
	}
	return false
}

// value reads the extractor's attribute: by its tag, or for a private one,
// the element of the block whose creator element (gggg,0010) to
// (gggg,00FF) holds the creator (PS3.5 7.8.1), found by looking each one
// up: a data set that reserves no block for it does not hold the
// attribute.
func (x extractor) value(a Attributes) (string, bool) {
	if x.creator == "" {
		return a.Lookup(x.tag)
	}
	g := x.tag.Group()
	for block := uint16(0x10); block <= 0xFF; block++ {
		if c, ok := a.Lookup(NewTag(g, block)); ok && strings.TrimRight(c, " ") == x.creator {
			return a.Lookup(NewTag(g, block<<8|x.tag.Element()&0xFF))
		}
	}
	return "", false
}

// match reads the extractor's attribute and returns its submatches: for a
// required extractor an *Error when it is missing, empty, too long or not
// matched; for an optional one, empty parts for the same values but too
// long, which is refused whatever the extractor says, since no value past
// the bound is read.
func (x extractor) match(level string, a Attributes) ([]string, *Error) {
	fail := func(f Fault) *Error { return &Error{Level: level, Attribute: x.attr, Fault: f} }
	v, ok := x.value(a)
	switch {
	case len(v) > MaxValueLength:
		return nil, fail(TooLong)
	case !ok && !x.optional:
		return nil, fail(Missing)
	case v == "" && !x.optional:
		return nil, fail(Empty)
	}
	if m := x.re.FindStringSubmatch(v); m != nil {
		return m, nil
	}
	if !x.optional {
		return nil, fail(NoMatch)
	}
	return make([]string, len(x.re.SubexpNames())), nil
}

// checkPart refuses an extractor's part a template puts in a label as it
// is (not hashed, not cleaned) whose group can match nothing a label holds:
// every value the pattern matched would then hold the file, which is a
// mistake of the rule, not of the files. And a part of an optional
// extractor with no default: an optional extractor gives empty parts, and
// an empty part with no default holds the file, which an optional
// extractor is there to prevent.
func (r *Rule) checkPart(level string, p piece) error {
	x := r.extractors[p.ext]
	if x.optional && !p.hasDef && !p.hash {
		return &SyntaxError{Field: level, Offset: p.off, Msg: "{" + p.part + "} comes from an optional extractor, so it may be empty, and it has no default",
			Fix: "give it a default: {" + p.text + "|none}"}
	}
	if p.hash || p.cleans() {
		return nil
	}
	if g := groupNamed(x.tree, p.part); g != nil && !labelChars(g).some {
		return &SyntaxError{Field: level, Offset: p.off, Msg: "{" + p.part + "} can only hold characters a label may not hold (A-Z a-z 0-9 . _ - only)",
			Fix: "write {" + p.part + ":clean}, or hash it as {#" + p.part + "}"}
	}
	return nil
}

// groupNamed returns the subtree of the capture group named name in re.
func groupNamed(re *syntax.Regexp, name string) *syntax.Regexp {
	if re.Op == syntax.OpCapture && re.Name == name {
		return re
	}
	for _, s := range re.Sub {
		if g := groupNamed(s, name); g != nil {
			return g
		}
	}
	return nil
}

// allowedRune reports whether a label may hold c: an ASCII character
// label.Allowed takes.
func allowedRune(c rune) bool {
	for i := 0; i < len(labelBytes); i++ {
		if rune(labelBytes[i]) == c {
			return true
		}
	}
	return false
}

// labelBytes are the bytes label.Allowed takes, in one string.
var labelBytes = func() string {
	var b []byte
	for c := 0; c < utf8.RuneSelf; c++ {
		if label.Allowed(byte(c)) {
			b = append(b, byte(c))
		}
	}
	return string(b)
}()

// reach is what a regular expression can match, of the strings made only of
// the bytes a label may hold: the empty string (empty), and one that is not
// empty (some).
type reach struct{ empty, some bool }

// labelChars returns what re can match of the strings a label may hold. It
// answers by the parsed tree, so it errs toward yes: a pattern it passes
// may still match no such string in a context it does not model (a word
// boundary), and the file is then held with its fault as any other.
func labelChars(re *syntax.Regexp) reach {
	switch re.Op {
	case syntax.OpNoMatch:
		return reach{}
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText,
		syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return reach{empty: true}
	case syntax.OpLiteral:
		for _, c := range re.Rune {
			if !allowedRune(c) {
				return reach{}
			}
		}
		return reach{empty: len(re.Rune) == 0, some: len(re.Rune) > 0}
	case syntax.OpCharClass:
		for i := 0; i+1 < len(re.Rune); i += 2 {
			for c := re.Rune[i]; c <= re.Rune[i+1] && c < utf8.RuneSelf; c++ {
				if allowedRune(c) {
					return reach{some: true}
				}
			}
		}
		return reach{}
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return reach{some: true}
	case syntax.OpCapture:
		return labelChars(re.Sub[0])
	case syntax.OpStar, syntax.OpQuest:
		return reach{empty: true, some: labelChars(re.Sub[0]).some}
	case syntax.OpPlus:
		return labelChars(re.Sub[0])
	case syntax.OpRepeat:
		s := labelChars(re.Sub[0])
		if re.Min == 0 {
			return reach{empty: true, some: s.some && re.Max != 0}
		}
		return s
	case syntax.OpConcat:
		out := reach{empty: true}
		for _, s := range re.Sub {
			c := labelChars(s)
			if !c.empty && !c.some {
				return reach{}
			}
			out.some = out.some || c.some
			out.empty = out.empty && c.empty
		}
		return out
	case syntax.OpAlternate:
		var out reach
		for _, s := range re.Sub {
			c := labelChars(s)
			out.empty, out.some = out.empty || c.empty, out.some || c.some
		}
		return out
	}
	return reach{empty: true, some: true}
}

// Parts returns the parts the rule's extractors take out of a's
// attributes, by name: what a person checks a pattern against before the
// rule is set. An extractor whose attribute is missing, empty, past its
// bound or not matched gives none of its parts; that fault is the labels'
// to report (LabelsCounted). The values are the sender's, as received: a
// caller shows them only to someone who may read original values.
func (r *Rule) Parts(a Attributes) map[string]string {
	out := map[string]string{}
	for _, x := range r.extractors {
		v, ok := x.value(a)
		if !ok || len(v) > MaxValueLength {
			continue
		}
		m := x.re.FindStringSubmatch(v)
		if m == nil {
			continue
		}
		for i, name := range x.re.SubexpNames() {
			if name != "" && i < len(m) {
				out[name] = m[i]
			}
		}
	}
	return out
}
