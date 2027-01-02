// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the guided search: the attributes a tenant can be searched on,
// each with what it means and an example; a condition built from one of them in
// steps (the attribute, how to match, the value in its expected form); the
// condition shown in words and as the text the command line takes; the number of
// rows that match; and a few ready examples.

// attrGuide is what a person needs to know about a searchable attribute: what it
// holds, the kind of value it takes (which decides how it may be matched and how
// a value is written) and an example value.
type attrGuide struct {
	meaning string
	kind    string // "text", "number" or "date"
	example string
	// level is the catalog level the attribute belongs to; the series' header
	// attributes have none and are at the series level.
	level v1.SearchLevel
}

// attrGuides are the attributes the archive's search tables hold and the
// catalog fields, with their meaning. An attribute not named here is a header
// value of the file, a text.
var attrGuides = map[string]attrGuide{
	"Modality":              {"kind of series, such as MR, CT or PT", "text", "MR", 0},
	"BodyPartExamined":      {"body part the series covers", "text", "BRAIN", 0},
	"Manufacturer":          {"maker of the scanner", "text", "Siemens", 0},
	"ManufacturerModelName": {"model of the scanner", "text", "Prisma", 0},
	"StationName":           {"name the site gave the scanner", "text", "MR01", 0},
	"SequenceName":          {"name of the pulse sequence", "text", "tfl3d1", 0},
	"SeriesDescription":     {"words the operator gave the series", "text", "t1 mprage", 0},
	"ProtocolName":          {"name of the series protocol", "text", "T1_MPRAGE", 0},
	"StudyDescription":      {"words the operator gave the study", "text", "brain research", 0},
	"ImageType":             {"how the image was made (original, derived)", "text", "ORIGINAL", 0},
	"ScanningSequence":      {"kind of acquisition sequence", "text", "GR", 0},
	"OperatorsName":         {"who ran the series, as the file holds it", "text", "tech1", 0},
	"PatientSex":            {"sex recorded for the patient", "text", "F", 0},
	"PatientAge":            {"age recorded for the patient, such as 034Y", "text", "034Y", 0},
	"SeriesNumber":          {"number of the series in its study", "number", "3", 0},
	"MagneticFieldStrength": {"field strength in tesla", "number", "3", 0},
	"SliceThickness":        {"slice thickness in millimeters", "number", "1.5", 0},
	"RepetitionTime":        {"repetition time in milliseconds", "number", "2300", 0},
	"EchoTime":              {"echo time in milliseconds", "number", "2.9", 0},
	"FlipAngle":             {"flip angle in degrees", "number", "9", 0},
	"AcquisitionDate":       {"day the series was acquired", "date", "2024-01-31", 0},
	"AcquisitionDateTime":   {"day and time the series was acquired", "date", "2024-01-31", 0},
	"study.date":            {"the study's date", "date", "2024-01-31", v1.SearchLevel_SEARCH_LEVEL_STUDY},
	"study.receiver":        {"receiver the study arrived through", "text", "scanner1", v1.SearchLevel_SEARCH_LEVEL_STUDY},
	"calling_ae":            {"AE title of the sender that sent the study", "text", "SCANNER", v1.SearchLevel_SEARCH_LEVEL_STUDY},
	"called_ae":             {"AE title the study was sent to", "text", "NOPACS", v1.SearchLevel_SEARCH_LEVEL_STUDY},
	"patient.label":         {"the patient's label", "text", "pat-u7ltdkd4", v1.SearchLevel_SEARCH_LEVEL_PATIENT},
	"AccessionNumber":       {"number the site gave the order for the study", "text", "A1234567", 0},
	"StudyID":               {"identifier the site gave the study", "text", "S17", 0},
	"PatientID":             {"the patient's identifier after de-identification", "text", "SUBJ-0042", 0},
	"PatientName":           {"the patient's name after de-identification", "text", "Doe^Jane", 0},
	"StudyTime":             {"time of day the study began", "time", "09:30:00", 0},
}

// catalogFields are the fields of the catalog a condition may name beside the
// attributes of the files; the server does not list them as attributes.
var catalogFields = []string{"study.date", "study.receiver", "calling_ae", "called_ae", "patient.label"}

// guideOf is what is known of an attribute: the entry of the table above, or a header
// value read as text.
func guideOf(field string) attrGuide {
	if g, ok := attrGuides[field]; ok {
		return g
	}
	return attrGuide{"a value read from the file's header", "text", "VALUE", 0}
}

// guideForAttr is what is known of an attribute the server listed: the
// program's own guide when it has one, otherwise what the server says of the
// attribute (its words, the form of its value and an example), so an
// attribute added to the archive never shows a placeholder where an example
// belongs.
func guideForAttr(a *v1.SearchAttribute) attrGuide {
	if g, ok := attrGuides[a.GetField()]; ok {
		return g
	}
	g := guideOf(a.GetField())
	if d := a.GetDescription(); d != "" {
		g.meaning = d
	}
	if e := a.GetExample(); e != "" {
		g.example = strings.Trim(e, `"`)
	}
	switch a.GetKind() {
	case "number":
		g.kind = "number"
	case "date":
		g.kind = "date"
	case "time":
		g.kind = "time"
	case "date and time":
		g.kind = "datetime"
	}
	return g
}

// searchOp is a way to match a value: its words, the operator the condition
// language writes and how many values it takes (0, 1, 2, or 3 for a list).
type searchOp struct {
	words string
	op    string
	arity int
}

// opsFor are the ways to match an attribute of a kind.
func opsFor(kind string) []searchOp {
	switch kind {
	case "number":
		return []searchOp{{"equals", "==", 1}, {"is at least", ">=", 1}, {"is at most", "<=", 1}, {"is more than", ">", 1},
			{"is less than", "<", 1}, {"is between", "between", 2}, {"is one of", "in", 3}}
	case "date", "time", "datetime":
		return []searchOp{{"is on", "==", 1}, {"is after", ">", 1}, {"is before", "<", 1}, {"is between", "between", 2}}
	}
	return []searchOp{{"is", "=", 1}, {"is exactly", "==", 1}, {"is not", "!=", 1}, {"starts with", "prefix", 1},
		{"contains", "contains", 1}, {"is one of", "in", 3}, {"is present", "present", 0}, {"is absent", "absent", 0}}
}

// searchCond is one condition: an attribute, how it is matched, and the values,
// already in the form the condition language takes.
type searchCond struct {
	attr string
	op   searchOp
	vals []string
	// level is the level the attribute belongs to when it is not the series'
	// own and the attribute's name does not say: an attribute of an instance's row.
	level v1.SearchLevel
}

// query is the condition as the condition language writes it.
func (s searchCond) query() string {
	switch s.op.arity {
	case 0:
		return s.attr + " " + s.op.op
	case 2:
		return s.attr + " between " + s.vals[0] + " and " + s.vals[1]
	case 3:
		return s.attr + " in (" + strings.Join(s.vals, ", ") + ")"
	}
	return s.attr + " " + s.op.op + " " + s.vals[0]
}

// words is the condition in words, values as the person typed them.
func (s searchCond) words() string {
	shown := s.vals
	switch s.op.arity {
	case 0:
		return s.attr + " " + s.op.words
	case 2:
		return s.attr + " " + s.op.words + " " + shown[0] + " and " + shown[1]
	case 3:
		return s.attr + " " + s.op.words + " " + strings.Join(shown, ", ")
	}
	return s.attr + " " + s.op.words + " " + shown[0]
}

// searchBuild is what the search screen holds: the level, the conditions, and
// the answer of the last run.
type searchBuild struct {
	level v1.SearchLevel
	conds []searchCond
	// order is the fields the rows are sorted by, as the server names them.
	order []*v1.SearchOrder
	// meanings says what each field offered for sorting holds, as the order
	// form's hint does, so the pane words the order the same way.
	meanings map[string]string
	total    *int64
	lower    bool
	ran      bool
}

// params is what the build asks of the server when it is run.
func (b searchBuild) params() searchParams {
	return searchParams{level: b.levelOrSeries(), query: b.queryText(), count: true, order: b.order}
}

// orderText is the order in words for the pane: each field with its
// direction, or the way rows come when none is set.
func (b searchBuild) orderText() string {
	if len(b.order) == 0 {
		return "Order: as archived; a adds a field to sort by, d removes the last"
	}
	parts := make([]string, len(b.order))
	for i, o := range b.order {
		dir := "smallest first"
		if o.GetDescending() {
			dir = "largest first"
		}
		// The direction comes before what the field holds: a pane too narrow
		// for the line cuts its end, and the way a field sorts is what the
		// line is for.
		parts[i] = clean(o.GetField()) + " " + dir
		if m := b.meanings[o.GetField()]; m != "" {
			parts[i] += " (" + clean(m) + ")"
		}
	}
	return "Order: " + strings.Join(parts, ", ")
}

// levelOrSeries is the level a build lists, series when none is set.
func (b searchBuild) levelOrSeries() v1.SearchLevel {
	if b.level == v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED {
		return v1.SearchLevel_SEARCH_LEVEL_SERIES
	}
	return b.level
}

// levelWord is a level's plural, as the screens say it.
func levelWord(l v1.SearchLevel) string {
	switch l {
	case v1.SearchLevel_SEARCH_LEVEL_STUDY:
		return "studies"
	case v1.SearchLevel_SEARCH_LEVEL_PATIENT:
		return "patients"
	case v1.SearchLevel_SEARCH_LEVEL_INSTANCE:
		return "instances"
	}
	return "series"
}

// levelName is a level's singular, as the condition language and the
// command line name it; series is its own plural, so it is not the plural
// cut short.
func levelName(l v1.SearchLevel) string {
	switch l {
	case v1.SearchLevel_SEARCH_LEVEL_STUDY:
		return "study"
	case v1.SearchLevel_SEARCH_LEVEL_PATIENT:
		return "patient"
	case v1.SearchLevel_SEARCH_LEVEL_INSTANCE:
		return "instance"
	}
	return "series"
}

// levelRank orders the levels from the smallest: instance, series, study,
// patient.
func levelRank(l v1.SearchLevel) int {
	switch l {
	case v1.SearchLevel_SEARCH_LEVEL_INSTANCE:
		return -1
	case v1.SearchLevel_SEARCH_LEVEL_STUDY:
		return 1
	case v1.SearchLevel_SEARCH_LEVEL_PATIENT:
		return 2
	}
	return 0
}

// condLevel is the level a condition's attribute belongs to.
func condLevel(s searchCond) v1.SearchLevel {
	if s.level != v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED {
		return s.level
	}
	if l := guideOf(s.attr).level; l != v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED {
		return l
	}
	return v1.SearchLevel_SEARCH_LEVEL_SERIES
}

// queryText is the condition the whole build asks, in the condition language:
// the conditions at the level searched stand as they are, and those of another
// level are reached with has, a level at a time and all of one level together,
// as one row of that level must meet them all.
func (b searchBuild) queryText() string {
	lvl := b.levelOrSeries()
	var direct []string
	groups := map[v1.SearchLevel][]string{}
	var order []v1.SearchLevel
	for _, s := range b.conds {
		k := condLevel(s)
		if k == lvl {
			direct = append(direct, s.query())
			continue
		}
		if _, seen := groups[k]; !seen {
			order = append(order, k)
		}
		groups[k] = append(groups[k], s.query())
	}
	parts := direct
	for _, k := range order {
		inner := strings.Join(groups[k], " and ")
		name := levelName(k)
		switch {
		case k == v1.SearchLevel_SEARCH_LEVEL_SERIES && lvl == v1.SearchLevel_SEARCH_LEVEL_PATIENT:
			parts = append(parts, "has study (has series ("+inner+"))")
		default:
			parts = append(parts, "has "+name+" ("+inner+")")
		}
	}
	return strings.Join(parts, " and ")
}

// wordsText is the whole search in words, before it is run.
func (b searchBuild) wordsText() string {
	lvl := b.levelOrSeries()
	if len(b.conds) == 0 {
		return levelWord(lvl) + ": every one, no condition yet"
	}
	parts := make([]string, len(b.conds))
	for i, s := range b.conds {
		w := s.words()
		if k := condLevel(s); k != lvl {
			if levelRank(k) < levelRank(lvl) {
				w += " (in one of its " + levelWord(k) + ")"
			} else {
				w += " (of its " + levelName(k) + ")"
			}
		}
		parts[i] = w
	}
	return levelWord(lvl) + " where " + strings.Join(parts, " and ")
}

// command is the command of the command line that runs the same search.
func (b searchBuild) command(tenant string) string {
	return paramsCommand(tenant, b.params())
}

// shellWord quotes a word for a shell whatever it holds: single quotes, with
// each quote inside written as '\”, so a condition pastes as it was typed.
func shellWord(s string) string {
	return "'" + strings.ReplaceAll(clean(s), "'", `'\''`) + "'"
}

// paramsCommand is the command line that runs the search p asks for: the
// condition quoted, then the level, the order, the count and the facet.
func paramsCommand(tenant string, p searchParams) string {
	cmd := "nopacs search " + clean(tenant)
	if p.saved != "" {
		// A saved search is run as it was saved: no condition, level or order.
		cmd += " --saved " + clean(p.saved) // a name is of a-z, 0-9, ".", "_" and "-": no quoting
	} else {
		if p.query != "" {
			cmd += " " + shellWord(p.query)
		}
		if p.level != v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED && p.level != v1.SearchLevel_SEARCH_LEVEL_SERIES {
			cmd += " --level " + levelName(p.level)
		}
		if len(p.order) > 0 {
			cmd += " --order " + shellWord(orderWords(p.order))
		}
	}
	if p.count {
		cmd += " --count"
	}
	if p.facet != "" {
		cmd += " --facet " + clean(p.facet)
	}
	return cmd
}

// matches words the answer of the last run, or says how to get one.
func (b searchBuild) matches() string {
	if !b.ran || b.total == nil {
		return "Matches: not counted yet; tab, then run and count, runs the search and counts the rows"
	}
	n := num(*b.total)
	if b.lower {
		n = "at least " + n
	}
	return "Matches: " + n + " " + levelWord(b.levelOrSeries()) + "; tab, then run and count, runs it again and lists them"
}

// condAddedMsg tells the search screen a condition was built.
type condAddedMsg struct{ cond searchCond }

// examplePickedMsg tells the search screen to take a ready example.
type examplePickedMsg struct{ b searchBuild }

// searchActMsg is a key of the search screen, sent to it as a message so the
// screen's state changes in its update and a test can send it.
type searchActMsg struct{ act string }

// toSelf is the command that sends a message to the screen with an id.
func toSelf(id int, msg tea.Msg) tea.Cmd {
	return func() tea.Msg { return deliverMsg{to: id, msg: msg} }
}

// searchExamples are the ready examples: a title and what it asks.
var searchExamples = []struct {
	title string
	b     searchBuild
}{
	{"MR series", searchBuild{conds: []searchCond{{"Modality", opsFor("text")[0], []string{`"MR"`}, 0}}}},
	{"T1 weighted series, by what the series is called", searchBuild{conds: []searchCond{{"SeriesDescription", opsFor("text")[4], []string{`"t1"`}, 0}}}},
	{"Thin slices: under 1.5 mm", searchBuild{conds: []searchCond{{"SliceThickness", opsFor("number")[4], []string{"1.5"}, 0}}}},
	{"Studies that hold a CT series", searchBuild{level: v1.SearchLevel_SEARCH_LEVEL_STUDY, conds: []searchCond{{"Modality", opsFor("text")[0], []string{`"CT"`}, 0}}}},
	{"Studies of 2024", searchBuild{level: v1.SearchLevel_SEARCH_LEVEL_STUDY, conds: []searchCond{{"study.date", opsFor("date")[3], []string{"2024-01-01", "2024-12-31"}, 0}}}},
	{"Patients that have a PET series", searchBuild{level: v1.SearchLevel_SEARCH_LEVEL_PATIENT, conds: []searchCond{{"Modality", opsFor("text")[0], []string{`"PT"`}, 0}}}},
}

// valueFor turns what a person typed into the form the condition language
// takes, or says what is wrong: text in quotes, a number as a number, a date as
// YYYY-MM-DD.
func valueFor(kind, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fault.New(fault.Invalid, "type a value")
	}
	switch kind {
	case "number":
		if _, err := strconv.ParseFloat(raw, 64); err != nil {
			return "", fault.New(fault.Invalid, raw+" is not a number: write it like 1.5 or 3")
		}
		return raw, nil
	case "date":
		d := raw
		if len(d) == 8 {
			d = d[:4] + "-" + d[4:6] + "-" + d[6:]
		}
		if _, err := time.Parse("2006-01-02", d); err != nil {
			return "", fault.New(fault.Invalid, raw+" is not a date: write it like 2024-01-31")
		}
		return d, nil
	case "time", "datetime":
		// A time of day, or a day and time, is written as the file holds it,
		// digits with the separators of ISO 8601, and is not quoted.
		if strings.Trim(raw, "0123456789:.T-") != "" {
			return "", fault.New(fault.Invalid, raw+" is not a time: write it like 09:30:00 or 2024-03-15T09:30:00")
		}
		return raw, nil
	}
	if strings.ContainsAny(raw, "\"\\") {
		return "", fault.New(fault.Invalid, "a value may not hold a double quote or a backslash")
	}
	return `"` + raw + `"`, nil
}

// newConditionForm asks, for one attribute, how to match and the value, with
// what the attribute means, an example and the form its value takes written on
// the form; on enter it tells the search screen the condition it built. values,
// when the archive's values of the attribute are known, are offered as a picker
// for the value (a value typed that is none of them is still taken).
func newConditionForm(c *ctx, owner int, attr string, g attrGuide, values []pickItem) screen {
	ops := opsFor(g.kind)
	words := make([]string, len(ops))
	for i, o := range ops {
		words[i] = o.words
	}
	format := map[string]string{
		"text":     "text, as it is in the file (letters are matched without regard to case)",
		"number":   "a number, such as 1.5",
		"date":     "a date, written 2024-01-31 (or 20240131)",
		"time":     "a time of day, written 09:30:00",
		"datetime": "a day and time, written 2024-03-15T09:30:00",
	}[g.kind]
	match := formField{label: "Match", choices: words}
	if g.kind == "text" {
		match.hint = "\"is\" ignores case and accents; \"is exactly\" matches the value as it is written"
	}
	value := formField{label: "Value", hint: "e.g. " + g.example + "; for \"is one of\" separate values with commas"}
	if len(values) > 0 {
		value = pickerField("Value", "enter picks one of the values the archive holds, or type another; for \"is one of\" type them separated by commas", "value", values, "")
		value.pick.typed = func(text string) error {
			for _, part := range strings.Split(text, ",") {
				if _, err := valueFor(g.kind, part); err != nil {
					return err
				}
			}
			return nil
		}
	}
	intro := []string{
		clean(attr) + ": " + g.meaning + ".",
		"Example: " + clean(attr) + " " + ops[0].words + " " + g.example + ".",
		"Left and right choose how to match; then give the value: " + format + ".",
	}
	if g.kind == "text" {
		intro = append(intro, "\"is\" ignores case and accents (MR matches mr); \"is exactly\" needs the same letters, accents and case.")
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add a condition on " + clean(attr),
		intro:   intro,
		fields: []formField{
			match,
			value,
			{label: "And", hint: "only for \"is between\": the other end, included"},
		},
		verb: "add",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		op := ops[f.fields[0].sel]
		cond := searchCond{attr: attr, op: op, level: g.level}
		switch op.arity {
		case 0:
		case 2:
			a, err := valueFor(g.kind, f.value(1))
			if err != nil {
				return nil, err
			}
			b, err := valueFor(g.kind, f.value(2))
			if err != nil {
				return nil, fault.New(fault.Invalid, "\"is between\" needs the other end in \"And\": "+fault.Message(err))
			}
			cond.vals = []string{a, b}
		case 3:
			for _, part := range strings.Split(f.value(1), ",") {
				v, err := valueFor(g.kind, part)
				if err != nil {
					return nil, err
				}
				cond.vals = append(cond.vals, v)
			}
		default:
			v, err := valueFor(g.kind, f.value(1))
			if err != nil {
				return nil, err
			}
			if op.op == "contains" && len([]rune(strings.Trim(v, `"`))) < 3 {
				return nil, fault.New(fault.Invalid, "\"contains\" needs at least 3 characters in a row")
			}
			cond.vals = []string{v}
		}
		return backThen(1, "condition added", toSelf(owner, condAddedMsg{cond})), nil
	}
	return f
}

// newExamples lists the ready examples; enter takes one into the search screen.
func newExamples(c *ctx, owner int) (screen, tea.Cmd) {
	l := newList(c, topicSearchAttrs, "Search examples", []column{{"EXAMPLE", 12, 50}, {"IN WORDS", 20, 90}}, "no example")
	l.crumbText = "examples"
	l.openWhat = "use it"
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd {
		gen := l.gen
		return c.call(l.id, func(context.Context) tea.Msg {
			rows := make([]row, 0, len(searchExamples))
			for _, e := range searchExamples {
				rows = append(rows, row{cells: []string{e.title, e.b.wordsText()}, ref: e.b})
			}
			return pageMsg{gen: gen, rows: rows}
		})
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		b, _ := r.ref.(searchBuild)
		return backThen(1, "example taken: change it, or tab and choose run and count", toSelf(owner, examplePickedMsg{b}))
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newSearchAttributes makes the search screen: the attributes the tenant's
// search tables hold, each with what it means and an example and whether it is
// filled for every series (a search that names one before it is filled is
// refused), and under them the condition being built, in words, with the
// number of rows it matches. Enter adds a condition on the selected attribute
// in steps; the keys remove one, change the level, run the search, take a ready
// example or type a condition by hand.
func newSearchAttributes(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicSearchAttrs, "Search attributes of "+clean(tenant), []column{{"ATTRIBUTE", 9, 24}, {"MEANING", 12, 46}, {"EXAMPLE", 8, 22}, {"READY", 5, 12}, {"NO VALUE", 8, 8}},
		"the tenant's search tables hold no attribute")
	l.crumbText = "search"
	l.openWhat = "add condition"
	l.params = searchBuild{}
	l.cmdOf = func(l listScreen) string { return l.params.(searchBuild).command(tenant) }
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd { return searchAttributesPage(c, l.id, l.gen, tenant) }
	l.paneRows, l.pane = 6, func(c *ctx, l listScreen, sel *row) []string {
		b := l.params.(searchBuild)
		lines := wrap("Looking for "+b.wordsText(), max(c.w, 10))
		if len(lines) > 2 {
			lines = append(lines[:1], trunc(lines[1], max(c.w-1, 1))+ellipsis)
		}
		for len(lines) < 2 {
			lines = append(lines, "")
		}
		lines = append(lines, b.matches(), b.orderText())
		if l.remark != "" {
			lines = append(lines, l.remark)
		}
		if sel != nil {
			a, lvl := attrOf(sel.ref)
			if a.GetField() == instanceRowsField {
				return paneOf(c, append(lines, "instance rows: one for each file, with its own number, SOP class and image type; choose the level on the search screen to list them")...)
			}
			g := guideAt(a, lvl)
			lines = append(lines, a.GetField()+" ("+g.kind+"): "+g.meaning+"; try: "+a.GetField()+" "+opsFor(g.kind)[0].words+" "+g.example)
		}
		return paneOf(c, lines...)
	}
	l.open = func(c *ctx, l listScreen, r row) tea.Cmd {
		a, lvl := attrOf(r.ref)
		if a.GetField() == instanceRowsField {
			if !a.GetReady() {
				return say("the instance rows are not built yet: tab, then backfill, builds them, and until then a search at the instance level is refused")
			}
			return say("the instance rows are ready: tab, then level, chooses the instance level, and the conditions you add then reach each file's own series, study and patient")
		}
		if !a.GetReady() {
			if a.GetState() == "removing" {
				return say(a.GetField() + " is being removed: a search that names it is refused")
			}
			return say(a.GetField() + " is still being filled: a search that names it is refused until it is ready")
		}
		g := guideAt(a, lvl)
		if g.kind != "text" {
			return push(newConditionForm(c, l.id, a.GetField(), g, nil), nil)
		}
		// The values the archive holds are read first, so the form offers
		// them; a read that fails leaves the value to be typed.
		return facetValuesCall(c, l.id, tenant, a.GetField(), g)
	}
	self := func(act string) func(c *ctx, self screen, _ any) tea.Cmd {
		return func(_ *ctx, s screen, _ any) tea.Cmd { return toSelf(s.sid(), searchActMsg{act}) }
	}
	l.actions = []action{
		{key: "r", help: "run and count", do: self("run")},
		{key: "x", help: "remove last condition", do: self("remove")},
		{key: "l", help: "level", do: self("level")},
		{key: "a", help: "add a field to sort by", do: func(c *ctx, s screen, _ any) tea.Cmd {
			cur, _ := s.(listScreen)
			b := cur.params.(searchBuild)
			if len(b.order) >= maxSearchOrder {
				return say("a search sorts by at most three fields: d removes the last one first")
			}
			return orderFieldsCall(c, s.sid(), tenant, b.levelOrSeries())
		}},
		{key: "d", help: "remove the last sort field", do: self("unorder")},
		{key: "w", help: "worked examples", do: func(c *ctx, s screen, _ any) tea.Cmd {
			ns, cmd := newExamples(c, s.sid())
			return push(ns, cmd)
		}},
		{key: "c", help: "clear", do: self("clear")},
		{key: "s", help: "type a condition", do: func(c *ctx, s screen, _ any) tea.Cmd {
			cur, _ := s.(listScreen)
			p := cur.params.(searchBuild)
			return push(newSearchForm(c, tenant, searchParams{level: p.level, query: p.queryText(), order: p.order}, ""), nil)
		}},
		{key: "v", help: "values of the attribute", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			a, _ := attrOf(ref)
			return push(newSearchForm(c, tenant, searchParams{}, a.GetField()), nil)
		}},
		{key: "n", help: "keep this search by name", do: func(c *ctx, s screen, _ any) tea.Cmd {
			cur, _ := s.(listScreen)
			b := cur.params.(searchBuild)
			return push(newSaveSearchForm(c, tenant, searchParams{level: b.level, query: b.queryText(), order: b.order}), nil)
		}},
		{key: "o", help: "open the saved searches", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			ns, cmd := newSavedList(c, tenant)
			return push(ns, cmd)
		}},
		backfillAction(tenant),
		addAttributeAction(tenant),
		removeAttributeAction(tenant),
	}
	l.actions = allowed(c, tenant, l.actions)
	l.onMsg = func(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
		b := l.params.(searchBuild)
		switch m := msg.(type) {
		case facetValuesMsg:
			return l, push(newConditionForm(c, l.id, m.field, m.guide, m.values), nil), true
		case condAddedMsg:
			b.conds, b.ran = append(append([]searchCond{}, b.conds...), m.cond), false
		case examplePickedMsg:
			b = m.b
		case orderFieldsMsg:
			meanings := map[string]string{}
			for _, ch := range m.fields {
				meanings[ch.field] = ch.meaning
			}
			b.meanings = meanings
			l.params = b
			// A field already in the order is not offered twice.
			var free []orderChoice
			for _, ch := range m.fields {
				if !slices.ContainsFunc(b.order, func(o *v1.SearchOrder) bool { return o.GetField() == ch.field }) {
					free = append(free, ch)
				}
			}
			if len(free) == 0 {
				return l, say("no other field of the " + levelName(b.levelOrSeries()) + " level can sort the rows"), true
			}
			return l, push(newOrderForm(c, l.id, free), nil), true
		case orderAddedMsg:
			b.order, b.ran = append(append([]*v1.SearchOrder{}, b.order...), m.order), false
		case searchActMsg:
			switch m.act {
			case "remove":
				if len(b.conds) > 0 {
					b.conds, b.ran = b.conds[:len(b.conds)-1], false
				}
			case "unorder":
				if len(b.order) > 0 {
					b.order, b.ran = b.order[:len(b.order)-1], false
				}
			case "clear":
				b = searchBuild{level: b.level, order: b.order, meanings: b.meanings}
			case "level":
				// The fields that sort belong to a level: another level's order would be refused.
				b.level, b.order, b.ran = nextLevel(b.levelOrSeries()), nil, false
			case "run":
				return l, searchPage(c, l.id, 0, "", tenant, b.params()), true
			}
		case searchPageMsg:
			if !m.first {
				return l, nil, false
			}
			b.total, b.lower, b.ran = m.total, m.lower, true
			l.params = b
			rl := newSearchResults(c, tenant, b.params())
			rl.gen++
			rl.loading = true
			m.page.gen = rl.gen
			next, _ := rl.update(c, m)
			return l, push(next, nil), true
		default:
			return l, nil, false
		}
		l.params = b
		return l, nil, true
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// nextLevel is the level after l, from series to studies to patients to
// instances and round.
func nextLevel(l v1.SearchLevel) v1.SearchLevel {
	switch l {
	case v1.SearchLevel_SEARCH_LEVEL_SERIES:
		return v1.SearchLevel_SEARCH_LEVEL_STUDY
	case v1.SearchLevel_SEARCH_LEVEL_STUDY:
		return v1.SearchLevel_SEARCH_LEVEL_PATIENT
	case v1.SearchLevel_SEARCH_LEVEL_PATIENT:
		return v1.SearchLevel_SEARCH_LEVEL_INSTANCE
	}
	return v1.SearchLevel_SEARCH_LEVEL_SERIES
}
