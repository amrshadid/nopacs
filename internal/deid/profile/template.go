// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/naming"
)

// A replace or set template is literal text and placeholders. A person
// writes a placeholder as:
//
//   - {#Keyword} or {#GGGGEEEE}: the keyed hash of a top-level text
//     element's value as received, the code a naming rule's {#...} makes;
//   - {label:patient}, {label:study}, {label:series}: the label of the
//     file's patient, study or series in the archive;
//   - {@visit}, or {@visit:N} padded to N digits: the visit number of the
//     file's study among its patient's studies.
//
// A label and a visit number are the archive's own identifiers, made by
// the receiver's naming rule and counters, never a value read from the
// file: PS3.15 E.1 lets a replaced identifier be the de-identified one, so
// a site may write them into Clinical Trial Subject ID (0012,0040) and
// Clinical Trial Time Point ID (0012,0050) (PS3.3 C.7.1.3, C.7.2.3), and
// the file then names its patient and visit as the catalog does. The
// normalized form an expanded profile stores names a hashed element by its
// tag, and the other placeholders as written.

// The label placeholders, as a template writes them between braces.
const (
	labelPatient = "label:patient"
	labelStudy   = "label:study"
	labelSeries  = "label:series"
)

// TemplatePartKind is what one part of a template is.
type TemplatePartKind int

// The kinds of a template's parts.
const (
	// PartText is literal text, its braces written once.
	PartText TemplatePartKind = iota + 1
	// PartHash is the keyed hash of the element TemplatePart.Tag names.
	PartHash
	// PartPatientLabel is the label of the file's patient.
	PartPatientLabel
	// PartStudyLabel is the label of the file's study.
	PartStudyLabel
	// PartSeriesLabel is the label of the file's series.
	PartSeriesLabel
	// PartVisit is the visit number of the file's study, padded to
	// TemplatePart.Width digits.
	PartVisit
)

// TemplatePart is one part of a template of the normalized form.
type TemplatePart struct {
	// Kind is what the part is.
	Kind TemplatePartKind
	// Text is a PartText's text.
	Text string
	// Tag is a PartHash's element.
	Tag uint32
	// Width is a PartVisit's width, 0 for none.
	Width int
}

// TemplateParts splits a template of the normalized form (an expanded
// profile's) into its parts, in order, and reports whether it is of that
// form. It is the one reader of that form: the engine renders a template,
// and finds the elements it reads, through it.
func TemplateParts(tmpl string) ([]TemplatePart, bool) {
	var out []TemplatePart
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			out = append(out, TemplatePart{Kind: PartText, Text: text.String()})
			text.Reset()
		}
	}
	for i := 0; i < len(tmpl); i++ {
		switch {
		case strings.HasPrefix(tmpl[i:], "{{"):
			text.WriteByte('{')
			i++
		case strings.HasPrefix(tmpl[i:], "}}"):
			text.WriteByte('}')
			i++
		case tmpl[i] == '}':
			return nil, false
		case tmpl[i] == '{':
			end := strings.IndexByte(tmpl[i:], '}')
			if end < 0 {
				return nil, false
			}
			p, ok := normalizedPlaceholder(tmpl[i+1 : i+end])
			if !ok {
				return nil, false
			}
			flush()
			out = append(out, p)
			i += end
		default:
			text.WriteByte(tmpl[i])
		}
	}
	flush()
	return out, true
}

// normalizedPlaceholder reads what is between the braces of a placeholder
// of the normalized form.
func normalizedPlaceholder(inner string) (TemplatePart, bool) {
	switch inner {
	case labelPatient:
		return TemplatePart{Kind: PartPatientLabel}, true
	case labelStudy:
		return TemplatePart{Kind: PartStudyLabel}, true
	case labelSeries:
		return TemplatePart{Kind: PartSeriesLabel}, true
	}
	if name, ok := strings.CutPrefix(inner, "#"); ok {
		if len(name) != 8 || !isHex(name) {
			return TemplatePart{}, false
		}
		t, err := strconv.ParseUint(name, 16, 32)
		return TemplatePart{Kind: PartHash, Tag: uint32(t)}, err == nil
	}
	if strings.HasPrefix(inner, "@") {
		name, width, err := naming.CounterPlaceholder(inner)
		if err != nil || name != naming.VisitCounter {
			return TemplatePart{}, false
		}
		return TemplatePart{Kind: PartVisit, Width: width}, true
	}
	return TemplatePart{}, false
}

// ReadsArchive reports whether a template of the normalized form writes a
// label or a visit number: values the caller of the engine gives from the
// archive, never read from the file.
func ReadsArchive(tmpl string) bool {
	parts, _ := TemplateParts(tmpl)
	return slices.ContainsFunc(parts, func(p TemplatePart) bool { return p.Kind >= PartPatientLabel })
}

// RuleReadsArchive reports whether a rule's replace or set template
// writes a label or a visit number (ReadsArchive).
func RuleReadsArchive(r *v1.ProfileRule) bool {
	act := r.GetAction()
	return ReadsArchive(act.GetReplace().GetTemplate() + act.GetSet().GetTemplate())
}

// checkTemplate checks a template a person wrote (the grammar above) and
// returns its normalized form, each hashed element's keyword written as
// its tag, and whether it is valid. A fault is named with its byte
// position in the template and how to write it instead.
func checkTemplate(a at, s string) (string, bool) {
	if len(s) > MaxValueLength {
		a.add(CodeTooLong, "a template is at most %d bytes", MaxValueLength)
		return "", false
	}
	var out strings.Builder
	n := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '}':
			if i+1 < len(s) && s[i+1] == '}' {
				out.WriteString("}}")
				i++
				continue
			}
			a.addTemplate(i, "a lone } ends no placeholder", "write }} for a brace", "a lone } at byte %d; write }} for a brace", i+1)
			return "", false
		case '{':
			if i+1 < len(s) && s[i+1] == '{' {
				out.WriteString("{{")
				i++
				continue
			}
			end := strings.IndexByte(s[i:], '}')
			if end < 0 {
				a.addTemplate(i, "a { is not closed", "close the placeholder with }, or write {{ for a brace", "a { at byte %d is not closed", i+1)
				return "", false
			}
			norm, ok := checkPlaceholderAt(a, s[i+1:i+end], i+1)
			if !ok {
				return "", false
			}
			out.WriteString("{" + norm + "}")
			n++
			i += end
		default:
			if c := s[i]; c < 0x20 || c > 0x7E || c == '\\' {
				a.add(CodeBadValue, "a template's text is printable ASCII without a backslash; byte %d is 0x%02X", i+1, c)
				return "", false
			}
			out.WriteByte(s[i])
		}
	}
	if n > MaxPlaceholders {
		a.add(CodeTooMany, "a template has at most %d placeholders", MaxPlaceholders)
		return "", false
	}
	return out.String(), true
}

// checkPlaceholderAt checks what is between the braces of one placeholder
// that starts at byte pos (from 1) of a template, and returns it as the
// normalized form writes it.
func checkPlaceholderAt(a at, inner string, pos int) (string, bool) {
	switch {
	case inner == labelPatient, inner == labelStudy, inner == labelSeries:
		return inner, true
	case strings.HasPrefix(inner, "label:") || strings.EqualFold(inner, "label"):
		a.addTemplate(pos-1, "names no level the archive labels", "write {label:patient}, {label:study} or {label:series}",
			"{%s} at byte %d names no level the archive labels: write {label:patient}, {label:study} or {label:series}", clipText(inner), pos)
		return "", false
	case strings.HasPrefix(inner, "@"):
		head, _, _ := strings.Cut(inner, "|")
		head, _, _ = strings.Cut(head, ":")
		_, width, err := naming.CounterPlaceholder(inner)
		if head != "@"+naming.VisitCounter {
			a.addTemplate(pos-1, "a profile's template writes the study's visit number only", "write {@visit} or {@visit:2}",
				"{%s} at byte %d: a profile's template writes the study's visit number only; write {@visit} or {@visit:2}", clipText(inner), pos)
			return "", false
		}
		if err != nil {
			msg, fix := err.Error(), ""
			var se *naming.SyntaxError
			if errors.As(err, &se) {
				msg, fix = se.Msg, se.Fix
			}
			words := msg
			if fix != "" {
				words += "; " + fix
			}
			a.addTemplate(pos-1, msg, fix, "at byte %d: %s", pos, words)
			return "", false
		}
		if width > 0 {
			return "@" + naming.VisitCounter + ":" + strconv.Itoa(width), true
		}
		return "@" + naming.VisitCounter, true
	}
	name, hashed := strings.CutPrefix(inner, "#")
	if !hashed {
		a.addTemplate(pos-1, "is not a placeholder: a template holds {#Keyword} (the keyed hash of an element), {label:patient}, {label:study}, {label:series} or {@visit}, and nothing read as received",
			"write {#"+clipText(inner)+"} for its keyed hash",
			"{%s} at byte %d is not a placeholder: a template holds {#Keyword} (the keyed hash of an element), "+
				"{label:patient}, {label:study}, {label:series} or {@visit}, and nothing read as received; write {#%s} for its keyed hash",
			clipText(inner), pos, clipText(inner))
		return "", false
	}
	t, ok := checkPlaceholder(a, name)
	if !ok {
		return "", false
	}
	return "#" + formatTag(t), true
}

// checkPlaceholder checks the element of a hashed placeholder: a standard
// element whose value is text, and returns its tag. A stored form names it
// by tag, checked when it was validated, and the dictionary is not read
// again.
func checkPlaceholder(a at, name string) (uint32, bool) {
	var t uint32
	var ok bool
	if len(name) == 8 && isHex(name) || a.c.stored {
		t, ok = parseTag(a, name)
	} else {
		t, ok = keywordTag(a, name)
	}
	if !ok || !checkStandard(a, t) {
		return 0, false
	}
	if a.c.stored {
		return t, true
	}
	vrs := dictVRs(t)
	if len(vrs) != 1 || !slices.Contains(textVRs, vrs[0]) {
		a.addTemplate(-1, "a hashed placeholder names an element that is not text", "hash an element of VR "+strings.Join(textVRs, ", "),
			"{#%s} is not a text element: a placeholder hashes an element of VR %s", clipText(name), strings.Join(textVRs, ", "))
		return 0, false
	}
	return t, true
}

// checkArchiveFits checks that a normalized template's labels can be
// written into every VR the rule selects: a label holds lower-case
// letters, '.' and '-' (label.Allowed), which a CS value cannot hold
// (PS3.5 6.2: upper-case letters, digits, space and underscore). A visit
// number is digits, which every text VR holds.
func checkArchiveFits(a at, norm string, vrs []string) bool {
	parts, _ := TemplateParts(norm)
	if !slices.ContainsFunc(parts, func(p TemplatePart) bool { return p.Kind >= PartPatientLabel && p.Kind <= PartSeriesLabel }) {
		return true
	}
	if slices.Contains(vrs, "CS") {
		a.addTemplate(-1, "a label holds lower-case letters, '.' and '-', which a value of VR CS cannot (PS3.5 6.2)",
			"write the label into a text element of VR LO, SH, LT, ST, UC, UT or PN, such as ClinicalTrialSubjectID",
			"a label holds lower-case letters, '.' and '-', which a value of VR CS cannot (PS3.5 6.2); write the label into a text element of VR LO, SH, LT, ST, UC, UT or PN, such as ClinicalTrialSubjectID")
		return false
	}
	return true
}

// renderLongest renders a normalized template for the check of what it
// writes: each hashed placeholder at a code's full length, in the case
// hash writes for vr (upper case in CS, which holds no lower-case letter,
// PS3.5 6.2; lower case elsewhere); each label as one letter and the visit
// number as its width's digits (or one), the least they write, since a
// label's length is the naming rule's and a value it makes too long for
// the element holds the file when it is written.
func renderLongest(tmpl, vr string) string {
	code := strings.Repeat("a", HashCodeLength)
	if vr == "CS" {
		code = strings.ToUpper(code)
	}
	parts, _ := TemplateParts(tmpl)
	var out strings.Builder
	for _, p := range parts {
		switch p.Kind {
		case PartText:
			out.WriteString(p.Text)
		case PartHash:
			out.WriteString(code)
		case PartVisit:
			out.WriteString(strings.Repeat("1", max(p.Width, 1)))
		default:
			out.WriteString("a")
		}
	}
	return out.String()
}
