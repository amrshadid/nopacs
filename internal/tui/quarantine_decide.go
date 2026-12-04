// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the decision on every held file the quarantine list
// shows: a form for the decision and its reason, the server's preview of
// how many files it decides, and a confirmation with the tenant's name
// typed, which sends the preview's token so exactly the files counted are
// decided.

// decidePreviewMsg is the answer of a decision's preview, with the request
// its confirm sends again.
type decidePreviewMsg struct {
	res *v1.DecideQuarantinedFilesResponse
	req *v1.DecideQuarantinedFilesRequest
}

// decideWord is what a decision is called on the screens.
func decideWord(d v1.QuarantineDecision) (verb, done string) {
	if d == v1.QuarantineDecision_QUARANTINE_DECISION_REJECT {
		return "reject", "rejected"
	}
	return "release", "released"
}

// quarantineListActions are the keys of the quarantine list: "D" decides
// every held file it shows under the list's filters, an operator's.
func quarantineListActions(tenant string, st *heldFilters) []action {
	return []action{{key: "D", help: "decide all shown", group: "Decide", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, self screen, _ any) tea.Cmd {
		if l, ok := self.(listScreen); ok && l.filter != "" {
			// The server decides by the list's own filter, which the words
			// typed after / are not part of.
			return say("clear the / filter first (esc): the server decides every file the list holds, not only the rows the typed words leave")
		}
		scope := ""
		if st.any() {
			scope = "the files shown (" + st.words() + ")"
		}
		return push(newDecideFiltered(c, tenant, st.request(tenant), scope), nil)
	}}}
}

// newDecideAll asks what to do with every held file of the tenant, and why,
// then asks the server how many that is.
func newDecideAll(c *ctx, tenant string) screen {
	return newDecideFiltered(c, tenant, quarantineFilter(tenant), "")
}

// newDecideFiltered asks what to do with the held files a filter selects, and
// why, then asks the server how many that is: the filter is the list's own,
// so exactly the files the list shows are decided. scope words the filter, or
// is empty for every held file of the tenant.
func newDecideFiltered(c *ctx, tenant string, filter *v1.ListQuarantinedFilesRequest, scope string) screen {
	heading := "Decide every held file of " + clean(tenant)
	flags := ""
	// The server decides held files of the request's tenant only and pages
	// itself: a filter that names the tenant, the state or a page is refused.
	filter = &v1.ListQuarantinedFilesRequest{Reason: filter.GetReason(), Receiver: filter.GetReceiver(), Reception: filter.GetReception(),
		StartTime: filter.GetStartTime(), EndTime: filter.GetEndTime(), StudyInstanceUid: filter.GetStudyInstanceUid(), SopInstanceUid: filter.GetSopInstanceUid(),
		Cause: filter.GetCause(), DeviceManufacturer: filter.GetDeviceManufacturer(), DeviceModel: filter.GetDeviceModel(), DeviceStation: filter.GetDeviceStation()}
	if scope != "" {
		heading = "Decide " + clean(scope)
		flags = " " + heldFiltersOf(filter).flags()
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: heading,
		intro: []string{
			"The server counts the held files first and decides nothing until you confirm.",
			"Release runs each through the receiver it came to; reject removes its bytes for good.",
		},
		fields: []formField{{label: "Decision", choices: []string{"release", "reject"}}, {label: "Reason", hint: "why (required to reject)"}},
		verb:   "preview",
		topic:  topicQuarantine,
		cmd:    "nopacs quarantine release " + clean(tenant) + " --all" + flags,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		d := v1.QuarantineDecision_QUARANTINE_DECISION_RELEASE
		if f.valueOf("Decision") == "reject" {
			d = v1.QuarantineDecision_QUARANTINE_DECISION_REJECT
			if f.valueOf("Reason") == "" {
				return nil, fault.New(fault.Invalid, "say why the files are rejected")
			}
		}
		req := &v1.DecideQuarantinedFilesRequest{Tenant: tenant, Filter: filter, Decision: d, Reason: f.valueOf("Reason"), ValidateOnly: true}
		return decideCall(c, f.id, req), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		pm, ok := msg.(decidePreviewMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		if pm.res.GetFiles() == 0 {
			return f, func() tea.Msg { return backMsg{n: 1, reload: true, note: "no file is held; nothing was decided"} }, true
		}
		return f, push(newDecideConfirm(c, pm), nil), true
	}
	return f
}

// newDecideConfirm shows how many held files the preview counted and asks
// for the tenant's name typed before the decision is sent with its token.
func newDecideConfirm(c *ctx, pm decidePreviewMsg) screen {
	verb, _ := decideWord(pm.req.GetDecision())
	tenant := pm.req.GetTenant()
	intro := []string{fmt.Sprintf("This will %s %d held files of %s, exactly those counted now.", verb, pm.res.GetFiles(), clean(tenant))}
	if pm.res.GetMore() {
		intro = append(intro, "More files are held than one decision takes (1000): decide again for the rest.")
	}
	f := formScreen{
		base:     base{c.newID()},
		heading:  fmt.Sprintf("%s %d held files", verb, pm.res.GetFiles()),
		intro:    intro,
		fields:   []formField{{label: "Type the tenant's name", hint: tenant}},
		want:     tenant,
		confirms: true,
		verb:     verb,
		pop:      2,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		req := &v1.DecideQuarantinedFilesRequest{Tenant: tenant, Filter: pm.req.GetFilter(), Decision: pm.req.GetDecision(), Reason: pm.req.GetReason(),
			Confirm: pm.res.GetConfirm()}
		return decideCall(c, f.id, req), nil
	}
	return f
}

// decideCall sends a decision: a preview answers decidePreviewMsg, a
// confirm an actionDoneMsg saying how many were decided and refused.
func decideCall(c *ctx, owner int, req *v1.DecideQuarantinedFilesRequest) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "quarantine decide", func(ctx context.Context) (*v1.DecideQuarantinedFilesResponse, error) {
			return cl.Quarantine.DecideQuarantinedFiles(ctx, req)
		})
		return answer(res, err, func(r *v1.DecideQuarantinedFilesResponse) tea.Msg {
			if req.GetValidateOnly() {
				return decidePreviewMsg{res: r, req: req}
			}
			_, done := decideWord(req.GetDecision())
			note := fmt.Sprintf("%s %d of %d held files", done, r.GetDecided(), r.GetFiles())
			if n := len(r.GetFailures()); n > 0 {
				note += fmt.Sprintf("; %d refused and left held", n)
			}
			return actionDoneMsg{note: note}
		})
	})
}
