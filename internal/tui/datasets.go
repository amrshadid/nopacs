// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"fmt"
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/randid"
)

// This file is the screens of a tenant's dataset snapshots: the list, one
// snapshot, its instances with what became of each, the form that makes one
// from a search, the form that exports one as a download package, and the
// delete.

// datasetRow is one row of the list of snapshots.
func datasetRow(c *ctx, d *v1.Dataset) row {
	size, about := output.Human(d.GetBytes()), d.GetDescription()
	if d.GetWithheld() {
		size, about = "withheld", "withheld"
	}
	return row{cells: []string{d.GetId(), listDate(d.GetCreateTime(), c.loc, "-"), output.DatasetMembers(d), size, output.Maker(d.GetKeyId()), about}, ref: d}
}

// newDatasetList makes the list of a tenant's snapshots, newest first. a makes
// one, for an operator.
func newDatasetList(c *ctx, tenant string) (screen, tea.Cmd) {
	none := "no dataset snapshot"
	if c.acc.onTenant(tenant, v1.Role_ROLE_OPERATOR) {
		none += "; a: make one of what a search finds"
	}
	l := newList(c, topicDatasets, "Dataset snapshots of "+clean(tenant),
		[]column{{"ID", 8, 26}, {"MADE", 8, 10}, {"INSTANCES", 8, 10}, {"SIZE", 6, 10}, {"MADE BY", 8, 22}, {"DESCRIPTION", 8, 50}},
		none)
	l.crumbText = "dataset snapshots"
	l.cmd = "nopacs dataset snapshot list " + clean(tenant)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return datasetsPage(c, l.id, l.gen, token, tenant) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		d, _ := r.ref.(*v1.Dataset)
		s, cmd := newDatasetScreen(c, tenant, d)
		return push(s, cmd)
	}
	l.actions = allowed(c, tenant, []action{{key: "a", help: "make a snapshot", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, _ any) tea.Cmd {
		return push(newDatasetForm(c, tenant), nil)
	}}})
	nl, cmd := l.start(c)
	return nl, cmd
}

// datasetsPage asks for one page of a tenant's snapshots, newest first.
func datasetsPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "dataset snapshot list", func(ctx context.Context) (*v1.ListDatasetsResponse, error) {
			return cl.Datasets.ListDatasets(ctx, &v1.ListDatasetsRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListDatasetsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetDatasets()))
			for _, d := range r.GetDatasets() {
				rows = append(rows, datasetRow(c, d))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// newDatasetScreen shows one snapshot and reads it again: a masked key is
// told its totals only once it may read all of it.
func newDatasetScreen(c *ctx, tenant string, ds *v1.Dataset) (screen, tea.Cmd) {
	id := ds.GetId()
	d := detailScreen{base: base{c.newID()}, heading: "Dataset snapshot " + clean(id), ref: ds, topic: topicDatasets, crumbText: "snapshot " + clean(id), loading: true,
		cmd: "nopacs dataset snapshot show " + clean(tenant) + " " + clean(id),
		panels: func(c *ctx, ref any) []panelSpec {
			ds, _ := ref.(*v1.Dataset)
			return datasetPanels(c, ds)
		}}
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		cl := c.client
		return c.call(owner, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "dataset snapshot show", func(ctx context.Context) (*v1.GetDatasetResponse, error) {
				return cl.Datasets.GetDataset(ctx, &v1.GetDatasetRequest{Tenant: tenant, Id: id})
			})
			return answer(res, err, func(r *v1.GetDatasetResponse) tea.Msg { return detailMsg{ref: r.GetDataset()} })
		})
	}
	acts := []action{{key: "i", help: "instances, and what became of each", group: "Look", do: func(c *ctx, _ screen, _ any) tea.Cmd {
		s, cmd := newDatasetMembers(c, tenant, id)
		return push(s, cmd)
	}}}
	if packagesOffered(c) {
		acts = append(acts, action{key: "e", help: "export the files", group: "Take out", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newDatasetExport(c, tenant, id), nil)
		}})
	}
	acts = append(acts, action{key: "d", help: "delete the list", group: "Remove", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, _ any) tea.Cmd {
		return push(newDeleteDataset(c, tenant, id), nil)
	}})
	d.actions = allowed(c, tenant, acts)
	return d, d.refetch(c, d.id, ds)
}

// datasetPanels are the panels of a snapshot: what it holds and the digest
// that stands for all of it, and its making.
func datasetPanels(c *ctx, d *v1.Dataset) []panelSpec {
	made := []pair{{"Made", whenText(c, d.GetCreateTime())}, {"By", keyWords(d.GetKeyId())}}
	if d.GetWithheld() {
		return []panelSpec{rowsPanel(c, "Snapshot", []pair{{"ID", d.GetId()}, {"Withheld", "its totals, digest and description: this masked key may not read every instance of it"}}), rowsPanel(c, "Its making", made)}
	}
	digest := rowsPanel(c, "Snapshot", []pair{{"ID", d.GetId()}, {"Instances", strconv.FormatInt(d.GetMembers(), 10) + " (" + output.Human(d.GetBytes()) + ")"},
		{"Digest", d.GetDigest()}, {"Means", "the SHA-256 of the list of instances: whoever keeps the list checks it with sha256sum"},
		{"Files", "none is copied or kept: a delete or a purge takes them all the same; export to keep them"}})
	digest.wide = true
	made = append(made, pair{"For", d.GetDescription()})
	if d.GetMasked() {
		made = append(made, pair{"Masked", "made by a masked key: only the instances that key could read"})
	}
	return []panelSpec{digest, rowsPanel(c, "Its making", made)}
}

// newDatasetMembers lists a snapshot's instances with what became of each.
func newDatasetMembers(c *ctx, tenant, id string) (screen, tea.Cmd) {
	l := newList(c, topicDatasets, "Instances of snapshot "+clean(id),
		[]column{{"INSTANCE", 10, 64}, {"STATE", 8, 10}, {"REVISION", 8, 8}, {"SIZE", 6, 10}, {"NOW", 8, 50}}, "no instance this key may read")
	l.crumbText = "instances"
	l.cmd = "nopacs dataset snapshot resolve " + clean(tenant) + " " + clean(id)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		cl, gen := c.client, l.gen
		return c.call(l.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "dataset snapshot resolve", func(ctx context.Context) (*v1.ResolveDatasetResponse, error) {
				return cl.Datasets.ResolveDataset(ctx, &v1.ResolveDatasetRequest{Tenant: tenant, Id: id, PageSize: pageSize, PageToken: token})
			})
			return answer(res, err, func(r *v1.ResolveDatasetResponse) tea.Msg {
				rows := make([]row, 0, len(r.GetMembers()))
				for _, m := range r.GetMembers() {
					rows = append(rows, datasetMemberRow(m))
				}
				return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
			})
		})
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// datasetMemberRow is one instance of a snapshot: what it was, and what the
// archive serves now.
func datasetMemberRow(m *v1.ResolvedDatasetMember) row {
	size := "-"
	if m.GetMember().GetSha256() != "" {
		size = output.Human(m.GetMember().GetSize())
	}
	now := m.GetDetail()
	switch {
	case m.GetCurrentRevision() > 0:
		now = fmt.Sprintf("revision %d is served", m.GetCurrentRevision())
	case now == "":
		now = output.DatasetMemberStateNote(m.GetState())
	}
	return row{cells: []string{m.GetMember().GetSopInstanceUid(), output.DatasetMemberState(m.GetState()), strconv.Itoa(int(m.GetMember().GetRevision())), size, now}, ref: m}
}

// The labels of the snapshot forms' fields.
const (
	lblDatasetLevel  = "Level"
	lblDatasetSearch = "Condition"
	lblDatasetWhy    = "Description"
)

// newDatasetForm makes a snapshot of what a search finds. A list of UIDs is
// the command line's, which reads it from a file.
func newDatasetForm(c *ctx, tenant string) screen {
	f := formScreen{
		base: base{c.newID()}, heading: "Make a dataset snapshot in " + clean(tenant), verb: "make", topic: topicDatasets, refusal: true,
		fields: []formField{
			{label: lblDatasetLevel, choices: searchLevelWords, hint: "what the condition finds; each is taken with all its instances"},
			{label: lblDatasetSearch, hint: "as in search, such as Modality == \"MR\""},
			{label: lblDatasetWhy, hint: "what it is for, in words that name no patient"},
		},
		intro: []string{
			"A snapshot writes down which instances the condition finds now, with the checksum of each. The list never changes, so later you can say exactly which images a model was trained on or a study used.",
			"It copies no file and keeps none from being deleted. To keep the files too, export the snapshot from its screen.",
			"To name the instances by their UIDs, use the command: nopacs dataset snapshot create TENANT --uids-file FILE.",
		},
	}
	f.cmdOf = func(f formScreen) string {
		cmd := "nopacs dataset snapshot create " + clean(tenant) + " --search "
		if s := f.valueOf(lblDatasetSearch); s != "" {
			cmd += cmdWord(s)
		} else {
			cmd += "CONDITION"
		}
		if s := f.valueOf(lblDatasetLevel); s != searchLevelWords[0] {
			cmd += " --level " + s
		}
		if s := f.valueOf(lblDatasetWhy); s != "" {
			cmd += " --description " + cmdWord(s)
		}
		return cmd
	}
	attempt := &struct{ request, key string }{}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		req := &v1.CreateDatasetRequest{Tenant: tenant, Search: f.valueOf(lblDatasetSearch), Level: searchLevelOf(f.valueOf(lblDatasetLevel)), Description: f.valueOf(lblDatasetWhy)}
		if req.GetSearch() == "" {
			return nil, fault.New(fault.Invalid, "give the condition that finds what the snapshot holds")
		}
		// A form sent again after a lost answer sends the key it sent, so the
		// server answers the snapshot the first made; the form edited between
		// is another request and takes a key of its own.
		if sent := req.GetTenant() + "\x00" + req.GetSearch() + "\x00" + req.GetLevel().String() + "\x00" + req.GetDescription(); sent != attempt.request {
			attempt.request, attempt.key = sent, randid.Base32(10)
		}
		req.IdempotencyKey = attempt.key
		cl := c.client
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "dataset snapshot create", func(ctx context.Context) (*v1.CreateDatasetResponse, error) {
				return cl.Datasets.CreateDataset(ctx, req)
			})
			return answer(res, err, func(r *v1.CreateDatasetResponse) tea.Msg { return datasetMadeMsg{r.GetDataset()} })
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(datasetMadeMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		s, cmd := newDatasetScreen(c, tenant, m.made)
		said := "snapshot " + clean(m.made.GetId()) + " made"
		// A masked key is answered no total when it may not read all of it.
		if !m.made.GetWithheld() {
			said += ": " + strconv.FormatInt(m.made.GetMembers(), 10) + " instances"
		}
		return f, backThen(1, said, push(s, cmd)), true
	}
	return f
}

// datasetMadeMsg is the snapshot made.
type datasetMadeMsg struct{ made *v1.Dataset }

// newDatasetExport makes a download package of a snapshot: the plan first,
// which says what is left out and why, then the package screens' own summary
// and link.
func newDatasetExport(c *ctx, tenant, id string) screen {
	f := formScreen{
		base: base{c.newID()}, heading: "Export snapshot " + clean(id), verb: "plan", topic: topicDatasets, refusal: true,
		fields: []formField{
			{label: lblPackageLayout, choices: []string{layoutBagIt, layoutPlain}, hint: "bagit: a BagIt bag (RFC 8493) that says what is missing; plain: the files and a manifest"},
			{label: lblPackageArchive, choices: []string{archiveTar, archiveZip}, hint: "a tar, or a ZIP of stored files"},
			withKind(kindDuration, formField{label: lblPackageLife, hint: "such as 12h or 7d, up to the tenant's limit; empty for the tenant's default"}),
			{label: lblPackageWhy, hint: "what it is for, in words that name no patient"},
		},
		intro: []string{
			"The export is a download package of the very bytes the snapshot names, with its list of instances. An instance replaced or deleted since is left out and named; nothing is put in its place.",
			"The next screen shows the server's plan. Nothing is made until you choose to there.",
		},
	}
	spec := func(f formScreen) packageSpecs {
		return packageSpecs{snapshot: id, archive: f.valueOf(lblPackageArchive), layout: f.valueOf(lblPackageLayout), lifetime: f.valueOf(lblPackageLife), description: f.valueOf(lblPackageWhy)}
	}
	f.cmdOf = func(f formScreen) string { return packageCommand(tenant, nil, spec(f)) }
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return planPackage(c, f.id, tenant, nil, spec(f)), nil }
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(packagePlanMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		return f, push(newPackageSummary(c, m, f), nil), true
	}
	return f
}

// newDeleteDataset asks for the snapshot's id to be typed: its list cannot be
// made again once the catalog has changed.
func newDeleteDataset(c *ctx, tenant, id string) screen {
	f := formScreen{
		base:     base{c.newID()},
		heading:  "Delete snapshot " + clean(id),
		intro:    []string{"The snapshot's list of instances is removed, and no file. It cannot be undone, and the same list cannot be made again once the catalog has changed: keep it first with nopacs dataset snapshot members " + clean(tenant) + " " + clean(id) + " --lines if it may be asked for."},
		fields:   []formField{{label: "Type the id", hint: id}},
		want:     id,
		confirms: true,
		verb:     "delete",
		pop:      2,
		topic:    topicDatasets,
		cmd:      "nopacs dataset snapshot delete " + clean(tenant) + " " + clean(id) + " --yes",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		cl := c.client
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			_, err := client.Call(ctx, cl, "dataset snapshot delete", func(ctx context.Context) (*v1.DeleteDatasetResponse, error) {
				return cl.Datasets.DeleteDataset(ctx, &v1.DeleteDatasetRequest{Tenant: tenant, Id: id})
			})
			if err != nil {
				return failMsg{err}
			}
			return actionDoneMsg{note: "snapshot " + id + " deleted: its list is gone, and no file was touched"}
		}), nil
	}
	return f
}
