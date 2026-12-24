// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file holds the calls of the transfer screens.

// transferPreviewMsg is the answer of a transfer's preview: what it covers and
// what the target's receiver would refuse, with the request it answers.
type transferPreviewMsg struct {
	prev *v1.TransferPreview
	req  *v1.CreateTransferRequest
}

// transferStartedMsg is the answer of a transfer that was started.
type transferStartedMsg struct{ t *v1.Transfer }

// jobReceiversOf reads the receivers of type job a tenant has, the ones a
// transfer into it may go through: the read of the dependent field of a
// receiver after the tenant that is transferred into.
func jobReceiversOf(ctx context.Context, cl *client.Client, tenant string) ([]pickItem, bool, error) {
	var items []pickItem
	cut, err := readList(ctx, func(ctx context.Context, token string) (int, string, error) {
		res, err := client.Call(ctx, cl, "receiver list", func(ctx context.Context) (*v1.ListReceiversResponse, error) {
			return cl.Receivers.ListReceivers(ctx, &v1.ListReceiversRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		for _, r := range res.GetReceivers() {
			if r.GetJob() != nil {
				items = append(items, receiverPick(r))
			}
		}
		return len(res.GetReceivers()), res.GetNextPageToken(), err
	})
	return items, cut, err
}

// transferWord writes a step's name in lowercase.
func transferWord(s v1.TransferStep) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "TRANSFER_STEP_"))
}

// transferWhat is what a transfer carries: a patient, or one study of it.
func transferWhat(t *v1.Transfer) string {
	if t.GetStudyLabel() != "" {
		return t.GetPatientLabel() + "/" + t.GetStudyLabel()
	}
	return t.GetPatientLabel()
}

// transferMode is "move" or "copy".
func transferMode(move bool) string {
	if move {
		return "move"
	}
	return "copy"
}

// transferRow is a transfer as the cells of a row.
func transferRow(t *v1.Transfer, loc *time.Location) row {
	return row{cells: []string{t.GetJob().GetId(), transferWhat(t), transferMode(t.GetMove()), t.GetTargetTenant(), output.JobState(t.GetJob().GetState()),
		transferWord(t.GetStep()), itoa(t.GetItems().GetConfirmed()) + "/" + itoa(t.GetJob().GetCounts().GetInstances()),
		listTime(t.GetJob().GetCreateTime(), loc)}, ref: t}
}

// transfersPage asks for one page of a tenant's transfers, newest first.
func transfersPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl, loc := c.client, c.loc
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "transfer list", func(ctx context.Context) (*v1.ListTransfersResponse, error) {
			return cl.Transfers.ListTransfers(ctx, &v1.ListTransfersRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListTransfersResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetTransfers()))
			for _, t := range r.GetTransfers() {
				rows = append(rows, transferRow(t, loc))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// getTransfer fetches one transfer again.
func getTransfer(c *ctx, owner int, tenant, id string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "transfer show", func(ctx context.Context) (*v1.GetTransferResponse, error) {
			return cl.Transfers.GetTransfer(ctx, &v1.GetTransferRequest{Tenant: tenant, Id: id})
		})
		return answer(res, err, func(r *v1.GetTransferResponse) tea.Msg { return detailMsg{ref: r.GetTransfer()} })
	})
}

// previewTransfer asks what a transfer would cover; nothing is copied.
func previewTransfer(c *ctx, owner int, req *v1.CreateTransferRequest) tea.Cmd {
	cl := c.client
	preview := &v1.CreateTransferRequest{Tenant: req.GetTenant(), PatientLabel: req.GetPatientLabel(), StudyLabel: req.GetStudyLabel(),
		TargetTenant: req.GetTargetTenant(), Receiver: req.GetReceiver(), Move: req.GetMove(), Reason: req.GetReason(), ValidateOnly: true}
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "transfer create", func(ctx context.Context) (*v1.CreateTransferResponse, error) {
			return cl.Transfers.CreateTransfer(ctx, preview)
		})
		return answer(res, err, func(r *v1.CreateTransferResponse) tea.Msg { return transferPreviewMsg{prev: r.GetPreview(), req: req} })
	})
}

// startTransfer makes the transfer a preview showed.
func startTransfer(c *ctx, owner int, req *v1.CreateTransferRequest) tea.Cmd {
	cl := c.client
	real := &v1.CreateTransferRequest{Tenant: req.GetTenant(), PatientLabel: req.GetPatientLabel(), StudyLabel: req.GetStudyLabel(),
		TargetTenant: req.GetTargetTenant(), Receiver: req.GetReceiver(), Move: req.GetMove(), Reason: req.GetReason()}
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "transfer create", func(ctx context.Context) (*v1.CreateTransferResponse, error) {
			return cl.Transfers.CreateTransfer(ctx, real)
		})
		return answer(res, err, func(r *v1.CreateTransferResponse) tea.Msg { return transferStartedMsg{t: r.GetTransfer()} })
	})
}

// transferPreviewLines are the labeled lines of a transfer's preview.
func transferPreviewLines(c *ctx, ref any) []pair {
	m, _ := ref.(transferPreviewMsg)
	p := m.prev
	refused := "not counted (more than 100000 instances)"
	if p.GetRefusalsCounted() {
		refused = itoa(p.GetRefusedInstances())
	}
	deid := "no: archived as received, so only de-identified instances are copied"
	if p.GetReceiverDeidentifies() {
		deid = "yes"
	}
	what := m.req.GetPatientLabel()
	if m.req.GetStudyLabel() != "" {
		what += "/" + m.req.GetStudyLabel()
	}
	return []pair{
		{"Transfers", what + " as a " + transferMode(m.req.GetMove()) + " to " + m.req.GetTargetTenant()},
		{"Studies", itoa(p.GetStudies())}, {"Series", itoa(p.GetSeries())}, {"Instances", itoa(p.GetInstances())}, {"Bytes", output.Bytes(p.GetBytes())},
		{"Through the receiver", p.GetReceiver()}, {"The receiver de-identifies", deid}, {"Instances it would refuse", refused},
		{"Topics", transferTopics}, {"Snapshots", transferDatasets},
	}
}

// transferDatasets is what a transfer's preview and result say of dataset
// snapshots, which the target has none of.
const transferDatasets = "not carried: dataset snapshots stay in the source and, after a move, name these instances as withdrawn"

// transferTopics is what a transfer's preview and result say of topics: the
// target's rows get the names of the rows they come from, so a move that
// deletes the source's rows loses none of them.
const transferTopics = "carried: the target's rows get the topics of the rows they come from"
