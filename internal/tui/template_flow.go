// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/pixeltemplate"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/randid"
)

// This file is the guided add and change of a pixel template. The steps are a
// sample (or nothing), the device and the image's size, the rectangles with a
// text outline of them, a preview of the template at work on samples through
// the server, and only then the save. The device is read from the sample, so
// it is never typed when a sample is at hand.

// The labels of the flow's forms.
const (
	lblStart        = "Start from"
	lblTemplateFile = "File"
	lblHeldPick     = "Held file"
	lblInstancePick = "Instance"
	lblTplProfile   = "Profile"
	lblTplVersion   = "Version"
	lblManufacturer = "Manufacturer"
	lblModel        = "Model"
	lblStation      = "Station"
	lblSopClass     = "SOP class"
	lblRows         = "Rows"
	lblColumns      = "Columns"
	sopAny          = "any"
)

// templateDraft is what the guided flow holds between its screens: the
// template being made, the sample it came from, the profile the preview runs
// through and the key a save carries. Its screens share one pointer, so the
// rectangles a form changes are the ones the editor shows.
type templateDraft struct {
	tenant string
	// change says the flow changes the template orig; its device and size
	// are its key and stay.
	change bool
	orig   *v1.PixelTemplate
	t      *v1.PixelTemplate
	idem   string
	sample deviceSample
	has    bool
	used   []*v1.PixelTemplateUse
	// depth is how many screens the flow stands on, so a save leaves them all.
	depth int
	// readOnly says the draft is a stored template previewed as it is: the
	// preview offers no save.
	readOnly bool
}

// templateStartData is what the flow's first screen is built from.
type templateStartData struct {
	set  choiceSet
	used []*v1.PixelTemplateUse
}

// profileFromUse is the profile version a template is in force through, the
// first one the server lists, or none.
func profileFromUse(used []*v1.PixelTemplateUse) (profile.Ref, bool) {
	for _, u := range used {
		if u.GetProfile().GetName() != "" {
			return profile.Ref{Name: u.GetProfile().GetName(), Version: u.GetProfile().GetVersion()}, true
		}
	}
	return profile.Ref{}, false
}

// readTemplateStart reads the choices the first screen offers and where
// templates are in force.
func readTemplateStart(masked bool, tenant string, c *ctx) func(ctx context.Context, cl *client.Client) (any, error) {
	want := choiceWant{profiles: true, acc: c.acc, loc: c.loc}
	if !masked {
		want.heldFiles = &heldFilter{cause: causeNoTemplate}
	}
	return func(ctx context.Context, cl *client.Client) (any, error) {
		set, err := readChoices(ctx, cl, tenant, want)
		if err != nil {
			return nil, err
		}
		_, used, err := listTemplates(ctx, cl, tenant)
		if err != nil {
			return nil, err
		}
		return templateStartData{set: set, used: used}, nil
	}
}

// newAddTemplateFlow opens the guided add. held, when set, is a held file the
// flow starts from, so the device is never typed.
func newAddTemplateFlow(c *ctx, tenant, held string) tea.Cmd {
	return readThen(c, "Add pixel templates to "+clean(tenant), "nopacs deid template create "+clean(tenant), topicTemplates,
		readTemplateStart(c.acc.maskedKey(), tenant, c), func(c *ctx, v any) (screen, tea.Cmd) {
			d, _ := v.(templateStartData)
			return newTemplateStart(c, tenant, held, d).startReads(c)
		})
}

// newChangeTemplateFlow opens the editor on the rectangles of a template that
// exists, its device and size fixed: the change goes through
// UpdatePixelTemplate in one step, with the etag the template was read with.
func newChangeTemplateFlow(c *ctx, tenant string, t *v1.PixelTemplate) tea.Cmd {
	return readThen(c, "Change the template of "+clean(t.GetManufacturer())+" "+clean(t.GetModel()), "nopacs deid template update "+clean(tenant), topicTemplates,
		func(ctx context.Context, cl *client.Client) (any, error) {
			_, used, err := listTemplates(ctx, cl, tenant)
			return templateStartData{used: used}, err
		}, func(c *ctx, v any) (screen, tea.Cmd) {
			data, _ := v.(templateStartData)
			cp := &v1.PixelTemplate{Manufacturer: t.GetManufacturer(), Model: t.GetModel(), Station: t.GetStation(), SopClass: t.GetSopClass(),
				Rows: t.GetRows(), Columns: t.GetColumns(), Etag: t.GetEtag()}
			for _, r := range t.GetRectangles() {
				cp.Rectangles = append(cp.Rectangles, &v1.PixelRectangle{X: r.GetX(), Y: r.GetY(), Width: r.GetWidth(), Height: r.GetHeight(),
					FromRight: r.GetFromRight(), FromBottom: r.GetFromBottom()})
			}
			d := &templateDraft{tenant: tenant, change: true, orig: t, t: cp, used: data.used, depth: 3}
			return newRectEditor(c, d)
		})
}

// startCommand is the command the first screen's choices come to.
func startCommand(tenant string, f formScreen) string {
	if f.valueOf(lblStart) == startList {
		return "nopacs deid template import " + clean(tenant) + " " + orWords(clean(f.valueOf(lblTemplateFile)), "FILE")
	}
	return "nopacs deid template create " + clean(tenant) + " --manufacturer M --model M --rows N --columns N --rect x,y,w,h"
}

// newTemplateStart is the first screen: where the device comes from. A
// sample is a file on this machine, a held file (the ones held for want of a
// template) or an archived instance; nothing at all is also a way, and a file
// of ready templates is another.
func newTemplateStart(c *ctx, tenant, held string, data templateStartData) formScreen {
	set := data.set
	starts := []string{startFile}
	if !c.acc.maskedKey() && len(set.picks[pickHeldFile]) > 0 {
		starts = append(starts, startHeld)
	}
	starts = append(starts, startArchived, startList, startScratch)
	sel := 0
	if held != "" {
		sel = max(templateIndexOf(starts, startHeld), 0)
	}
	heldField := pickerField(lblHeldPick, "when starting from a held file: one held for want of a template", "held file", set.picks[pickHeldFile], held)
	if len(set.picks[pickHeldFile]) == 0 {
		heldField = emptyChoice(lblHeldPick, "no file is held for want of a template")
	}
	ref, hasRef := profileFromUse(data.used)
	preset, version := "", ""
	if hasRef {
		preset, version = ref.Name, strconv.Itoa(int(ref.Version))
	}
	var names []pickItem
	for _, p := range set.profiles {
		name, latest := splitProfile(p)
		names = append(names, pickItem{word: name, desc: "latest version " + latest})
	}
	profileField := pickerField(lblTplProfile, "the profile that reads a held file's size and previews the template: one with a pixel rule that fills by template", "profile", names, preset)
	if len(names) == 0 {
		profileField = emptyChoice(lblTplProfile, "the tenant has no profile: a template is previewed through one")
	}
	var vitems []pickItem
	if version != "" {
		vitems = []pickItem{{word: version}}
	}
	versionField := pickerField(lblTplVersion, "empty: the latest; newest first", "profile version", vitems, version)
	versionField.pick.parent, versionField.pick.read = lblTplProfile, profileVersionsOf(tenant)
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add pixel templates to " + clean(tenant),
		intro: []string{
			"A pixel template names the rectangles of an image to blank for one device and image size. Start from a sample and the device and size are read from it, never typed; the sample's pixels are never read or shown.",
			"Nothing is saved until the preview on samples, and then only when you choose to.",
		},
		fields: []formField{
			{label: lblStart, choices: starts, sel: sel},
			{label: lblTemplateFile, hint: "a file on this machine: a DICOM file as a sample, or the JSON or CSV file of templates"},
			heldField,
			catalogField(lblInstancePick, "an archived instance: enter walks the catalog", catalogSpec{tenant: tenant, shallowest: levelInstance, deepest: levelInstance}, ""),
			profileField, versionField,
		},
		verb:    "go on",
		topic:   topicTemplates,
		refusal: true,
	}
	f.cmdOf = func(f formScreen) string { return startCommand(tenant, f) }
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		var trial *profile.Ref
		if f.valueOf(lblTplProfile) != "" {
			r, err := versionOf(f, lblTplProfile, lblTplVersion)
			if err != nil {
				return nil, err
			}
			trial = &r
		}
		switch start := f.valueOf(lblStart); start {
		case startList:
			path := f.valueOf(lblTemplateFile)
			if path == "" {
				return nil, fault.New(fault.Invalid, "give the path of the file of templates")
			}
			return c.call(f.id, func(context.Context) tea.Msg {
				ts, err := pixeltemplate.ReadFile(path)
				if err != nil {
					return failMsg{err}
				}
				return templateFileMsg{templates: ts, path: path}
			}), nil
		case startScratch:
			return c.call(f.id, func(context.Context) tea.Msg {
				return tplSampleMsg{d: deviceSample{what: "no sample", source: startScratch}, trial: trial}
			}), nil
		default:
			value, field := "", ""
			switch start {
			case startFile:
				value, field = f.valueOf(lblTemplateFile), "give the path of a DICOM file"
			case startHeld:
				value, field = f.valueOf(lblHeldPick), "pick a held file"
			case startArchived:
				value, field = f.valueOf(lblInstancePick), "pick an instance (enter on Instance walks the catalog down to one)"
				if strings.Count(value, "/") != 3 {
					value = ""
				}
			}
			if value == "" {
				return nil, fault.New(fault.Invalid, field)
			}
			return c.call(f.id, func(ctx context.Context) tea.Msg {
				var d deviceSample
				var err error
				switch start {
				case startFile:
					d, err = readLocalDevice(value)
				case startHeld:
					d, err = readHeldDevice(ctx, cl, tenant, value, trial)
				default:
					d, err = readArchivedDevice(ctx, cl, tenant, value)
				}
				if err != nil {
					return failMsg{err}
				}
				return tplSampleMsg{d: d, trial: trial}
			}), nil
		}
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		switch m := msg.(type) {
		case tplSampleMsg:
			f.busy = false
			d := &templateDraft{tenant: tenant, idem: randid.Base32(10), sample: m.d, has: m.d.source != startScratch, used: data.used, depth: 5,
				t: &v1.PixelTemplate{}}
			return f, push(newDeviceForm(c, d), nil), true
		case templateFileMsg:
			f.busy = false
			return f, push(newTemplateFilePlan(c, tenant, m), nil), true
		}
		return nil, nil, false
	}
	return f
}

// indexOf is the position of a word in a list, or -1.
func templateIndexOf(words []string, w string) int {
	for i, x := range words {
		if x == w {
			return i
		}
	}
	return -1
}

// tplSampleMsg is a sample read; templateFileMsg a file of templates read.
type (
	tplSampleMsg struct {
		d     deviceSample
		trial *profile.Ref
	}
	templateFileMsg struct {
		templates []*v1.PixelTemplate
		path      string
	}
)

// newDeviceForm asks for the device and the image's size, filled from the
// sample. The class is the sample's or any; the station empty is any.
func newDeviceForm(c *ctx, d *templateDraft) formScreen {
	s := d.sample
	classes := []string{sopAny}
	if s.sopClass != "" {
		classes = append(classes, s.sopClass)
	}
	size := func(n int32) string {
		if n < 1 {
			return ""
		}
		return strconv.Itoa(int(n))
	}
	intro := []string{
		"The device and the size are what the engine matches an image on: the manufacturer and model compared with case ignored, the rows and columns exactly. A template for a station is used before one for any station.",
	}
	if s.what != "" && d.has {
		intro = append(intro, "Read from "+clean(s.what)+"; check them before going on.")
	}
	if s.note != "" {
		intro = append(intro, clean(s.note))
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "The device and the image size",
		intro:   intro,
		fields: []formField{
			filled(lblManufacturer, "Manufacturer (0008,0070)", s.manufacturer),
			filled(lblModel, "Manufacturer's Model Name (0008,1090)", s.model),
			filled(lblStation, "Station Name (0008,1010); empty: any station of the device", s.station),
			{label: lblSopClass, choices: classes, sel: len(classes) - 1},
			filled(lblRows, "the image's Rows, 1 to 65535", size(s.rows)),
			filled(lblColumns, "the image's Columns, 1 to 65535", size(s.columns)),
		},
		verb:    "go on",
		topic:   topicTemplates,
		refusal: true,
		cmd:     "nopacs deid template create TENANT --manufacturer M --model M --rows N --columns N --rect x,y,w,h",
	}
	f.cmdOf = func(f formScreen) string {
		return "nopacs deid template create " + clean(d.tenant) + " --manufacturer " + argText(f.valueOf(lblManufacturer)) + " --model " + argText(f.valueOf(lblModel)) +
			" --rows " + orWords(f.valueOf(lblRows), "N") + " --columns " + orWords(f.valueOf(lblColumns), "N") + " --rect x,y,w,h"
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.valueOf(lblManufacturer) == "" || f.valueOf(lblModel) == "" {
			return nil, fault.New(fault.Invalid, "the manufacturer and the model are required")
		}
		rows, err := wholeIn(f.valueOf(lblRows), "the rows", 1, maxTemplateSide)
		if err != nil {
			return nil, err
		}
		cols, err := wholeIn(f.valueOf(lblColumns), "the columns", 1, maxTemplateSide)
		if err != nil {
			return nil, err
		}
		class := f.valueOf(lblSopClass)
		if class == sopAny {
			class = ""
		}
		d.t.Manufacturer, d.t.Model, d.t.Station, d.t.SopClass = f.valueOf(lblManufacturer), f.valueOf(lblModel), f.valueOf(lblStation), class
		d.t.Rows, d.t.Columns = rows, cols
		s, cmd := newRectEditor(c, d)
		return push(s, cmd), nil
	}
	return f
}

// templateArgs are the arguments that name one template on the command line. A
// template of one station or one SOP class is another template than the one for
// any, so both are written when they are set.
func templateArgs(tenant string, t *v1.PixelTemplate) string {
	out := clean(tenant) + " --manufacturer " + argText(t.GetManufacturer()) + " --model " + argText(t.GetModel()) +
		" --rows " + strconv.Itoa(int(t.GetRows())) + " --columns " + strconv.Itoa(int(t.GetColumns()))
	if t.GetStation() != "" {
		out += " --station " + argText(t.GetStation())
	}
	if t.GetSopClass() != "" {
		out += " --sop-class " + clean(t.GetSopClass())
	}
	return out
}

// argText writes a value as a command line argument.
func argText(s string) string {
	if s == "" {
		return "M"
	}
	if strings.ContainsAny(s, " \t\"'") {
		return strconv.Quote(clean(s))
	}
	return clean(s)
}

// rectRows are the draft's rectangles as the rows of the editor.
func rectRows(d *templateDraft) []row {
	rows := make([]row, 0, len(d.t.GetRectangles()))
	for i, r := range d.t.GetRectangles() {
		from := cornerWords(r)
		from = strings.TrimPrefix(from, "measured from the ")
		mark := string([]rune(outlineMarks)[min(i, len(outlineMarks)-1)])
		rows = append(rows, row{cells: []string{mark, itoa(int64(r.GetX())), itoa(int64(r.GetY())), itoa(int64(r.GetWidth())), itoa(int64(r.GetHeight())), from}, ref: i})
	}
	return rows
}

// newRectEditor is the list of the draft's rectangles with its keys: add,
// change, remove, a band across the top or the bottom, the outline, and on to
// the preview. The line under the table says whether they fit the frame.
func newRectEditor(c *ctx, d *templateDraft) (screen, tea.Cmd) {
	l := newList(c, topicTemplates, "Rectangles of "+clean(d.t.GetManufacturer())+" "+clean(d.t.GetModel())+" "+templateSizeText(d.t),
		[]column{{"#", 1, 3}, {"X", 1, 7}, {"Y", 1, 7}, {"WIDTH", 5, 7}, {"HEIGHT", 6, 7}, {"MEASURED FROM", 8, 14}}, "no rectangle yet; a adds one; tab, then add a band, adds a band")
	l.crumbText = "rectangles"
	l.cmd = "nopacs deid template create " + clean(d.tenant) + " ... " + rectFlags(d)
	l.noPane = false
	l.paneRows = 3
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd {
		gen := l.gen
		return c.call(l.id, func(context.Context) tea.Msg { return pageMsg{gen: gen, rows: rectRows(d)} })
	}
	l.cmdOf = func(listScreen) string {
		return "nopacs deid template " + map[bool]string{true: "update", false: "create"}[d.change] + " " + clean(d.tenant) + " ... " + rectFlags(d)
	}
	l.pane = func(c *ctx, _ listScreen, _ *row) []string {
		rows, cols := int(d.t.GetRows()), int(d.t.GetColumns())
		line := "all " + strconv.Itoa(len(d.t.GetRectangles())) + " rectangle(s) lie inside the " + strconv.Itoa(cols) + " by " + strconv.Itoa(rows) + " image"
		if p := rectsProblem(d.t.GetRectangles(), rows, cols); p != "" {
			line = c.st.bad(p)
		}
		return append(wrap(line, c.w-2), c.st.faint("tab then outline draws it, and next previews on samples; nothing is saved before"))
	}
	edit := func(c *ctx, idx int) tea.Cmd { return push(newRectForm(c, d, idx), nil) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd { i, _ := r.ref.(int); return edit(c, i) }
	l.actions = []action{
		{key: "a", help: "add a rectangle", do: func(c *ctx, _ screen, _ any) tea.Cmd { return edit(c, -1) }},
		{key: "e", help: "change the rectangle", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd { i, _ := ref.(int); return edit(c, i) }},
		{key: "d", help: "remove the rectangle", needsRow: true, do: func(c *ctx, self screen, ref any) tea.Cmd {
			i, _ := ref.(int)
			rs := d.t.GetRectangles()
			if i < 0 || i >= len(rs) {
				return nil
			}
			d.t.Rectangles = append(append([]*v1.PixelRectangle{}, rs[:i]...), rs[i+1:]...)
			to := self.sid()
			return tea.Batch(say("rectangle "+strconv.Itoa(i+1)+" removed from the draft; a adds one again"),
				func() tea.Msg { return deliverMsg{to: to, msg: reloadMsg{}} })
		}},
		{key: "b", help: "add a band across the top or bottom", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newBandForm(c, d), nil) }},
		{key: "o", help: "outline", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newOutlineScreen(c, d), nil) }},
		{key: "n", help: "next: preview on samples", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			if p := rectsProblem(d.t.GetRectangles(), int(d.t.GetRows()), int(d.t.GetColumns())); p != "" {
				return say("not yet: " + p)
			}
			return newPreviewFlow(c, d)
		}},
	}
	return l.start(c)
}

// rectFlags are the draft's rectangles as --rect flags.
func rectFlags(d *templateDraft) string {
	var out []string
	for _, r := range d.t.GetRectangles() {
		out = append(out, "--rect "+rectsText([]*v1.PixelRectangle{r}))
	}
	return strings.Join(out, " ")
}

// The corners a rectangle's position is measured from.
var cornerChoices = []string{"top left", "top right", "bottom left", "bottom right"}

// newRectForm adds the rectangle idx of the draft, or with idx below zero a
// new one. The line under the form says as each key is typed whether the
// rectangle lies inside the image.
func newRectForm(c *ctx, d *templateDraft, idx int) formScreen {
	r := &v1.PixelRectangle{}
	heading := "Add a rectangle"
	if idx >= 0 && idx < len(d.t.GetRectangles()) {
		r, heading = d.t.GetRectangles()[idx], "Change rectangle "+strconv.Itoa(idx+1)
	} else {
		idx = -1
	}
	sel := 0
	if r.GetFromRight() {
		sel++
	}
	if r.GetFromBottom() {
		sel += 2
	}
	num := func(n int32) string {
		if idx < 0 {
			return ""
		}
		return strconv.Itoa(int(n))
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: heading,
		intro: []string{
			"Pixels, measured from the corner named under Measured from: X is the distance from the left (or right) edge, Y from the top (or bottom). The rectangle must lie inside the " +
				strconv.Itoa(int(d.t.GetColumns())) + " by " + strconv.Itoa(int(d.t.GetRows())) + " image.",
		},
		fields: []formField{
			filled("X", "the left side's distance from the edge, 0 or more", num(r.GetX())),
			filled("Y", "the top's distance from the edge, 0 or more", num(r.GetY())),
			filled("Width", "1 to 65535", num(r.GetWidth())),
			filled("Height", "1 to 65535", num(r.GetHeight())),
			{label: "Measured from", choices: cornerChoices, sel: sel},
		},
		verb:    "keep",
		topic:   topicTemplates,
		refusal: true,
		cmdOf: func(formScreen) string {
			return "nopacs deid template create " + clean(d.tenant) + " ... " + rectFlags(d) + " --rect x,y,w,h[,from-right][,from-bottom]"
		},
	}
	read := func(f formScreen) (*v1.PixelRectangle, error) {
		var vals [4]int32
		for i, name := range []string{"X", "Y", "Width", "Height"} {
			n, err := wholeIn(f.valueOf(name), name, 0, maxTemplateSide)
			if err != nil {
				return nil, err
			}
			vals[i] = n
		}
		corner := templateIndexOf(cornerChoices, f.valueOf("Measured from"))
		return &v1.PixelRectangle{X: vals[0], Y: vals[1], Width: vals[2], Height: vals[3], FromRight: corner == 1 || corner == 3, FromBottom: corner >= 2}, nil
	}
	f.typed = func(f formScreen) string {
		nr, err := read(f)
		if err != nil {
			return ""
		}
		return rectProblem(nr, int(d.t.GetRows()), int(d.t.GetColumns()))
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		nr, err := read(f)
		if err != nil {
			return nil, err
		}
		if p := rectProblem(nr, int(d.t.GetRows()), int(d.t.GetColumns())); p != "" {
			return nil, fault.New(fault.Invalid, p)
		}
		if idx < 0 {
			if len(d.t.GetRectangles()) >= maxTemplateRects {
				return nil, fault.New(fault.Invalid, "a template holds at most 64 rectangles")
			}
			d.t.Rectangles = append(d.t.Rectangles, nr)
		} else {
			d.t.Rectangles[idx] = nr
		}
		return backThen(1, "rectangle kept in the draft; nothing is saved yet", nil), nil
	}
	return f
}

// newBandForm adds a band across the whole width, at the top or the bottom:
// where most burned-in text sits.
func newBandForm(c *ctx, d *templateDraft) formScreen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add a band",
		intro:   []string{"A band is a rectangle as wide as the image, so it needs only the edge and how many pixels high it is."},
		fields:  []formField{{label: "Edge", choices: []string{"top", "bottom"}}, filled("Pixels high", "1 to the image's rows", "")},
		verb:    "add",
		topic:   topicTemplates,
		refusal: true,
		cmdOf: func(f formScreen) string {
			return "nopacs deid template create " + clean(d.tenant) + " ... --rect 0,0," + strconv.Itoa(int(d.t.GetColumns())) + "," + orWords(f.valueOf("Pixels high"), "N")
		},
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		n, err := wholeIn(f.valueOf("Pixels high"), "the height", 1, maxTemplateSide)
		if err != nil {
			return nil, err
		}
		r := bandRect(int(d.t.GetColumns()), int(n), f.valueOf("Edge") == "bottom")
		r.Height = n
		if p := rectProblem(r, int(d.t.GetRows()), int(d.t.GetColumns())); p != "" {
			return nil, fault.New(fault.Invalid, p)
		}
		if len(d.t.GetRectangles()) >= maxTemplateRects {
			return nil, fault.New(fault.Invalid, "a template holds at most 64 rectangles")
		}
		d.t.Rectangles = append(d.t.Rectangles, r)
		return backThen(1, f.valueOf("Edge")+" band of "+strconv.Itoa(int(n))+" pixels added to the draft", nil), nil
	}
	return f
}

// newOutlineScreen draws the draft's rectangles on the frame as text, with
// each one's pixel box under it. It is a sketch: the preview's regions are
// what the engine fills, and the screen says so.
func newOutlineScreen(c *ctx, d *templateDraft) screen {
	return outlineDetail(c, d.t, "Outline of "+clean(d.t.GetManufacturer())+" "+clean(d.t.GetModel()))
}

// outlineDetail is the screen of a template's outline.
func outlineDetail(c *ctx, t *v1.PixelTemplate, heading string) screen {
	return detailScreen{base: base{c.newID()}, heading: heading, ref: t, topic: topicTemplates, crumbText: "outline",
		cmd: "nopacs deid template list TENANT     (the rectangles, as --rect takes them)",
		panels: func(c *ctx, ref any) []panelSpec {
			t, _ := ref.(*v1.PixelTemplate)
			rows, cols := int(t.GetRows()), int(t.GetColumns())
			lines := templateOutline(t.GetRectangles(), rows, cols)
			lines = append(lines, "")
			lines = append(lines, outlineBoxes(t.GetRectangles(), rows, cols)...)
			for _, l := range outlineLegend(rows, cols) {
				lines = append(lines, "", c.st.faint(l))
			}
			return []panelSpec{{title: "Outline", wide: true, lines: func(inner int) []string {
				out := make([]string, 0, len(lines))
				for _, l := range lines {
					out = append(out, trunc(l, inner))
				}
				return out
			}}}
		}}
}

// newTemplateFilePlan shows the templates a file holds before they are sent:
// how many, which devices and sizes, each rectangle's outline. They are all
// added or none, and one the tenant holds already refuses the whole file.
func newTemplateFilePlan(c *ctx, tenant string, m templateFileMsg) screen {
	idem := randid.Base32(10)
	plan := planView{heading: "What the file holds", counts: []planCount{{"Templates", int64(len(m.templates)), ""}},
		notes:        []string{"all are added or none: one the tenant already holds for the same device, size, station and SOP class refuses the whole file", "the server checks each template when it is sent; nothing was previewed on an image"},
		computedHere: true}
	plan.sample = [][]string{{"Manufacturer", "Model", "Size", "Rectangles"}}
	for i, t := range m.templates {
		if i >= 8 {
			plan.notes = append(plan.notes, "and "+strconv.Itoa(len(m.templates)-8)+" more")
			break
		}
		plan.sample = append(plan.sample, []string{t.GetManufacturer(), t.GetModel(), templateSizeText(t), strconv.Itoa(len(t.GetRectangles()))})
	}
	d := detailScreen{base: base{c.newID()}, heading: "Templates of " + clean(m.path), ref: m, topic: topicTemplates, crumbText: "plan",
		cmd: "nopacs deid template import " + clean(tenant) + " " + clean(m.path),
		panels: func(c *ctx, _ any) []panelSpec {
			return []panelSpec{{title: "Plan", wide: true, lines: func(inner int) []string { return planLines(c.st, plan, inner) }}}
		}}
	d.actions = []action{
		{key: "e", help: "choose another file", group: "File", do: func(c *ctx, _ screen, _ any) tea.Cmd { return back(false, "") }},
		{key: "s", help: "add them all", group: "File", do: func(c *ctx, self screen, _ any) tea.Cmd {
			cl, to := c.client, self.sid()
			return c.call(to, func(ctx context.Context) tea.Msg {
				n, err := createTemplates(ctx, cl, tenant, m.templates, idem)
				if err != nil {
					return failMsg{err}
				}
				return actionDoneMsg{note: itoa(int64(n)) + " pixel templates added to tenant " + tenant + "; undo: nopacs deid template delete " + tenant + " for each"}
			})
		}},
	}
	return templateFileScreen{detailScreen: d}
}

// templateFileScreen leaves the flow when the file's templates are added.
type templateFileScreen struct{ detailScreen }

// update turns an add's answer into the end of the flow.
func (s templateFileScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch m := msg.(type) {
	case actionDoneMsg:
		return s, backThen(2, m.note, nil)
	case failMsg:
		return s, say(refusalLine(m.err))
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}
