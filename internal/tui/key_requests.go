// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file is the panel of pending key requests: the list an administrator
// of the installation decides from. A person who holds no key asks for one
// from the command line; the request waits here until it is approved with the
// code its asker reads out, or refused with a reason. Everything the asker
// wrote (the holder, the reason) is a claim no one has checked, so the panel
// labels it so and draws it with its control characters replaced.

// keyRequestColumns are the columns of the pending requests: what was asked,
// by whom as they say, and how long ago.
var keyRequestColumns = []column{{"ID", 12, 14}, {"TENANT", 6, 20}, {"ROLE", 8, 8}, {"MASKED", 6, 6}, {"HOLDER (CLAIMED)", 12, 28}, {"WHY (CLAIMED)", 12, 40}, {"ASKED", 8, 16}}

// keyRequestsEmpty says what a request is and how one is made, for a panel
// with none waiting.
const keyRequestsEmpty = "no key request is waiting. A request is how a person who holds no key asks for one: they run nopacs key request --server URL --tenant TENANT --role ROLE --holder TEXT, which shows them a code to read out to you, and it appears here. The installation's setting key.request.tenants says which tenants take requests."

// maskedWord says in a list whether a request asks for a masked key.
func maskedWord(masked bool) string {
	if masked {
		return "yes"
	}
	return "no"
}

// keyRequestRow is one pending request as a row: the asker's own words are
// cleaned, and the time is how long ago the request was made.
func keyRequestRow(r *v1.KeyRequest, c *ctx) row {
	asked := "-"
	if ts := r.GetCreateTime(); ts != nil {
		asked = relTime(ts.AsTime(), c.now())
	}
	return row{
		cells: []string{r.GetId(), orWords(clean(r.GetTenant()), "-"), output.Role(r.GetRole()), maskedWord(r.GetMasked()),
			clean(r.GetHolder()), orWords(clean(r.GetJustification()), "-"), asked},
		ref: r,
	}
}

// keyRequestsPage asks for one page of the requests still waiting.
func keyRequestsPage(c *ctx, owner, gen int, token string) tea.Cmd {
	cl := c.client
	rowOf := func(r *v1.KeyRequest) row { return keyRequestRow(r, c) }
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "key requests", func(ctx context.Context) (*v1.ListKeyRequestsResponse, error) {
			return cl.Access.ListKeyRequests(ctx, &v1.ListKeyRequestsRequest{State: v1.KeyRequestState_KEY_REQUEST_STATE_PENDING, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListKeyRequestsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetKeyRequests()))
			for _, kr := range r.GetKeyRequests() {
				rows = append(rows, rowOf(kr))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// newKeyRequestList makes the panel of pending key requests: each with the
// role asked, whether it is masked, and what the asker wrote, which is a claim.
// Under the table the selected request is shown whole, with the address the
// server saw it come from.
func newKeyRequestList(c *ctx) (screen, tea.Cmd) {
	l := newList(c, topicKeys, "Key requests", keyRequestColumns, keyRequestsEmpty)
	l.cmd = "nopacs key requests"
	l.openWhat = "approve"
	l.paneRows, l.pane = 9, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		r, _ := sel.ref.(*v1.KeyRequest)
		return paneCard(c, l.paneRoom(c), "Request "+clean(r.GetId()), []pair{
			{"Holder", clean(r.GetHolder()) + " (the asker's claim)"},
			{"Why", orWords(clean(r.GetJustification()), "none given") + " (the asker's claim)"},
			{"Asked from", clean(r.GetAddress()) + " (the address the server saw)"},
			{"Asked", whenText(c, r.GetCreateTime())},
			{"Expires", whenText(c, r.GetExpireTime())},
			{"Decide", "from tab: approve with the code its asker reads out, or refuse with a reason"},
		})
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return keyRequestsPage(c, l.id, l.gen, token) }
	approve := func(c *ctx, ref any) tea.Cmd {
		r, _ := ref.(*v1.KeyRequest)
		return push(newApproveRequest(c, r), nil)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd { return approve(c, r.ref) }
	l.actions = []action{
		{key: "y", help: "approve", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd { return approve(c, ref) }},
		{key: "f", help: "refuse", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			r, _ := ref.(*v1.KeyRequest)
			return push(newRefuseRequest(c, r), nil)
		}},
		{key: "F", help: "refuse every pending request", do: func(c *ctx, _ screen, _ any) tea.Cmd { return newRefuseAllFlow(c) }},
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// keyRequestsAction is the action of the keys list that opens the panel of
// pending requests, offered only to a caller who may list them: an
// administrator of the installation with a key that is not masked.
func keyRequestsAction(c *ctx) []action {
	p, ok := placeByID("keys/requests")
	if !ok || !p.need.allows(c.acc, "") {
		return nil
	}
	return []action{{key: "p", help: "pending key requests", do: func(c *ctx, _ screen, _ any) tea.Cmd {
		return openPlace(c, p, placeArgs{})
	}}}
}
