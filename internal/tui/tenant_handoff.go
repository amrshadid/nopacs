// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"path/filepath"
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/bagcheck"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the screens about a tenant's data leaving or being checked
// against what left: the check of a downloaded bag, the taking back of a
// tenant whose export no import followed, and the page that says why the
// export itself is a command.

// lblBag is the label of the bag check form's one field.
const lblBag = "Bag"

// bagCheckedMsg is the answer of a bag checked: where its manifest was and
// what became of each file.
type bagCheckedMsg struct {
	tenant   string
	manifest string
	rows     []bagcheck.Row
}

// bagCommand is the command that checks the same bag.
func bagCommand(tenant, bag string) string {
	if bag != "" {
		bag = shellArg(bag)
	}
	return "nopacs dataset check " + orWords(shellArg(tenant), "TENANT") + " " + orWords(bag, "BAG")
}

// newBagCheck asks for the bag to check against the tenant. It reads only
// the bag's manifest, never the files, and changes nothing.
func newBagCheck(c *ctx, tenant string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Check a bag against " + clean(tenant),
		intro: []string{
			"A bag is a set of files a download wrote with the BagIt layout. This asks the tenant what became of each file's instance since: present (the same bytes are still served), changed (a replace made another revision), or missing (deleted, or never held).",
			"Only the bag's manifest-sha256.txt is read, a thousand files at a call. The files on disk are not read, and nothing is changed anywhere, so there is nothing to undo.",
		},
		fields:  []formField{{label: lblBag, hint: "the bag's folder, or its manifest-sha256.txt, such as ~/bags/study-1"}},
		verb:    "check",
		refusal: true,
		pop:     1,
		topic:   topicDownload,
	}
	f.cmdOf = func(f formScreen) string { return bagCommand(tenant, f.valueOf(lblBag)) }
	cl, getenv := c.client, c.getenv
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		bag := expandHome(getenv, f.valueOf(lblBag))
		if bag == "" {
			return nil, fault.New(fault.Invalid, "name the bag: its folder, or the manifest-sha256.txt in it")
		}
		abs, err := filepath.Abs(bag)
		if err != nil {
			return nil, fault.Wrap(fault.Invalid, err, "cannot use the path "+clean(bag))
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			path, entries, err := bagcheck.ReadManifest(abs)
			if err != nil {
				return failMsg{err}
			}
			rows, err := bagcheck.Check(entries, func(members []*v1.InstanceRef) ([]*v1.ResolvedInstance, error) {
				res, err := client.Call(ctx, cl, "dataset check", func(ctx context.Context) (*v1.ResolveInstancesResponse, error) {
					return cl.Corrections.ResolveInstances(ctx, &v1.ResolveInstancesRequest{Tenant: tenant, Members: members})
				})
				return res.GetInstances(), err
			})
			if err != nil {
				return failMsg{err}
			}
			return bagCheckedMsg{tenant: tenant, manifest: path, rows: rows}
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(bagCheckedMsg)
		if !ok {
			return f, nil, false
		}
		d := detailScreen{base: base{c.newID()}, heading: "Bag checked against " + clean(tenant), ref: m, panels: bagPanels,
			cmd: bagCommand(tenant, m.manifest), topic: topicDownload}
		return f, func() tea.Msg { return replaceMsg{s: d} }, true
	}
	return f
}

// maxBagRows bounds the files a result lists: the counts are of every file,
// and the command lists them all.
const maxBagRows = 20

// bagPanels say what the check found: the counts, and the files that are not
// as the manifest has them, as columns that start at the left.
func bagPanels(c *ctx, ref any) []panelSpec {
	m, _ := ref.(bagCheckedMsg)
	var present, changed, missing int
	rows := [][]string{{"STATE", "FILE", "DETAIL"}}
	for _, r := range m.rows {
		switch r.State {
		case bagcheck.Present:
			present++
		case bagcheck.Changed:
			changed++
		default:
			missing++
		}
		if r.State != bagcheck.Present || r.Detail != "" {
			rows = append(rows, []string{r.State, r.Path, r.Detail})
		}
	}
	verdict := "every file is served as the manifest has it"
	if changed+missing > 0 {
		verdict = strconv.Itoa(changed+missing) + " of " + strconv.Itoa(len(m.rows)) + " files are not as the manifest has them"
	}
	panels := []panelSpec{rowsPanel(c, "Result", []pair{
		{"Tenant", m.tenant},
		{"Manifest", m.manifest},
		{"Present", num(int64(present))},
		{"Changed", num(int64(changed))},
		{"Missing", num(int64(missing))},
		{"Verdict", verdict},
	})}
	if len(rows) > 1 {
		shown := rows
		more := ""
		if len(rows) > maxBagRows+1 {
			shown = rows[:maxBagRows+1]
			more = "and " + strconv.Itoa(len(rows)-1-maxBagRows) + " more: the command lists every file"
		}
		panels = append(panels, panelSpec{title: "Files that differ or moved", wide: true, lines: func(inner int) []string {
			out := sampleTable(c.st, shown, inner)
			if more != "" {
				out = append(out, c.st.faint(trunc(more, inner)))
			}
			return out
		}})
	}
	return panels
}

// newReclaimTenant asks for the tenant's name before it is taken back. A
// tenant that was handed off is read-only here; taking it back makes it ready
// again, which the server allows only while no other installation took it
// over, and only to the local operator.
func newReclaimTenant(c *ctx, name string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Take back tenant " + clean(name),
		intro: []string{
			"A tenant that was handed to another installation (nopacs tenant export) is read-only here: its reads are served, every change is refused. If no import followed, this makes tenant " + clean(name) + " ready again, and writing again.",
			"The server allows it only while the owner record on each of the tenant's storages still names this installation, so a tenant another installation has taken over is never taken back. Only the local operator may do it, on this machine's socket: a key is refused whatever its grants.",
			"To undo: hand the tenant off again with nopacs tenant export. The export that was made stays valid for an import until then.",
		},
		fields:   []formField{{label: lblTypeName, hint: name}},
		want:     name,
		confirms: true,
		verb:     "take back",
		pop:      1,
		refusal:  true,
		cmd:      "nopacs tenant reclaim " + clean(name),
		topic:    topicTenant,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "tenant reclaim", func(ctx context.Context) (*v1.ReclaimTenantResponse, error) {
				return cl.Tenants.ReclaimTenant(ctx, &v1.ReclaimTenantRequest{Name: name})
			})
			return answer(res, err, func(r *v1.ReclaimTenantResponse) tea.Msg {
				return actionDoneMsg{note: "tenant " + clean(r.GetTenant().GetName()) + " is ready again and takes changes"}
			})
		}), nil
	}
	return f
}

// newExportInfo is the page that says what handing a tenant off does and why
// it is run as a command: the export is two files that travel apart, and the
// transfer key is shown nowhere else and kept by nobody, so it is written by
// the command to a file of its own. The page runs nothing.
func newExportInfo(c *ctx, tenant string) screen {
	cmd := "nopacs tenant export " + orWords(shellArg(tenant), "NAME") + " --out FILE --key-out FILE"
	return detailScreen{base: base{c.newID()}, heading: "Hand off tenant " + clean(tenant), ref: tenant, cmd: cmd, topic: topicTenant,
		panels: func(c *ctx, ref any) []panelSpec {
			return []panelSpec{
				rowsPanel(c, "What it does", []pair{
					{"First", "the tenant becomes moved: read-only, its receivers refuse, writers finish"},
					{"Then", "its database, without the catalog, is streamed encrypted under a transfer key made for this export"},
					{"After", "another installation imports it with nopacs-server tenant import, on its own machine"},
				}),
				rowsPanel(c, "Why a command", []pair{
					{"Two files", "the export and the transfer key are written to files of their own, never over one that exists, and travel apart"},
					{"The key", "is answered once and kept by nobody: the command writes it before anything else is kept"},
				}),
				rowsPanel(c, "Run it", []pair{
					{"Command", cmd},
					{"Needs", "the admin role on the installation"},
					{"Undo", "nopacs tenant reclaim " + orWords(shellArg(tenant), "NAME") + " on the server's machine, while no import took it over"},
				}),
			}
		}}
}
