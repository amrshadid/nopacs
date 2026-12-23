// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// catalogLevel is a level of the catalog a target is picked at.
type catalogLevel int

// The levels of the catalog, from the top.
const (
	levelPatient catalogLevel = iota
	levelStudy
	levelSeries
	levelInstance
)

// levelWords name the levels as the screens say them.
var levelWords = []string{"patient", "study", "series", "instance"}

// catalogSpec makes a picker field a catalog picker: the target is picked by
// walking patient, study, series and instance, read from the tenant's
// catalog, down to deepest; enter picks the level the cursor is on, from
// shallowest down. The field's value is the path joined by "/", the form the
// commands take ("p1/s1/se1").
type catalogSpec struct {
	tenant              string
	shallowest, deepest catalogLevel
}

// catalogPickScreen is the catalog picker: one level's rows, narrowed as text
// is typed (the server asked for the typed prefix when the level has more
// than choiceMost), right to go down into the row, left to go up, enter to
// pick, esc to go back keeping the field's value.
type catalogPickScreen struct {
	base
	form   formScreen
	field  int
	spec   catalogSpec
	path   []string
	rows   []pickItem
	shown  []int
	cursor int
	filter field
	cut    bool
	gen    int
	// reading says the level's rows are on their way.
	reading bool
	msg     string
}

// catalogRowsMsg is one level's rows as read, with the read's generation.
type catalogRowsMsg struct {
	gen  int
	rows []pickItem
	cut  bool
}

// openCatalogPicker pushes the catalog picker for the focused field.
func (f formScreen) openCatalogPicker(c *ctx, spec catalogSpec) tea.Cmd {
	p := catalogPickScreen{base: base{id: c.newID()}, form: f, field: f.focus, spec: spec}
	p, cmd := p.read(c, "")
	return push(p, cmd)
}

// level is the level the rows are of.
func (p catalogPickScreen) level() catalogLevel { return catalogLevel(len(p.path)) }

// read asks for the rows of the current level, those starting with prefix
// when it is set, under a new generation.
func (p catalogPickScreen) read(c *ctx, prefix string) (catalogPickScreen, tea.Cmd) {
	p.gen++
	p.reading, p.msg = true, ""
	cl, gen, tenant, path, level := c.client, p.gen, p.spec.tenant, append([]string{}, p.path...), p.level()
	return p, c.call(p.id, func(ctx context.Context) tea.Msg {
		rows, cut, err := readCatalogLevel(ctx, cl, tenant, level, path, prefix)
		if err != nil {
			return failMsg{err}
		}
		return catalogRowsMsg{gen: gen, rows: rows, cut: cut}
	})
}

// readCatalogLevel reads up to choiceMost rows of a level under path, those
// whose label starts with prefix when it is set (the list methods take a
// label prefix, ordered by label).
func readCatalogLevel(ctx context.Context, cl *client.Client, tenant string, level catalogLevel, path []string, prefix string) ([]pickItem, bool, error) {
	var rows []pickItem
	order := v1.CatalogOrder_CATALOG_ORDER_NEWEST
	if prefix != "" {
		order = v1.CatalogOrder_CATALOG_ORDER_LABEL
	}
	cut, err := readList(ctx, func(ctx context.Context, token string) (int, string, error) {
		switch level {
		case levelPatient:
			res, err := client.Call(ctx, cl, "catalog patients", func(ctx context.Context) (*v1.ListPatientsResponse, error) {
				return cl.Catalog.ListPatients(ctx, &v1.ListPatientsRequest{Tenant: tenant, LabelPrefix: prefix, Order: order, PageSize: pageSize, PageToken: token})
			})
			for _, s := range res.GetPatients() {
				rows = append(rows, pickItem{word: s.GetLabel(), desc: heldText(s.GetCountsWithheld(), num(s.GetStudyCount())+" studies, "+output.Human(s.GetSizeBytes()))})
			}
			return len(res.GetPatients()), res.GetNextPageToken(), err
		case levelStudy:
			res, err := client.Call(ctx, cl, "catalog studies", func(ctx context.Context) (*v1.ListStudiesResponse, error) {
				return cl.Catalog.ListStudies(ctx, &v1.ListStudiesRequest{Tenant: tenant, PatientLabel: path[0], LabelPrefix: prefix, Order: order, PageSize: pageSize, PageToken: token})
			})
			for _, s := range res.GetStudies() {
				rows = append(rows, pickItem{word: s.GetLabel(), desc: output.Value(s.GetValuesWithheld(), s.GetStudyDate()) + ", " + heldText(s.GetCountsWithheld(), num(s.GetSeriesCount())+" series")})
			}
			return len(res.GetStudies()), res.GetNextPageToken(), err
		case levelSeries:
			res, err := client.Call(ctx, cl, "catalog series", func(ctx context.Context) (*v1.ListSeriesResponse, error) {
				return cl.Catalog.ListSeries(ctx, &v1.ListSeriesRequest{Tenant: tenant, PatientLabel: path[0], StudyLabel: path[1], LabelPrefix: prefix, PageSize: pageSize, PageToken: token})
			})
			for _, s := range res.GetSeries() {
				desc := output.Value(s.GetValuesWithheld(), s.GetModality())
				if d := output.Value(s.GetValuesWithheld(), s.GetSeriesDescription()); d != "" {
					desc += " " + d
				}
				rows = append(rows, pickItem{word: s.GetLabel(), desc: desc + ", " + heldText(s.GetCountsWithheld(), num(s.GetInstanceCount())+" instances")})
			}
			return len(res.GetSeries()), res.GetNextPageToken(), err
		}
		res, err := client.Call(ctx, cl, "series show", func(ctx context.Context) (*v1.GetSeriesMetadataResponse, error) {
			return cl.Metadata.GetSeriesMetadata(ctx, &v1.GetSeriesMetadataRequest{Tenant: tenant, PatientLabel: path[0], StudyLabel: path[1], SeriesLabel: path[2], PageSize: pageSize, PageToken: token})
		})
		for _, in := range res.GetInstances() {
			if prefix != "" && !strings.HasPrefix(in.GetInstanceId(), prefix) {
				continue
			}
			number, class := instanceFacts(in)
			rows = append(rows, pickItem{word: in.GetInstanceId(), desc: "number " + number + ", " + class})
		}
		return len(res.GetInstances()), res.GetNextPageToken(), err
	})
	return rows, cut, err
}

// title says where in the catalog the picker is.
func (p catalogPickScreen) title(*ctx) string {
	t := "Pick " + withArticle(levelWords[p.level()]) + " of " + clean(p.spec.tenant)
	for i, l := range p.path {
		t += " › " + levelWords[i] + " " + clean(l)
	}
	return t
}

// helpTopic is the form's help page.
func (p catalogPickScreen) helpTopic() topic { return p.form.topic }

// editing is true: what is typed narrows the rows.
func (catalogPickScreen) editing() bool { return true }

// keys lists the picker's keys.
func (p catalogPickScreen) keys() []keyHelp {
	ks := []keyHelp{{"type", "narrow"}, {"up/down", "move"}}
	if p.level() < p.spec.deepest {
		ks = append(ks, keyHelp{"right", "go down"})
	}
	if len(p.path) > 0 {
		ks = append(ks, keyHelp{"left", "go up"})
	}
	return append(ks, keyHelp{"enter", "pick"}, keyHelp{"esc", "keep the value"})
}

// target is the path of the row under the cursor.
func (p catalogPickScreen) target() (string, bool) {
	if p.cursor < 0 || p.cursor >= len(p.shown) {
		return "", false
	}
	return strings.Join(append(append([]string{}, p.path...), p.rows[p.shown[p.cursor]].word), "/"), true
}

// command is the form's command with the row under the cursor in it.
func (p catalogPickScreen) command(c *ctx) string {
	t, ok := p.target()
	if !ok {
		return p.form.command(c)
	}
	f := p.form
	f.fields = append([]formField{}, f.fields...)
	fld := &f.fields[p.field]
	fld.choices, fld.sel = append(append([]string{}, fld.choices...), t), len(fld.choices)
	return f.command(c)
}

// refilter recomputes the rows that match the filter.
func (p catalogPickScreen) refilter() catalogPickScreen {
	q := strings.ToLower(strings.TrimSpace(p.filter.value()))
	p.shown = p.shown[:0:0]
	for i, r := range p.rows {
		if q == "" || strings.Contains(strings.ToLower(r.word+" "+r.desc), q) {
			p.shown = append(p.shown, i)
		}
	}
	p.cursor = min(max(p.cursor, 0), max(len(p.shown)-1, 0))
	return p
}

// update applies a message.
func (p catalogPickScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case catalogRowsMsg:
		if msg.gen == p.gen {
			p.rows, p.cut, p.reading = msg.rows, msg.cut, false
			p = p.refilter()
		}
	case failMsg:
		p.reading, p.msg = false, refusalLine(msg.err)
	case canceledMsg:
		p.reading = false
	case tea.KeyPressMsg:
		return p.key(c, msg)
	}
	return p, nil
}

// key applies a key press.
func (p catalogPickScreen) key(c *ctx, k tea.KeyPressMsg) (screen, tea.Cmd) {
	switch k.String() {
	case "esc":
		return p, back(false, "")
	case "up":
		p.cursor = max(p.cursor-1, 0)
	case "down":
		p.cursor = min(p.cursor+1, max(len(p.shown)-1, 0))
	case "right":
		if p.level() >= p.spec.deepest || p.cursor >= len(p.shown) {
			return p, nil
		}
		p.path = append(append([]string{}, p.path...), p.rows[p.shown[p.cursor]].word)
		return p.moved(c)
	case "left":
		if len(p.path) == 0 {
			return p, nil
		}
		p.path = p.path[:len(p.path)-1]
		return p.moved(c)
	case "enter":
		t, ok := p.target()
		switch {
		case !ok:
			p.msg = "nothing to pick here"
		case p.level() < p.spec.shallowest:
			p.msg = "pick a " + levelWords[p.spec.shallowest] + " or below: right goes down"
		default:
			to, m := p.form.id, pickedMsg{field: p.field, word: t, typed: true}
			return p, func() tea.Msg {
				return backMsg{then: func() tea.Msg { return deliverMsg{to: to, msg: m} }}
			}
		}
	default:
		p.filter, _ = p.filter.update(k)
		p.cursor = 0
		if p.cut {
			// The level holds more rows than were read: the server answers
			// those that start with what is typed.
			p.rows = nil
			var cmd tea.Cmd
			p, cmd = p.read(c, strings.TrimSpace(p.filter.value()))
			return p.refilter(), cmd
		}
		return p.refilter(), nil
	}
	return p, nil
}

// moved reads the rows of the level just entered, the filter cleared.
func (p catalogPickScreen) moved(c *ctx) (screen, tea.Cmd) {
	p.filter, p.rows, p.shown, p.cursor, p.cut = field{}, nil, nil, 0, false
	return p.read(c, "")
}

// view draws the filter, the rows with the cursor's, and the count.
func (p catalogPickScreen) view(c *ctx) []string {
	lines := []string{trunc("Type to narrow; right goes down, left up; enter picks this "+levelWords[p.level()]+".", c.w), ""}
	ft, _ := p.filter.render(max(c.w-10, 2))
	lines = append(lines, c.st.bold("Narrow")+"  "+ft, "")
	if p.reading {
		return append(lines, c.st.faint("reading the "+levelWords[p.level()]+" list"))
	}
	room := max(c.bodyHeight()-pickerHead-2, 1)
	from := min(max(p.cursor-room/2, 0), max(len(p.shown)-room, 0))
	wordW := 0
	for _, i := range p.shown {
		wordW = max(wordW, width(clean(p.rows[i].word)))
	}
	wordW = min(wordW, max(c.w/2, 8))
	for r := from; r < min(from+room, len(p.shown)); r++ {
		it := p.rows[p.shown[r]]
		prefix := "  "
		if r == p.cursor {
			prefix = "> "
		}
		line := prefix + fit(clean(it.word), wordW)
		if rest := c.w - width(line) - 2; it.desc != "" && rest > 4 {
			line += "  " + c.st.faint(trunc(clean(it.desc), rest))
		}
		if r == p.cursor {
			line = c.st.bold(line)
		}
		lines = append(lines, line)
	}
	count := num(int64(len(p.shown))) + " of " + num(int64(len(p.rows))) + " shown"
	if p.cut {
		count = "first " + num(choiceMost) + "; type to narrow · " + count
	}
	lines = append(lines, "", c.st.faint(trunc(count, c.w)))
	if p.msg != "" {
		lines = append(lines, c.st.bad(trunc(clean(p.msg), c.w)))
	}
	return lines
}

// cursorAt puts the cursor in the filter.
func (p catalogPickScreen) cursorAt(c *ctx) (int, int, bool) {
	_, col := p.filter.render(max(c.w-10, 2))
	return width("Narrow") + 2 + col, 2, true
}
