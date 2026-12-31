// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the screens of a tenant's study links: the list, one link with
// the key that revokes it, and the form that makes one for a study picked
// from the catalog, whose link is drawn once on a screen of its own.

// studyLinkRow is one row of the list of study links.
func studyLinkRow(c *ctx, l *v1.StudyLink) row {
	return row{cells: []string{l.GetId(), output.StudyLinkState(l.GetState()), output.Dash(l.GetStudy()), listDate(l.GetExpireTime(), c.loc, "-"),
		output.Maker(l.GetKeyId()), l.GetDescription()}, ref: l}
}

// newStudyLinkList makes the list of a tenant's study links, newest first,
// those that ended within the last day among them: a key sees the links it
// made, an admin all. a makes one and r revokes the one under the cursor,
// after asking.
func newStudyLinkList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicStudyLinks, "Study links of "+clean(tenant),
		[]column{{"ID", 8, 26}, {"STATUS", 6, 8}, {"STUDY", 8, 40}, {"ENDS", 8, 10}, {"MADE BY", 8, 22}, {"DESCRIPTION", 8, 50}},
		"no study link; a: make one, once study-link.enabled is true in the tenant's settings")
	if !studyLinksOffered(c) {
		l.empty = "no study link; a link belongs to the key that makes it, so connect with a key to make one (Home, Contexts)"
	}
	l.crumbText = "study links"
	l.cmd = "nopacs study link list " + clean(tenant) + " --ended"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return studyLinksPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		k, _ := r.ref.(*v1.StudyLink)
		s, cmd := newStudyLinkScreen(c, tenant, k)
		return push(s, cmd)
	}
	if studyLinksOffered(c) {
		l.actions = []action{
			{key: "a", help: "make a link", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newStudyLinkForm(c, tenant, ""), nil) }},
			{key: "r", help: "revoke", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				k, _ := ref.(*v1.StudyLink)
				return revokeStudyLinkAsk(c, tenant, k)
			}},
		}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// studyLinksOffered says whether the caller may make and revoke links at all:
// never the local operator, which holds no key a link could belong to.
func studyLinksOffered(c *ctx) bool { return !c.acc.local() }

// revokeStudyLinkAsk opens the form that revokes a link, or says it has ended
// already.
func revokeStudyLinkAsk(c *ctx, tenant string, l *v1.StudyLink) tea.Cmd {
	if l.GetState() != v1.StudyLinkState_STUDY_LINK_STATE_OPEN {
		return say("study link " + clean(l.GetId()) + " is " + output.StudyLinkState(l.GetState()) + " already")
	}
	return push(newRevokeStudyLink(c, tenant, l.GetId()), nil)
}

// studyLinksPage asks for one page of a tenant's links, newest first.
func studyLinksPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "study link list", func(ctx context.Context) (*v1.ListStudyLinksResponse, error) {
			return cl.StudyLinks.ListStudyLinks(ctx, &v1.ListStudyLinksRequest{Tenant: tenant, IncludeEnded: true, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListStudyLinksResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetLinks()))
			for _, l := range r.GetLinks() {
				rows = append(rows, studyLinkRow(c, l))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// newStudyLinkScreen shows one link and reads it again, so what a revoke made
// shows at once.
func newStudyLinkScreen(c *ctx, tenant string, l *v1.StudyLink) (screen, tea.Cmd) {
	id := l.GetId()
	d := detailScreen{base: base{c.newID()}, heading: "Study link " + clean(id), ref: l, topic: topicStudyLinks, crumbText: "study link " + clean(id), loading: true,
		cmd: "nopacs study link show " + clean(tenant) + " " + clean(id),
		panels: func(c *ctx, ref any) []panelSpec {
			l, _ := ref.(*v1.StudyLink)
			return studyLinkPanels(c, l)
		}}
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		cl := c.client
		return c.call(owner, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "study link show", func(ctx context.Context) (*v1.GetStudyLinkResponse, error) {
				return cl.StudyLinks.GetStudyLink(ctx, &v1.GetStudyLinkRequest{Tenant: tenant, Id: id})
			})
			return answer(res, err, func(r *v1.GetStudyLinkResponse) tea.Msg { return detailMsg{ref: r.GetLink()} })
		})
	}
	if studyLinksOffered(c) {
		d.actions = []action{{key: "r", help: "revoke", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			l, _ := ref.(*v1.StudyLink)
			return revokeStudyLinkAsk(c, tenant, l)
		}}}
	}
	return d, d.refetch(c, d.id, l)
}

// studyLinkPanels are the panels of a link: where it stands and what that
// means for its viewer, the study it opens, and its life.
func studyLinkPanels(c *ctx, l *v1.StudyLink) []panelSpec {
	standing := []pair{{"ID", l.GetId()}, {"Status", output.StudyLinkState(l.GetState())}, {"Means", output.StudyLinkStateNote(l)}}
	opens := []pair{{"Study", output.Dash(l.GetStudy())}, {"Study UID", output.Dash(l.GetStudyUid())}}
	if l.GetMasked() {
		opens = append(opens, pair{"Masked", "made by a masked key: shows only what that key may see"})
	}
	life := []pair{{"Made", whenText(c, l.GetCreateTime())}, {"Ends", whenText(c, l.GetExpireTime())}, {"By", keyWords(l.GetKeyId())}, {"For", l.GetDescription()}}
	if l.GetRevokeTime() != nil {
		life = append(life, pair{"Revoked", whenText(c, l.GetRevokeTime())})
	}
	return []panelSpec{rowsPanel(c, "Study link", standing), rowsPanel(c, "What it opens", opens), rowsPanel(c, "Its life", life)}
}

// The labels of the study link form's fields.
const (
	lblLinkStudy = "Study"
	lblLinkLife  = "Lifetime"
	lblLinkWhy   = "Description"
)

// newStudyLinkForm makes a link to one study. With target given (a study of
// the catalog) the link opens that; without it the first field picks one.
func newStudyLinkForm(c *ctx, tenant, target string) screen {
	f := formScreen{
		base: base{c.newID()}, heading: "Make a study link in " + clean(tenant), verb: "make", topic: topicStudyLinks, refusal: true,
		fields: []formField{
			catalogField(lblLinkStudy, "the one study the link opens; enter opens the catalog", catalogSpec{tenant: tenant, shallowest: levelStudy, deepest: levelStudy}, target),
			withKind(kindDuration, formField{label: lblLinkLife, hint: "such as 12h or 7d, up to the tenant's limit; empty for the tenant's default"}),
			{label: lblLinkWhy, hint: "what it is for, in words that name no patient"},
		},
		intro: []string{
			"A study link opens one study, read-only, in a DICOMweb viewer outside the archive, until it ends or is revoked. Whoever holds it reads the study without a key: hand it only to whom the study is meant for.",
			"The link is drawn once, on the next screen. It opens the study as the archive holds it, so a series that arrives later is seen too.",
			"None is made while the tenant's setting study-link.enabled is false, as it is until an admin of the tenant turns links on.",
		},
	}
	f.cmdOf = func(f formScreen) string {
		cmd := "nopacs study link create " + clean(tenant)
		if s := f.valueOf(lblLinkStudy); s != "" {
			cmd += " " + cmdWord(s)
		}
		if s := f.valueOf(lblLinkLife); s != "" {
			cmd += " --lifetime " + cmdWord(s)
		}
		if s := f.valueOf(lblLinkWhy); s != "" {
			cmd += " --description " + cmdWord(s)
		}
		return cmd
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		req := &v1.CreateStudyLinkRequest{Tenant: tenant, Study: f.valueOf(lblLinkStudy), Description: f.valueOf(lblLinkWhy)}
		if req.GetStudy() == "" {
			return nil, fault.New(fault.Invalid, "pick the study the link opens: enter opens the catalog")
		}
		if life := f.valueOf(lblLinkLife); life != "" {
			d, err := settings.ParseDuration(life)
			if err != nil {
				return nil, fault.New(fault.Invalid, "the lifetime: "+err.Error())
			}
			req.Lifetime = durationpb.New(d)
		}
		return makeStudyLink(c, f.id, req), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(studyLinkMadeMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		sc, cmd := newStudyLinkLink(c, m)
		return f, backThen(1, "study link "+clean(m.res.GetLink().GetId())+" made", push(sc, cmd)), true
	}
	return f
}

// studyLinkMadeMsg is the link made: its token is in it, and only here.
type studyLinkMadeMsg struct {
	tenant, base string
	res          *v1.CreateStudyLinkResponse
}

// makeStudyLink makes the link a form asked for.
func makeStudyLink(c *ctx, owner int, req *v1.CreateStudyLinkRequest) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "study link create", func(ctx context.Context) (*v1.CreateStudyLinkResponse, error) {
			return cl.StudyLinks.CreateStudyLink(ctx, req)
		})
		return answer(res, err, func(r *v1.CreateStudyLinkResponse) tea.Msg {
			return studyLinkMadeMsg{tenant: req.GetTenant(), base: cl.Base(), res: r}
		})
	})
}

// studyLinkLinkScreen shows a link just made, which is copied to the
// clipboard when the screen opens. The link is a credential: it is drawn here
// and in no other view, and never written into the command shown beside a
// screen, a note or a log.
type studyLinkLinkScreen struct {
	detailScreen
}

// newStudyLinkLink makes the screen of a link just made.
func newStudyLinkLink(c *ctx, m studyLinkMadeMsg) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Study link " + clean(m.res.GetLink().GetId()), ref: &m, topic: topicStudyLinks, crumbText: "link"}
	d.cmd = "nopacs study link show " + clean(m.tenant) + " " + clean(m.res.GetLink().GetId())
	d.body = studyLinkBody
	return studyLinkLinkScreen{detailScreen: d}, tea.SetClipboard(m.base + m.res.GetLinkPath())
}

// update lets the detail screen take every key: nothing here changes the link.
func (s studyLinkLinkScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// studyLinkBody draws the link: the study it opens and when it ends, what
// holding it means, then both ways a viewer uses it, each whole and broken
// over lines with no margin so a person can select it.
func studyLinkBody(c *ctx, ref any) []string {
	m, _ := ref.(*studyLinkMadeMsg)
	if m == nil {
		return nil
	}
	l := m.res.GetLink()
	lines := hangLines("Opens    ", clean(l.GetStudy())+", "+clean(l.GetStudyUid()), c.w)
	lines = append(lines, hangLines("Ends     ", whenText(c, l.GetExpireTime()), c.w)...)
	for _, warn := range fold("This is the only time the link is shown. It will not be shown again.", c.w) {
		lines = append(lines, c.st.bad(warn))
	}
	lines = append(lines, hangLines("Copied   ", "the link, to the terminal's clipboard where it allows it (OSC 52); otherwise copy it from below", c.w)...)
	lines = append(lines, hangLines("Holding  ", "whoever holds it reads the study without a key until it ends or is revoked: hand it only to whom the study is meant for", c.w)...)
	for _, part := range []pair{{"the link: the viewer's DICOMweb root, with no header", m.base + m.res.GetLinkPath()},
		{"or the tenant's DICOMweb root, with the token below as Authorization: Bearer", m.base + m.res.GetTenantPath()}, {"the token", m.res.GetToken()}} {
		lines = append(lines, "", c.st.bold(trunc(part.label, c.w)))
		for text := clean(part.value); text != ""; {
			head := cutAt(text, c.w)
			lines = append(lines, head)
			text = text[len(head):]
		}
	}
	return lines
}

// newRevokeStudyLink asks for the link's id to be typed: its viewer is
// refused at once and an answer under way is cut.
func newRevokeStudyLink(c *ctx, tenant, id string) screen {
	f := formScreen{
		base:     base{c.newID()},
		heading:  "Revoke study link " + clean(id),
		intro:    []string{"The viewer that holds the link is refused at its next request, and an answer under way is cut within seconds. What it has fetched stays with it. It cannot be undone: make a new link for whoever should go on."},
		fields:   []formField{{label: "Type the id", hint: id}},
		want:     id,
		confirms: true,
		verb:     "revoke",
		pop:      1,
		topic:    topicStudyLinks,
		cmd:      "nopacs study link revoke " + clean(tenant) + " " + clean(id) + " --yes",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		cl := c.client
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "study link revoke", func(ctx context.Context) (*v1.RevokeStudyLinkResponse, error) {
				return cl.StudyLinks.RevokeStudyLink(ctx, &v1.RevokeStudyLinkRequest{Tenant: tenant, Id: id})
			})
			if err != nil {
				return failMsg{err}
			}
			return actionDoneMsg{note: "study link " + res.GetLink().GetId() + " revoked: its viewer reads the study no more"}
		}), nil
	}
	return f
}
