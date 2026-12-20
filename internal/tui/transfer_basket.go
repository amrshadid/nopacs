// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the transfer of several rows at once, the rows marked in the
// catalog: each is previewed, the whole is confirmed once, and one transfer
// is started for each, in order. A refusal stops the starting and says which
// target it was and how many were started before it.

// transferBatchPreviewMsg is the answer of the previews of several transfers,
// in the order of their requests.
type transferBatchPreviewMsg struct{ items []transferPreviewMsg }

// transferBatchStartedMsg is the answer of the transfers started.
type transferBatchStartedMsg struct{ ts []*v1.Transfer }

// transferTargetWord is a transfer request's source as the labels a person typed.
func transferTargetWord(r *v1.CreateTransferRequest) string {
	if r.GetStudyLabel() != "" {
		return r.GetPatientLabel() + "/" + r.GetStudyLabel()
	}
	return r.GetPatientLabel()
}

// previewTransfers asks what each transfer would cover, one after the other;
// nothing is copied. The first refusal ends it and names the target.
func previewTransfers(c *ctx, owner int, reqs []*v1.CreateTransferRequest) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		var out transferBatchPreviewMsg
		for _, req := range reqs {
			preview := &v1.CreateTransferRequest{Tenant: req.GetTenant(), PatientLabel: req.GetPatientLabel(), StudyLabel: req.GetStudyLabel(),
				TargetTenant: req.GetTargetTenant(), Receiver: req.GetReceiver(), Move: req.GetMove(), Reason: req.GetReason(), ValidateOnly: true}
			res, err := client.Call(ctx, cl, "transfer create", func(ctx context.Context) (*v1.CreateTransferResponse, error) {
				return cl.Transfers.CreateTransfer(ctx, preview)
			})
			if err != nil {
				return failMsg{fault.New(fault.KindOf(err), clean(transferTargetWord(req))+" is refused: "+refusalLine(err))}
			}
			out.items = append(out.items, transferPreviewMsg{prev: res.GetPreview(), req: req})
		}
		return out
	})
}

// startTransfers makes the transfers the previews showed, in order, and stops
// at the first refusal: the transfers made before it stay, and the answer
// lists them, the target refused and the ones not tried (partialMsg).
func startTransfers(c *ctx, owner int, reqs []*v1.CreateTransferRequest) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		var out transferBatchStartedMsg
		for i, req := range reqs {
			real := &v1.CreateTransferRequest{Tenant: req.GetTenant(), PatientLabel: req.GetPatientLabel(), StudyLabel: req.GetStudyLabel(),
				TargetTenant: req.GetTargetTenant(), Receiver: req.GetReceiver(), Move: req.GetMove(), Reason: req.GetReason()}
			res, err := client.Call(ctx, cl, "transfer create", func(ctx context.Context) (*v1.CreateTransferResponse, error) {
				return cl.Transfers.CreateTransfer(ctx, real)
			})
			if err != nil {
				if len(out.ts) == 0 {
					return failMsg{fault.New(fault.KindOf(err), clean(transferTargetWord(req))+" was refused: "+refusalLine(err))}
				}
				targets := make([]string, 0, len(reqs))
				for _, r := range reqs {
					targets = append(targets, transferTargetWord(r))
				}
				ids := make([]string, 0, len(out.ts))
				for _, t := range out.ts {
					ids = append(ids, t.GetJob().GetId())
				}
				return partialOf(req.GetTenant(), transferMode(req.GetMove())+" transfers to "+clean(req.GetTargetTenant()), targets, ids, i, refusalLine(err))
			}
			out.ts = append(out.ts, res.GetTransfer())
		}
		return out
	})
}

// newTransferBatchPreview shows what each transfer would cover and the total,
// with the key that goes on to the one confirmation.
func newTransferBatchPreview(c *ctx, m transferBatchPreviewMsg) screen {
	first := m.items[0].req
	d := detailScreen{base: base{c.newID()}, heading: "Transfer " + plural(len(m.items), "target") + " to " + clean(first.GetTargetTenant()), ref: m,
		cmd: "nopacs transfer create " + clean(first.GetTenant()) + " SOURCE --to " + clean(first.GetTargetTenant()) + " --reason TEXT   (once for each target)",
		panels: func(c *ctx, ref any) []panelSpec {
			m, _ := ref.(transferBatchPreviewMsg)
			var rows []pair
			var instances, bytes, refused int64
			for _, it := range m.items {
				p := it.prev
				rows = append(rows, pair{transferTargetWord(it.req), num(p.GetInstances()) + " instances, " + output.Human(p.GetBytes()) + ", via receiver " + orWords(p.GetReceiver(), "its only one")})
				instances += p.GetInstances()
				bytes += p.GetBytes()
				refused += p.GetRefusedInstances()
			}
			r := m.items[0].req
			panel := rowsPanel(c, "Targets", rows)
			panel.wide = true
			return []panelSpec{
				rowsPanel(c, "Transfer", []pair{
					{"Mode", transferMode(r.GetMove()) + " to " + r.GetTargetTenant()},
					{"Targets", num(int64(len(m.items)))}, {"Instances", num(instances)}, {"Bytes", output.Human(bytes)},
					{"Instances it would refuse", num(refused)}, {"Topics", transferTopics}, {"Snapshots", transferDatasets},
				}),
				panel,
			}
		}}
	d.actions = []action{{key: "c", help: "confirm", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newTransferBatchConfirm(c, m), nil) }}}
	return d
}

// newTransferBatchConfirm starts the transfers: copies on a word, moves, which
// delete their sources, on the source tenant's name typed.
func newTransferBatchConfirm(c *ctx, m transferBatchPreviewMsg) screen {
	first := m.items[0].req
	tenant := first.GetTenant()
	var instances int64
	reqs := make([]*v1.CreateTransferRequest, 0, len(m.items))
	for _, it := range m.items {
		instances += it.prev.GetInstances()
		reqs = append(reqs, it.req)
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Transfer " + plural(len(m.items), "target") + " to " + clean(first.GetTargetTenant()),
		pop:     2,
		verb:    "start",
		refusal: true,
		cmd:     "nopacs transfer create " + clean(tenant) + " SOURCE --to " + clean(first.GetTargetTenant()) + " --reason TEXT",
		topic:   topicTransfers,
	}
	if first.GetMove() {
		f.intro = []string{
			"This moves " + num(instances) + " instances into " + clean(first.GetTargetTenant()) + " and deletes them from " + clean(tenant) + " once each is confirmed there, one transfer for each target.",
			"A hold or a retention rule that stops a delete ends that job partial, and its copy stays.",
		}
		f.fields, f.want, f.confirms = []formField{{label: "Type the tenant", hint: tenant}}, tenant, true
		f.verb = "move"
	} else {
		f.intro = []string{"This copies " + num(instances) + " instances into " + clean(first.GetTargetTenant()) + ", one transfer for each target. The sources are left as they are."}
		f.fields = []formField{{label: "Start the copies", choices: []string{"no", "yes"}}}
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if !first.GetMove() && f.value(0) != "yes" {
			return nil, fault.New(fault.Invalid, "choose yes to start the copies")
		}
		return startTransfers(c, f.id, reqs), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		started, ok := msg.(transferBatchStartedMsg)
		if !ok {
			return nil, nil, false
		}
		ids := make([]string, 0, len(started.ts))
		for _, t := range started.ts {
			ids = append(ids, t.GetJob().GetId())
		}
		if first.GetMove() {
			// A moved row is gone from the catalog: its mark stands for nothing.
			c.marked.clear()
		}
		return f, backThen(f.pop, plural(len(ids), "transfer")+" started ("+strings.Join(ids, ", ")+"); choose transfers on the tenant to list them", nil), true
	}
	return f
}
