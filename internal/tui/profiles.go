// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// newProfileList makes the list of a tenant's de-identification profiles.
func newProfileList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicProfiles, "Profiles of "+clean(tenant), []column{{"NAME", 8, 40}, {"LATEST", 6, 8}, {"CREATED", 8, 19}},
		"no profile yet; an admin presses a to make one from a document file")
	l.crumbText = "profiles"
	l.cmd = "nopacs profile list " + clean(tenant) + "   (try one: nopacs profile try " + clean(tenant) + " --profile NAME FILE)"
	l.openWhat = "open its versions"
	l.paneRows, l.pane = 8, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		p, _ := sel.ref.(*v1.ProfileSummary)
		return paneCard(c, l.paneRoom(c), p.GetName(), []pair{
			{"Latest", "version " + strconv.Itoa(int(p.GetLatestVersion())) + "; a receiver uses the version it names"},
			{"Open", "enter lists its versions, where each is in force, and what each does in plain words"},
			{"Try it", "t runs the latest version on a sample: what it would change, and whether the file would be archived or held; nothing is stored"},
			{"Change", "e edits its rules into a new version, tab then edit document opens it in your editor"},
		})
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return profilesPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		p, _ := r.ref.(*v1.ProfileSummary)
		return push(newProfileVersions(c, tenant, p.GetName()))
	}
	l.actions = profileActions(c, tenant)
	nl, cmd := l.start(c)
	return nl, cmd
}
