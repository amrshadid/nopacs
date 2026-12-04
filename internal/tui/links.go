// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file makes download links (DataService.MakeLinks): URLs that fetch an
// instance without a key for a few minutes, checked at each fetch as the key
// that made them. A link is a credential, so it is drawn on its own screen
// and copied to the clipboard, and never written into the command shown
// beside a screen, into a note or into a log.

// maxLinkPages bounds how many pages of a series' links one press reads: a
// series of tens of thousands of instances is the command line's to list.
const maxLinkPages = 10

// linkSet is the links made, with when the earliest ends.
type linkSet struct {
	links  []*v1.DownloadLink
	base   string
	ends   *timestamppb.Timestamp
	capped bool
}

// linksMsg is the answer of the calls that made links.
type linksMsg struct{ set linkSet }

// linkAction is the L key of a series' or an instance's row: links for the
// row's instance, or for each instance of its series. It is left out on the
// server's local socket, whose operator holds no key a link could be checked
// as, and withheld for a masked key on a series archived as received, which the
// server refuses it.
func linkAction(tenant string, ref func(any) (series *v1.Series, instance string)) []action {
	return []action{{key: "L", help: "copy link", group: "Data out", needsRow: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
		s, instance := ref(r)
		if s == nil {
			return nil
		}
		if c.acc.maskedKey() && s.GetValuesWithheld() {
			return say("no link: a masked key makes none for a series archived as received")
		}
		sc, cmd := newLinks(c, tenant, s, instance)
		return push(sc, cmd)
	}}}
}

// linksOffered says whether the caller may make links at all: never the
// local operator, which the server refuses.
func linksOffered(c *ctx) bool { return !c.acc.local() }

// makeLinks reads the links of one instance, or of each instance of a series a
// page at a time, the earliest end kept as the end of all.
func makeLinks(c *ctx, owner int, tenant string, s *v1.Series, instance string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		req := &v1.MakeLinksRequest{Tenant: tenant, PatientLabel: s.GetPatientLabel(), StudyLabel: s.GetStudyLabel(), SeriesLabel: s.GetLabel(),
			InstanceId: instance, PageSize: 1000}
		set := linkSet{base: cl.Base()}
		for page := 0; ; page++ {
			res, err := client.Call(ctx, cl, "link", func(ctx context.Context) (*v1.MakeLinksResponse, error) {
				return cl.Data.MakeLinks(ctx, req)
			})
			if err != nil {
				return failMsg{err}
			}
			// Each page is made when it is asked for, so the first ends first.
			if e := res.GetExpireTime(); set.ends == nil || e.AsTime().Before(set.ends.AsTime()) {
				set.ends = e
			}
			set.links = append(set.links, res.GetLinks()...)
			next := res.GetNextPageToken()
			switch {
			case next == "":
				return linksMsg{set: set}
			case next == req.GetPageToken():
				return failMsg{fault.New(fault.Internal, "the server answered the same page token twice")}
			case page+1 >= maxLinkPages:
				set.capped = true
				return linksMsg{set: set}
			}
			req.PageToken = next
		}
	})
}

// linksScreen shows the links made; the first is copied to the clipboard
// when it comes.
type linksScreen struct {
	detailScreen
	set *linkSet
}

// newLinks makes the screen of a row's links and asks for them.
func newLinks(c *ctx, tenant string, s *v1.Series, instance string) (screen, tea.Cmd) {
	path := clean(s.GetPatientLabel()) + "/" + clean(s.GetStudyLabel()) + "/" + clean(s.GetLabel())
	heading, cmd := "Links of "+path, "nopacs series link "+clean(tenant)+" "+path
	if instance != "" {
		heading = "Link of instance " + clean(instance)
		cmd += " --instance " + clean(instance)
	}
	d := detailScreen{base: base{c.newID()}, heading: heading, ref: (*linkSet)(nil), topic: topicLinks, loading: true}
	d.crumbText = "links"
	d.cmd = cmd
	d.body = linksBody
	return linksScreen{detailScreen: d}, makeLinks(c, d.id, tenant, s, instance)
}

// update keeps the links when they come and copies the first to the
// clipboard by OSC 52: a terminal that does not take it leaves the clipboard
// as it was, and the screen still shows every link to copy by hand.
func (s linksScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	if m, ok := msg.(linksMsg); ok {
		set := m.set
		s.set, s.ref, s.loading = &set, &set, false
		if len(set.links) == 0 {
			return s, nil
		}
		return s, tea.SetClipboard(set.base + set.links[0].GetUrl())
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// linksBody draws the links: when they end, what holding one means, then each
// instance with its size and SHA-256 and its URL whole, broken over lines
// with no margin so a person can select it.
func linksBody(c *ctx, ref any) []string {
	set, _ := ref.(*linkSet)
	if set == nil {
		return []string{c.st.faint("making the links")}
	}
	if len(set.links) == 0 {
		return wrap("The server made no link.", c.w)
	}
	lines := hangLines("Ends     ", whenText(c, set.ends), c.w)
	lines = append(lines, hangLines("Copied   ", "the first link, to the terminal's clipboard where it allows it (OSC 52); otherwise copy it from below", c.w)...)
	lines = append(lines, hangLines("Holding  ", "a link fetches its file until it ends, without a key: hand it only to whom the fetch is meant for", c.w)...)
	if set.capped {
		lines = append(lines, hangLines("Shown    ", "the first "+num(int64(len(set.links)))+" links; nopacs series link lists every one", c.w)...)
	}
	for _, l := range set.links {
		lines = append(lines, "", c.st.bold(trunc("instance "+clean(l.GetInstanceId())+", "+output.Human(l.GetLength())+", sha256 "+clean(l.GetSha256()), c.w)))
		url := clean(set.base + l.GetUrl())
		for url != "" {
			head := cutAt(url, c.w)
			lines = append(lines, head)
			url = url[len(head):]
		}
	}
	return lines
}
