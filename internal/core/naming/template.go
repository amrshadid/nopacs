// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"errors"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/label"
)

// counter is a counter placeholder's kind.
type counter int

const (
	// counterVisit is {@visit}: the study's visit number.
	counterVisit counter = iota + 1
	// counterRun is {@run}: the series' run number.
	counterRun
)

// The counters' names, as a template writes them after '@'.
const (
	// VisitCounter is {@visit}.
	VisitCounter = "visit"
	// RunCounter is {@run}.
	RunCounter = "run"
	// RunMark is what stands for {@run} in a series' run base (Counters.Run):
	// a label never holds '{', so no label is a base, and two series whose
	// labels differ only by their run numbers have one base.
	RunMark = "{@run}"
)

// MaxCounterWidth is the widest a counter is padded to: {@visit:9}.
const MaxCounterWidth = 9

// filterKind is one filter of a placeholder.
type filterKind int

const (
	filterClean filterKind = iota + 1
	filterLower
	filterUpper
	filterMax
	filterYear
	filterYearMonth
	filterDate
)

// filter is one parsed filter: its kind and, for max=N, N.
type filter struct {
	kind filterKind
	n    int
}

// Filters returns the filters a placeholder may name, as written, each with
// what it does in a few words: the list a person picks from.
func Filters() []FilterInfo {
	return []FilterInfo{
		{"clean", "each run of characters a label may not hold becomes '_', the ends trimmed"},
		{"lower", "ASCII letters in lower case"},
		{"upper", "ASCII letters in upper case"},
		{"max=N", "cut to its first N characters, N from 1 to 128"},
		{"yyyy", "a date's year (DA or DT: its first 4 digits)"},
		{"yyyymm", "a date's year and month (its first 6 digits)"},
		{"yyyymmdd", "a date's day (its first 8 digits)"},
	}
}

// FilterInfo is one filter a placeholder may name.
type FilterInfo struct {
	// Name is the filter as written.
	Name string
	// Does says what it does.
	Does string
}

// piece is a literal text or one placeholder of a template.
type piece struct {
	literal string // set for literal text only
	attr    string // the attribute as written, for an attribute placeholder
	tag     Tag
	uid     bool    // the attribute's value must also be a UID
	part    string  // the part's name, for a part placeholder
	given   bool    // the part is given from outside the attributes, not an extractor's
	ext     int     // the extractor that takes the part, when it is one's
	hash    bool    // the placeholder gives the keyed hash of the value
	ident   bool    // the placeholder is the patient identity (IdentityPlaceholder)
	counter counter // the counter, for a counter placeholder
	width   int     // the counter's width, 0 for none
	filters []filter
	def     string // the default, when hasDef
	hasDef  bool
	text    string // what is between the braces, before any '|', for a fix
	off     int    // the byte offset of its '{' in the template
}

// cleans reports whether the placeholder's filters clean its value, so
// whatever it held, what reaches the label holds only label characters.
func (p piece) cleans() bool {
	for _, f := range p.filters {
		if f.kind == filterClean {
			return true
		}
	}
	return false
}

// template is one label's parsed template.
type template struct {
	level  string
	pieces []piece
}

// parseTemplate parses one label's template.
func parseTemplate(level, text string) (template, error) {
	t := template{level: level}
	fail := func(off int, msg, fix string) error {
		return &SyntaxError{Field: level, Offset: off, Msg: msg, Fix: fix}
	}
	switch {
	case text == "":
		return t, fail(-1, "is empty", "write literal text, a placeholder such as {#PatientID}, or both")
	case len(text) > MaxTemplateLength:
		return t, fail(-1, "is longer than "+strconv.Itoa(MaxTemplateLength)+" bytes", "")
	}
	lit, holders := 0, 0
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case c == '{':
			if i > lit {
				t.pieces = append(t.pieces, piece{literal: text[lit:i]})
			}
			end := strings.IndexByte(text[i:], '}')
			if end < 0 {
				return t, fail(i, "'{' is not closed", "close it with '}'")
			}
			name := text[i+1 : i+end]
			if strings.IndexByte(name, '{') >= 0 {
				return t, fail(i, "'{' inside a placeholder", "a placeholder holds one name, its filters and a default")
			}
			if holders++; holders > MaxPlaceholders {
				return t, fail(i, "has more than "+strconv.Itoa(MaxPlaceholders)+" placeholders", "take several words out of one attribute with an extractor's pattern")
			}
			p, err := parsePlaceholder(level, name)
			if err != nil {
				var se *SyntaxError
				if !errors.As(err, &se) {
					return t, err
				}
				se.Field, se.Offset = level, i
				return t, se
			}
			p.off = i
			t.pieces = append(t.pieces, p)
			i += end
			lit = i + 1
		case c == '}':
			return t, fail(i, "'}' without '{'", "open the placeholder with '{'")
		case !label.Allowed(c):
			return t, fail(i, "literal text holds "+strconv.QuoteRune(rune(c))+
				"; a label holds only A-Z, a-z, 0-9, '.', '_' and '-'", "write '_' or '-' in its place")
		}
	}
	if lit < len(text) {
		t.pieces = append(t.pieces, piece{literal: text[lit:]})
	}
	if err := t.checkWhole(text); err != nil {
		return t, err
	}
	return t, nil
}

// checkWhole refuses a template no label it makes can be valid: a
// constant that is not a label, a dot at either end, a device name, a
// label always longer than label.MaxLength, or a run counter more than
// once or in a template other than the series'.
func (t template) checkWhole(text string) error {
	fail := func(off int, msg, fix string) error {
		return &SyntaxError{Field: t.level, Offset: off, Msg: msg, Fix: fix}
	}
	first, last := t.pieces[0], t.pieces[len(t.pieces)-1]
	switch {
	case len(t.pieces) == 1 && first.literal != "":
		// A constant: every label it makes is this one.
		if err := label.Check(first.literal); err != nil {
			return fail(-1, "is a constant that is not a valid label: "+err.Error(), "")
		}
	case strings.HasPrefix(first.literal, "."):
		return fail(0, "starts with a dot, so no label it makes is valid", "remove the dot")
	case strings.HasSuffix(last.literal, "."):
		return fail(len(text)-1, "ends with a dot, so no label it makes is valid", "remove the dot")
	case strings.Contains(first.literal, ".") && label.IsDeviceName(first.literal):
		return fail(0, "starts with a name Windows reserves for a device, so no label it makes is valid", "write another word first")
	}
	shortest, runs := 0, 0
	for _, p := range t.pieces {
		switch {
		case p.literal != "":
			shortest += len(p.literal)
		case p.hash:
			shortest += HashLength
		case p.counter != 0:
			shortest += max(p.width, 1)
		default:
			shortest++
		}
		if p.counter == counterRun {
			if runs++; runs > 1 {
				return fail(p.off, "holds {@run} twice", "a series has one run number; write {@run} once")
			}
		}
		if p.counter != 0 && t.level == "patient" {
			return fail(p.off, "{@"+counterName(p.counter)+"} is a study's or a series' number, not a patient's", "use it in the study or the series template")
		}
		if p.counter == counterRun && t.level != "series" {
			return fail(p.off, "{@run} numbers the series of one study, so only the series template holds it", "move it to the series template")
		}
	}
	if shortest > label.MaxLength {
		return fail(-1, "always makes a label longer than "+strconv.Itoa(label.MaxLength)+" characters", "shorten its literal text, or use fewer hashes")
	}
	return nil
}

// CounterPlaceholder parses what is between the braces of a counter
// placeholder written outside a naming rule ("@visit", "@visit:2"), by the
// grammar a naming rule's own counters follow, so one written form means
// one thing wherever it is written. It returns the counter's name as
// written after '@' (VisitCounter or RunCounter) and its width, 0 for
// none; its error is a *SyntaxError with the fault and its fix, whose
// field and offset the caller sets.
func CounterPlaceholder(inner string) (name string, width int, err error) {
	head, _, hasDef := strings.Cut(inner, "|")
	n, rest, hasWidth := strings.Cut(head, ":")
	p, err := parseCounter(inner, n, rest, hasWidth, hasDef)
	if err != nil {
		return "", 0, err
	}
	return counterName(p.counter), p.width, nil
}

// PadCounter writes a counter's number n with leading zeros to width, as a
// label writes it; a number wider than width is written whole, never cut.
func PadCounter(n int64, width int) string { return padded(n, width) }

// counterName returns a counter's name as written after '@'.
func counterName(c counter) string {
	if c == counterRun {
		return RunCounter
	}
	return VisitCounter
}

// parsePlaceholder parses what is between a placeholder's braces: an
// attribute or a part, with its filters and default; either after '#' for
// its keyed hash; or a counter after '@'. Its error is a *SyntaxError
// whose field and offset the caller sets.
func parsePlaceholder(level, inner string) (piece, error) {
	fail := func(msg, fix string) error { return &SyntaxError{Msg: msg, Fix: fix} }
	if inner == "" {
		return piece{}, fail("empty placeholder '{}'", "name an attribute, {PatientID}, or a part, {subject}")
	}
	head, def, hasDef := strings.Cut(inner, "|")
	name, rest, hasFilters := strings.Cut(head, ":")
	switch {
	case strings.HasPrefix(name, "#"):
		if hasFilters || hasDef {
			return piece{}, fail("{"+inner+"} hashes a value and also filters it or gives a default; a hash is of the value as it is",
				"write {"+name+"}, or {"+name[1:]+":"+rest+"} unhashed")
		}
		return parseHashed(inner)
	case strings.HasPrefix(name, "@"):
		return parseCounter(inner, name, rest, hasFilters, hasDef)
	}
	p, err := parseValue(name)
	if err != nil {
		return piece{}, err
	}
	if p.ident {
		return piece{}, fail("{"+IdentityPlaceholder+"} is only hashed: the identity is bytes, not text a label holds", "write {#"+IdentityPlaceholder+"}")
	}
	p.text = head
	if hasFilters {
		for _, f := range strings.Split(rest, ":") {
			ff, err := parseFilter(p, f)
			if err != nil {
				return piece{}, err
			}
			p.filters = append(p.filters, ff)
		}
	}
	if hasDef {
		if err := checkDefault(head, def); err != nil {
			return piece{}, err
		}
		p.def, p.hasDef = def, true
	}
	return p, nil
}

// parseHashed parses a hashed placeholder, {#name}.
func parseHashed(inner string) (piece, error) {
	rest := inner[1:]
	switch {
	case rest == "":
		return piece{}, &SyntaxError{Msg: "'{#}' names nothing to hash", Fix: "write {#PatientID} or {#part}"}
	case strings.HasPrefix(rest, "#"):
		return piece{}, &SyntaxError{Msg: "{" + inner + "} hashes twice", Fix: "write {#" + strings.TrimLeft(rest, "#") + "}"}
	case strings.HasPrefix(rest, "@"):
		return piece{}, &SyntaxError{Msg: "{" + inner + "} hashes a counter; a counter is the archive's own number, which needs no hiding", Fix: "write {" + rest + "}"}
	}
	p, err := parseValue(rest)
	if err != nil {
		return piece{}, err
	}
	p.hash, p.text = true, inner
	return p, nil
}

// parseValue parses the name of an attribute, a part or the patient
// identity.
func parseValue(name string) (piece, error) {
	switch {
	case partName(name):
		return piece{part: name}, nil
	case name == IdentityPlaceholder:
		return piece{attr: name, ident: true}, nil
	}
	tag, err := ParseAttribute(name)
	if err != nil {
		return piece{}, &SyntaxError{Msg: "{" + name + "} " + err.Error(),
			Fix: "name an attribute by its keyword (PatientID, StudyDate) or its tag (0010,4000), or a part in lower case"}
	}
	return piece{attr: name, tag: tag, uid: isUID(name)}, nil
}

// parseCounter parses {@visit}, {@run}, and either with a width, {@run:2}.
func parseCounter(inner, name, rest string, hasWidth, hasDef bool) (piece, error) {
	var p piece
	switch name {
	case "@" + VisitCounter:
		p.counter = counterVisit
	case "@" + RunCounter:
		p.counter = counterRun
	default:
		return piece{}, &SyntaxError{Msg: "{" + name + "} is not a counter; '@' names are the archive's own", Fix: "write {@visit} or {@run}"}
	}
	if hasDef {
		return piece{}, &SyntaxError{Msg: "{" + inner + "} gives a counter a default; a counter always has a value", Fix: "write {" + name + "}"}
	}
	if hasWidth {
		w, err := strconv.Atoi(rest)
		if err != nil || w < 1 || w > MaxCounterWidth || len(rest) != 1 {
			return piece{}, &SyntaxError{Msg: "{" + inner + "}: a counter's width is one digit from 1 to " + strconv.Itoa(MaxCounterWidth),
				Fix: "write {" + name + ":2} for 01, 02 and on"}
		}
		p.width = w
	}
	p.text = inner
	return p, nil
}

// parseFilter parses one filter of placeholder p.
func parseFilter(p piece, f string) (filter, error) {
	switch f {
	case "clean":
		return filter{kind: filterClean}, nil
	case "lower":
		return filter{kind: filterLower}, nil
	case "upper":
		return filter{kind: filterUpper}, nil
	case "yyyy", "yyyymm", "yyyymmdd":
		if p.ident || (p.attr != "" && !isDate(p.attr) && keywordKnown(p.attr)) {
			return filter{}, &SyntaxError{Msg: "{" + p.text + "}: " + f + " reads a date, and " + p.attr + " is not one",
				Fix: "use it on a date: StudyDate, SeriesDate, AcquisitionDate or ContentDate"}
		}
		k := map[string]filterKind{"yyyy": filterYear, "yyyymm": filterYearMonth, "yyyymmdd": filterDate}[f]
		return filter{kind: k}, nil
	}
	if n, ok := strings.CutPrefix(f, "max="); ok {
		v, err := strconv.Atoi(n)
		if err != nil || v < 1 || v > label.MaxLength || strconv.Itoa(v) != n {
			return filter{}, &SyntaxError{Msg: "{" + p.text + "}: max=" + n + " is not a length from 1 to " + strconv.Itoa(label.MaxLength),
				Fix: "write max=16, say"}
		}
		return filter{kind: filterMax, n: v}, nil
	}
	return filter{}, &SyntaxError{Msg: "{" + p.text + "}: " + strconv.Quote(f) + " is not a filter",
		Fix: "the filters are clean, lower, upper, max=N, yyyy, yyyymm and yyyymmdd"}
}

// checkDefault refuses a default that is not literal label text within its
// bound, naming a fix that is.
func checkDefault(head, def string) error {
	if def == "" {
		return &SyntaxError{Msg: "{" + head + "|} gives an empty default", Fix: "write a word after '|', such as {" + head + "|none}"}
	}
	if len(def) > MaxDefaultLength {
		return &SyntaxError{Msg: "{" + head + "|...}: a default is at most " + strconv.Itoa(MaxDefaultLength) + " characters", Fix: ""}
	}
	for i := 0; i < len(def); i++ {
		if !label.Allowed(def[i]) {
			fix := label.Clean(def)
			if fix == "" {
				fix = "none"
			}
			return &SyntaxError{Msg: "{" + head + "|" + def + "}: a default holds only A-Z a-z 0-9 . _ -", Fix: "write " + fix}
		}
	}
	return nil
}

// apply runs a placeholder's filters over v, left to right. A date filter
// over a value that does not begin with the date's digits is NotADate.
func (p piece) apply(v string) (string, *Error) {
	for _, f := range p.filters {
		switch f.kind {
		case filterClean:
			v = label.Clean(v)
		case filterLower:
			v = asciiCase(v, true)
		case filterUpper:
			v = asciiCase(v, false)
		case filterMax:
			if len(v) > f.n {
				v = v[:f.n]
			}
		case filterYear, filterYearMonth, filterDate:
			n := map[filterKind]int{filterYear: 4, filterYearMonth: 6, filterDate: 8}[f.kind]
			if v == "" {
				continue
			}
			if len(v) < n || !digits(v[:n]) {
				return "", &Error{Fault: NotADate}
			}
			v = v[:n]
		}
	}
	return v, nil
}

// asciiCase writes the ASCII letters of s in lower case (lower) or upper
// case, and leaves every other byte as it is, so a value's length never
// changes, as a Unicode case mapping could.
func asciiCase(s string, lower bool) string {
	b := []byte(s)
	for i, c := range b {
		switch {
		case lower && c >= 'A' && c <= 'Z':
			b[i] = c + ('a' - 'A')
		case !lower && c >= 'a' && c <= 'z':
			b[i] = c - ('a' - 'A')
		}
	}
	return string(b)
}

// digits reports whether s is ASCII digits only.
func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// partName reports whether s is a valid name for a part: a lower case
// letter, then lower case letters, digits and '_'. Attribute keywords start
// with an upper case letter, so a placeholder is one or the other by its
// first byte; '@' names are the counters', so no part takes one.
func partName(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

type errorString string

func (e errorString) Error() string { return string(e) }
