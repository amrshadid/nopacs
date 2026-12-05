// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file builds the screens of a tenant's pixel templates: the list with
// where templates are in force, one template with its outline and the held
// files of its device, and the removal.

// templateView is what a template's screen shows: the template, where
// templates are in force, and the held files of its device waiting.
type templateView struct {
	t    *v1.PixelTemplate
	used []*v1.PixelTemplateUse
	held int
	more bool
}

// usedLines say where templates are in force: each profile version that fills
// by template and the receivers whose files it decides.
func usedLines(used []*v1.PixelTemplateUse) []string {
	var out []string
	for _, u := range used {
		out = append(out, u.GetProfile().GetName()+"@"+strconv.Itoa(int(u.GetProfile().GetVersion()))+" for "+orWords(strings.Join(u.GetReceivers(), ", "), "no receiver"))
	}
	return out
}

// newTemplateList makes the list of a tenant's pixel templates: the rectangles
// a pixel rule fills for each device, station and image size. An admin adds a
// template through the guided flow, changes the rectangles of one, and
// removes one, each after its preview.
func newTemplateList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicTemplates, "Pixel templates of "+clean(tenant), []column{{"MANUFACTURER", 12, 30}, {"MODEL", 5, 30}, {"STATION", 7, 20}, {"SIZE", 4, 11}, {"SOP CLASS", 9, 30}, {"RECTANGLES", 10, 60}},
		"no pixel template yet; a: add one from a sample")
	l.crumbText = "pixel templates"
	l.cmd = "nopacs deid template list " + clean(tenant)
	l.paneRows = 4
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return templatesPage(c, l.id, l.gen, token, tenant) }
	l.onMsg = func(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
		m, ok := msg.(templatePageMsg)
		if !ok {
			return l, nil, false
		}
		if m.first {
			lines := usedLines(m.used)
			l.pane = func(c *ctx, l listScreen, _ *row) []string {
				if len(lines) == 0 {
					return []string{c.st.faint("no profile a receiver runs fills by template, so no template is in force yet")}
				}
				return paneCard(c, l.paneRoom(c), "in force", []pair{{"Through", strings.Join(lines, "; ")}})
			}
		}
		next, cmd := l.page(c, m.page)
		nl, _ := next.(listScreen)
		return nl, cmd, true
	}
	l.pane = func(c *ctx, _ listScreen, _ *row) []string { return nil }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		t, _ := r.ref.(*v1.PixelTemplate)
		return openTemplateCmd(c, tenant, t)
	}
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		l.actions = []action{
			{key: "a", help: "add from a sample", do: func(c *ctx, _ screen, _ any) tea.Cmd { return newAddTemplateFlow(c, tenant, "") }},
			{key: "e", help: "change the rectangles", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				t, _ := ref.(*v1.PixelTemplate)
				return newChangeTemplateFlow(c, tenant, t)
			}},
			{key: "d", help: "remove", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				t, _ := ref.(*v1.PixelTemplate)
				return newRemoveTemplateFlow(c, tenant, t, 1)
			}},
		}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// openTemplateCmd opens the screen of a template, read again as it is now.
func openTemplateCmd(c *ctx, tenant string, t *v1.PixelTemplate) tea.Cmd {
	s, cmd := newTemplateDetail(c, tenant, t)
	return push(s, cmd)
}

// newTemplateDetail makes the screen of one template: its device, size and
// rectangles, the outline, where it is in force and the held files of its
// device waiting for one. Its keys change it, remove it, preview it on a
// sample, draw it, and preview releasing the held files.
func newTemplateDetail(c *ctx, tenant string, t *v1.PixelTemplate) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Pixel template of " + clean(t.GetModel()), ref: templateView{t: t}, topic: topicTemplates, loading: true,
		crumbText: t.GetModel(), cmd: "nopacs deid template list " + clean(tenant)}
	d.panels = func(c *ctx, ref any) []panelSpec {
		v, _ := ref.(templateView)
		return templatePanels(c, v)
	}
	cl, masked := c.client, c.acc.maskedKey()
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		return c.call(owner, func(ctx context.Context) tea.Msg {
			all, used, err := listTemplates(ctx, cl, tenant)
			if err != nil {
				return failMsg{err}
			}
			for _, cur := range all {
				if sameTemplate(cur, t) {
					v := templateView{t: cur, used: used}
					if !masked {
						ids, more, _ := heldOfDevice(ctx, cl, tenant, cur)
						v.held, v.more = len(ids), more
					}
					return detailMsg{ref: v}
				}
			}
			return failMsg{notFoundTemplate()}
		})
	}
	cur := func(ref any) *v1.PixelTemplate { v, _ := ref.(templateView); return v.t }
	d.actions = allowed(c, tenant, []action{
		{key: "p", help: "preview on samples", group: "Look", need: v1.Role_ROLE_OPERATOR, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			return newPreviewFlow(c, &templateDraft{tenant: tenant, t: cur(ref), orig: cur(ref), readOnly: true, depth: 2})
		}},
		{key: "o", help: "outline", group: "Look", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			return push(outlineDetail(c, cur(ref), "Outline of "+clean(cur(ref).GetModel())), nil)
		}},
		{key: "h", help: "held files of this device", group: "Look", need: v1.Role_ROLE_OPERATOR, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			return push(newDecideFiltered(c, tenant, deviceFilter(tenant, cur(ref)), "the held files of this device"), nil)
		}},
		{key: "e", help: "change the rectangles", group: "Change", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			return newChangeTemplateFlow(c, tenant, cur(ref))
		}},
		{key: "d", help: "remove", group: "Change", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			return newRemoveTemplateFlow(c, tenant, cur(ref), 2)
		}},
	})
	return d, d.refetch(c, d.id, nil)
}

// templatePanels are the panels of a pixel template: the device and image it
// matches, the rectangles it blanks, the outline, where it is in force and
// the held files of its device.
func templatePanels(c *ctx, v templateView) []panelSpec {
	t := v.t
	var rects []string
	for _, r := range t.GetRectangles() {
		rects = append(rects, rectsText([]*v1.PixelRectangle{r}))
	}
	rows, cols := int(t.GetRows()), int(t.GetColumns())
	held := "none waiting"
	if v.held > 0 {
		more := ""
		if v.more {
			more = " or more"
		}
		held = strconv.Itoa(v.held) + more + " held for want of a template; tab, then held files of this device, previews releasing them"
	}
	inForce := "no profile a receiver runs fills by template"
	if lines := usedLines(v.used); len(lines) > 0 {
		inForce = strings.Join(lines, "; ")
	}
	outline := templateOutline(t.GetRectangles(), rows, cols)
	return []panelSpec{
		rowsPanel(c, "Device", []pair{{"Manufacturer", t.GetManufacturer()}, {"Model", t.GetModel()}, {"Station", orWords(t.GetStation(), "any")}, {"SOP class", orWords(t.GetSopClass(), "any")}}),
		rowsPanel(c, "Image", []pair{{"Size", itoa(int64(cols)) + " columns by " + itoa(int64(rows)) + " rows"}, {"In force", inForce}, {"Held files", held}}),
		rowsPanel(c, "Blanks", nil, listRows(c, strconv.Itoa(len(rects))+" rectangle(s): x, y, width, height", rects, "none")),
		{title: "Outline", wide: true, lines: func(inner int) []string {
			out := make([]string, 0, len(outline)+2)
			for _, l := range outline {
				out = append(out, trunc(l, inner))
			}
			for _, l := range outlineLegend(rows, cols) {
				out = append(out, c.st.faint(trunc(l, inner)))
			}
			return out
		}},
	}
}

// newRemoveTemplateFlow reads where templates are in force, then asks for the
// template's model to be typed, saying first what the removal does.
func newRemoveTemplateFlow(c *ctx, tenant string, t *v1.PixelTemplate, pop int) tea.Cmd {
	return readThen(c, "Delete the template of "+clean(t.GetManufacturer())+" "+clean(t.GetModel()), "nopacs deid template delete "+clean(tenant), topicTemplates,
		func(ctx context.Context, cl *client.Client) (any, error) {
			_, used, err := listTemplates(ctx, cl, tenant)
			return used, err
		}, func(c *ctx, v any) (screen, tea.Cmd) {
			used, _ := v.([]*v1.PixelTemplateUse)
			return newRemoveTemplate(c, tenant, t, used, pop), nil
		})
}

// newRemoveTemplate asks for the template's model to be typed. Images that
// matched it and are at risk of burned-in text are held from the next file on,
// so the change is said before it is made, with where it is in force. The
// contract carries no reason for a removal; the server's audit entry records
// who removed what.
func newRemoveTemplate(c *ctx, tenant string, t *v1.PixelTemplate, used []*v1.PixelTemplateUse, pop int) screen {
	intro := []string{
		"Images of this device and size that are at risk of burned-in text are held in quarantine, with the cause " + causeNoTemplate + ", from the next file on.",
		"The removal is recorded in the audit log with the key that made it.",
	}
	if lines := usedLines(used); len(lines) > 0 {
		intro = append(intro, "Templates are in force through: "+strings.Join(lines, "; ")+".")
	}
	f := formScreen{
		base:     base{c.newID()},
		heading:  "Delete the template of " + clean(t.GetManufacturer()) + " " + clean(t.GetModel()),
		intro:    intro,
		fields:   []formField{{label: "Type the model", hint: t.GetModel()}},
		want:     t.GetModel(),
		confirms: true,
		verb:     "remove",
		pop:      pop,
		topic:    topicTemplates,
		refusal:  true,
		cmd: "nopacs deid template delete " + clean(tenant) + " --manufacturer " + argText(t.GetManufacturer()) + " --model " + argText(t.GetModel()) +
			" --rows " + strconv.Itoa(int(t.GetRows())) + " --columns " + strconv.Itoa(int(t.GetColumns())),
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return removeTemplate(c, f.id, tenant, t), nil }
	return f
}

// notFoundTemplate is the answer for a template that was removed since its
// screen opened.
func notFoundTemplate() error {
	return fault.New(fault.NotFound, "the tenant has no such pixel template any more")
}
