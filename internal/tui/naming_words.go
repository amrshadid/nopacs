// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/core/naming"
)

// This file holds what the naming form says and builds without the server:
// the words of each placeholder a template may hold (so a person picks one
// instead of typing braces), the examples a pattern is shown with, the
// sample values a rule is tried on, and the reading of a refusal's text into
// the field, the offset and the fix it names. The server decides what is
// valid; nothing here refuses a rule.

// The three labels a naming rule makes, in the order a template list shows
// them.
var namingLevels = []string{"patient", "study", "series"}

// labelCharacters says what a label may hold, the same words everywhere the
// form asks for text that reaches a label.
const labelCharacters = "A-Z a-z 0-9 . _ - (at most 128 characters)"

// placeholderHelp lists, in the order a person needs them, what a template
// may hold. It is the one list of the form's introduction.
var placeholderHelp = []string{
	"{Keyword} an attribute's value, {#Keyword} its keyed hash (nothing of the value is in the label), {(0010,4000)} an attribute by tag",
	"{part} a part an extractor read out of an attribute, {part:clean} the same with characters a label may not hold turned into _",
	"{@visit:2} the patient's visit number as 01, 02 (study and series), {@run:2} the series' run number (series only)",
	"filters after the name: :clean :lower :upper :max=N :yyyy :yyyymm :yyyymmdd; a default after |, such as {part|none}",
}

// namingExamples are examples of a value and the pattern that reads parts out
// of it, to pick and adapt.
var namingExamples = []struct{ word, pattern, desc string }{
	{"two parts after a ^", `(?P<subject>[^^]+)\^(?P<visit>[^^]+)`, "SUBJ042^V2 gives subject=SUBJ042, visit=V2"},
	{"two parts after a -", `(?P<subject>[^-]+)-(?P<visit>.+)`, "SUB042-V2 gives subject=SUB042, visit=V2"},
	{"the digits at the end", `[A-Za-z_]*(?P<number>[0-9]+)`, "SUB042 gives number=042"},
	{"after a fixed prefix", `PROJ-(?P<id>.+)`, "PROJ-1234 gives id=1234"},
	{"the whole value", `(?P<value>.+)`, "anything gives value=that text"},
}

// namingFilterWords are the filters a placeholder may take, as the words a
// picker inserts after a placeholder's name.
func namingFilterWords() []pickItem {
	var out []pickItem
	for _, f := range naming.Filters() {
		word := ":" + f.Name
		if f.Name == "max=N" {
			word = ":max=64"
		}
		out = append(out, pickItem{word: word, desc: "filter: " + f.Does})
	}
	return append(out, pickItem{word: "|none", desc: "default: the text a label gets when the value is empty (" + labelCharacters + ")"})
}

// partsOf are the names of the parts a pattern takes, empty when it is not a
// pattern the standard library reads (the server's judgement is the final
// one).
func partsOf(pattern string) []string {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil
	}
	var out []string
	for _, n := range re.SubexpNames() {
		if n != "" {
			out = append(out, n)
		}
	}
	return out
}

// namingPlaceholderItems are the placeholders a template of a level may hold,
// as a picker lists them: the archive's own words first, the parts the
// extractors take, the counters the level has, the filters and the default,
// and then every attribute a rule may name by keyword. A word that begins
// with "{" is inserted as it is, one that begins with ":" or "|" goes into
// the last placeholder, and any other is an attribute's keyword.
func namingPlaceholderItems(level string, extractors []*v1.NamingExtractor) []pickItem {
	items := []pickItem{{word: "{#PatientIdentity}", desc: "the keyed hash of the patient's ID and its issuer: the default patient label"}}
	switch level {
	case "study":
		items = append(items, pickItem{word: "{#StudyInstanceUID}", desc: "the keyed hash of the Study Instance UID: the default study label"})
	case "series":
		items = append(items, pickItem{word: "{#SeriesInstanceUID}", desc: "the keyed hash of the Series Instance UID: the default series label"})
	}
	for i, e := range extractors {
		for _, p := range partsOf(e.GetPattern()) {
			items = append(items, pickItem{word: "{" + p + "}", desc: "a part extractor " + itoa(int64(i+1)) + " reads out of " + clean(e.GetAttribute()) + "; add :clean to make it a label"})
		}
	}
	if level != "patient" {
		items = append(items, pickItem{word: "{@visit:2}", desc: "the patient's visit number, 01 for the first study archived, 02 for the next (the 2 is the width)"})
	}
	if level == "series" {
		items = append(items, pickItem{word: "{@run:2}", desc: "the series' run number among those of the study whose label is otherwise the same: 01, 02 (series only)"})
	}
	items = append(items, namingFilterWords()...)
	keywords := naming.Keywords()
	byWord := map[string]string{}
	for _, it := range dictionaryItems() {
		byWord[it.word] = it.desc
	}
	names := make([]string, 0, len(keywords))
	for k := range keywords {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range names {
		items = append(items, pickItem{word: k, desc: orWords(byWord[k], "an attribute")})
	}
	return items
}

// insertPlaceholder puts a picked word into a template: a placeholder is
// added at the end, a filter or a default goes inside the last placeholder
// (a default replaces the one there), and a keyword becomes {Keyword}, or
// {#Keyword} when hashed.
func insertPlaceholder(template, word string, hash bool) string {
	switch {
	case strings.HasPrefix(word, "{"):
		return template + word
	case strings.HasPrefix(word, ":") || strings.HasPrefix(word, "|"):
		open := strings.LastIndexByte(template, '{')
		end := strings.LastIndexByte(template, '}')
		if open < 0 || end < open {
			return template
		}
		inner := template[open+1 : end]
		bar := strings.IndexByte(inner, '|')
		if word[0] == '|' {
			if bar >= 0 {
				inner = inner[:bar]
			}
			return template[:open+1] + inner + word + template[end:]
		}
		if bar >= 0 {
			return template[:open+1] + inner[:bar] + word + inner[bar:] + template[end:]
		}
		return template[:open+1] + inner + word + template[end:]
	}
	if hash {
		return template + "{#" + word + "}"
	}
	return template + "{" + word + "}"
}

// literalFault says which character of the text outside the braces a label
// cannot hold, or "" when every one can: the line shown under a template as
// it is typed, since the server refuses it when the rule is set.
func literalFault(template string) string {
	inside := false
	for _, r := range template {
		switch {
		case r == '{':
			inside = true
		case r == '}':
			inside = false
		case inside:
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
		default:
			return "the text " + strconv.Quote(string(r)) + " outside braces cannot be in a label: a label holds " + labelCharacters + "; write _ or put the value in a placeholder with :clean"
		}
	}
	return ""
}

// namingFault is a refusal of a rule read into where it is, the offset in
// that field and what is wrong, with the fix when the server gave one.
type namingFault struct {
	// where is "patient", "study" or "series" for a template, "extractor" for
	// an extractor (index counts from 0), and "" for a refusal about the rule
	// as a whole.
	where string
	index int
	// offset is the byte in the template, -1 when the server named none.
	offset int
	text   string
}

// The text of a fault, with or without the "naming: " its server put
// before it in earlier versions.
var (
	templateFaultRe  = regexp.MustCompile(`(?:naming: )?the (patient|study|series) template(?: at offset (\d+))?: (.*)`)
	extractorFaultRe = regexp.MustCompile(`(?:naming: )?extractor (\d+)(?: at offset (\d+))?: (.*)`)
)

// readNamingFault reads a refusal of a naming rule into where it is. The
// server's NamingFault detail names the field, the offset and the fix, so a
// change of the message's wording moves nothing; only an answer without it
// (a server older than the detail) is read from the message's text, and a
// text that names no field is the rule's as a whole.
func readNamingFault(err error) namingFault {
	if d, ok := client.DetailOf(err); ok && d.Naming != nil {
		return namingFaultOf(d.Naming)
	}
	return readNamingFaultText(refusalLine(err))
}

// namingFaultOf reads a NamingFault detail. The detail's fault and fix make
// the text, as the server's message words them.
func namingFaultOf(nf *v1.NamingFault) namingFault {
	f := namingFault{offset: -1, text: clean(nf.GetFault())}
	if fix := nf.GetFix(); fix != "" {
		f.text += "; " + clean(fix)
	}
	switch nf.GetField() {
	case "patient", "study", "series":
		f.where = nf.GetField()
	case "extractor":
		f.where, f.index = "extractor", max(int(nf.GetIndex())-1, 0)
	default:
		// The list of extractors, or the given parts: the rule as a whole.
		return f
	}
	if nf.Offset != nil {
		f.offset = int(nf.GetOffset())
	}
	return f
}

// readNamingFaultText reads the text of a refusal of a naming rule into
// where it is, for an answer that carries no NamingFault detail.
func readNamingFaultText(msg string) namingFault {
	if m := templateFaultRe.FindStringSubmatch(msg); m != nil {
		return namingFault{where: m[1], offset: offsetOf(m[2]), text: m[3]}
	}
	if m := extractorFaultRe.FindStringSubmatch(msg); m != nil {
		n, _ := strconv.Atoi(m[1])
		return namingFault{where: "extractor", index: n - 1, offset: offsetOf(m[2]), text: m[3]}
	}
	return namingFault{offset: -1, text: msg}
}

// offsetOf reads a byte offset, -1 for none.
func offsetOf(s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return -1
}

// marked is a template with a mark at the byte a refusal names, so the
// person sees where it went wrong without counting.
func marked(template string, offset int) string {
	if offset < 0 || offset > len(template) {
		return template
	}
	return template[:offset] + "‸" + template[offset:]
}

// namingFaultWords say in plain words why a file's labels could not be made,
// by the fault word the server answers.
var namingFaultWords = map[string]string{
	"missing":       "the file does not hold that attribute",
	"empty":         "the attribute or a part of it is empty: give the placeholder a default, or make the extractor optional",
	"too_long":      "a value is longer than a label may be",
	"bad_character": "a value holds a character a label may not hold: add :clean to its placeholder",
	"bad_uid":       "the value is not a well-formed UID",
	"no_match":      "an extractor's pattern does not match the whole value",
	"bad_label":     "the labels made are not valid labels (too long once joined, or ending with a dot)",
	"not_a_date":    "a date filter was given a value that does not begin with a date",
}

// resultLine words one sample's answer: its three labels, or why the file
// would be held.
func resultLine(r *v1.NamingResult) string {
	if r.GetFault() == "" {
		return "patient " + clean(r.GetPatientLabel()) + "  study " + clean(r.GetStudyLabel()) + "  series " + clean(r.GetSeriesLabel())
	}
	line := "held at the " + clean(r.GetFaultLabel()) + " label: " + orWords(namingFaultWords[r.GetFault()], clean(r.GetFault()))
	if a := r.GetFaultAttribute(); a != "" {
		line += " (" + clean(a) + ")"
	}
	return line
}

// exampleValues are what a sample holds for an attribute a rule reads and no
// extractor shapes, by keyword; any other attribute gets the word "example".
var exampleValues = map[string]string{
	"PatientID": "PID0001", "PatientName": "DOE^JANE", "SeriesDescription": "T1 MPRAGE", "StudyDescription": "BRAIN MRI",
	"StudyDate": "20240131", "SeriesDate": "20240131", "Modality": "MR", "StudyID": "S001", "SeriesNumber": "2",
	"StudyInstanceUID": "1.2.826.0.1.3680043.8.498.1", "SeriesInstanceUID": "1.2.826.0.1.3680043.8.498.1.1",
	"ProtocolName": "t1_mprage", "PatientComments": "SUBJECT1^V1", "AccessionNumber": "ACC0001",
}

// exampleOf makes a value the pattern matches whole, each named part given
// its name in capitals and a 1 when that fits, else a value built from the
// pattern's own characters; "" when none could be made.
func exampleOf(pattern string) string {
	re, err := regexp.Compile("^(?:" + pattern + ")$")
	if err != nil {
		return ""
	}
	tree, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return ""
	}
	for _, named := range []bool{true, false} {
		v := build(tree, named)
		if v != "" && re.MatchString(v) {
			return v
		}
	}
	return ""
}

// build writes a string the expression's tree matches: a named group by its
// name when named is true, a class by its first printable character.
func build(re *syntax.Regexp, named bool) string {
	switch re.Op {
	case syntax.OpLiteral:
		return string(re.Rune)
	case syntax.OpCapture:
		if named && re.Name != "" {
			return strings.ToUpper(re.Name) + "1"
		}
		return build(re.Sub[0], named)
	case syntax.OpConcat:
		var b strings.Builder
		for _, s := range re.Sub {
			b.WriteString(build(s, named))
		}
		return b.String()
	case syntax.OpAlternate:
		return build(re.Sub[0], named)
	case syntax.OpStar, syntax.OpQuest:
		return ""
	case syntax.OpPlus:
		return build(re.Sub[0], named)
	case syntax.OpRepeat:
		return strings.Repeat(build(re.Sub[0], named), re.Min)
	case syntax.OpCharClass:
		for i := 0; i+1 < len(re.Rune); i += 2 {
			for r := max(re.Rune[i], '0'); r <= re.Rune[i+1] && r < 0x7f; r++ {
				if r > ' ' {
					return string(r)
				}
			}
		}
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return "x"
	}
	return ""
}

// attributesOf are the attributes a rule reads from a file, in the order its
// extractors and templates name them: what a sample must hold.
func attributesOf(r *v1.NamingRule) []string {
	var out []string
	add := func(a string) {
		if a != "" && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	for _, e := range r.GetExtractors() {
		add(e.GetAttribute())
	}
	for _, t := range []string{r.GetPatient(), r.GetStudy(), r.GetSeries()} {
		for _, inner := range placeholdersIn(t) {
			name := strings.TrimPrefix(inner, "#")
			if i := strings.IndexAny(name, ":|"); i >= 0 {
				name = name[:i]
			}
			if name == naming.IdentityPlaceholder {
				add("PatientID")
				continue
			}
			if name == "" || name[0] == '@' || name[0] >= 'a' && name[0] <= 'z' {
				continue
			}
			if _, err := naming.ParseAttribute(name); err == nil {
				add(name)
			}
		}
	}
	return out
}

// placeholdersIn are the texts between the braces of a template.
func placeholdersIn(t string) []string {
	var out []string
	for {
		open := strings.IndexByte(t, '{')
		if open < 0 {
			return out
		}
		end := strings.IndexByte(t[open:], '}')
		if end < 0 {
			return out
		}
		out = append(out, t[open+1:open+end])
		t = t[open+end+1:]
	}
}

// exampleSample is one sample a rule can be tried on: for each attribute it
// reads, the value its extractor's pattern matches, or a typical value.
func exampleSample(r *v1.NamingRule) map[string]string {
	shaped := map[string]string{}
	for _, e := range r.GetExtractors() {
		if v := exampleOf(e.GetPattern()); v != "" {
			shaped[e.GetAttribute()] = v
		}
	}
	out := map[string]string{}
	for _, a := range attributesOf(r) {
		switch v, ok := shaped[a]; {
		case ok:
			out[a] = v
		case exampleValues[a] != "":
			out[a] = exampleValues[a]
		default:
			out[a] = "example"
		}
	}
	return out
}

// extractFlags writes an extractor as the flag that sets it.
func extractFlag(e *v1.NamingExtractor) string {
	opt := ""
	if e.GetOptional() {
		opt = "?"
	}
	return "--naming-extract " + strconv.Quote(clean(e.GetAttribute())+opt+"="+clean(e.GetPattern()))
}

// namingFlagsText writes a naming rule as the flags of "receiver update", for
// the command line under the form.
func namingFlagsText(r *v1.NamingRule) string {
	if r == nil {
		return ""
	}
	w := []string{"--naming-patient " + strconv.Quote(clean(r.GetPatient())), "--naming-study " + strconv.Quote(clean(r.GetStudy())),
		"--naming-series " + strconv.Quote(clean(r.GetSeries()))}
	for _, e := range r.GetExtractors() {
		w = append(w, extractFlag(e))
	}
	return strings.Join(w, " ")
}

// namingRuleLines write a rule out for a person: each template and each
// extractor on a line.
func namingRuleLines(r *v1.NamingRule) []string {
	out := []string{"patient  " + clean(r.GetPatient()), "study    " + clean(r.GetStudy()), "series   " + clean(r.GetSeries())}
	for _, e := range r.GetExtractors() {
		out = append(out, "extract  "+extractorWords(e))
	}
	return out
}

// extractorWords words an extractor: the attribute, the pattern and whether
// it is optional.
func extractorWords(e *v1.NamingExtractor) string {
	opt := "required"
	if e.GetOptional() {
		opt = "optional"
	}
	return clean(e.GetAttribute()) + " " + clean(e.GetPattern()) + " (" + opt + ")"
}
