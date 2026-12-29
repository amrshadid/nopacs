// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is how a pending key request is decided: approved with the code
// its asker read out, refused with a reason, or every pending request refused
// at once. Each is a form for what is chosen, then a summary that says what
// will happen and sends nothing until it is chosen, then the result.

// The labels of the decision forms' fields, beside those of the key form.
const (
	lblRequestCode   = "Code"
	lblRequestReason = "Reason"
	lblRequestTenant = "Tenant"
)

// Limits the contract puts on what an administrator types: the code is at most
// 64 characters, the reason 1 to 500 bytes.
const (
	maxRequestCode   = 64
	maxRefuseReason  = 500
	everyTenantWords = "every tenant"
	// maskedAsked is the one choice for a request that asked for a masked
	// key: an approval never drops it.
	maskedAsked = "yes: the asker asked for a masked key"
	// unmaskedWarning is said wherever a key is about to be approved without
	// being masked.
	unmaskedWarning = "warning: this key will see original patient values, as it is not masked; for an AI agent or another outside service, choose yes under Masked"
)

// decidedMsg is the answer of a decision that was made: the lines of its
// result, and the note the list returned to carries.
type decidedMsg struct {
	lines []string
	note  string
}

// decisionScreen is the result of a decision, where the flow ends: what was
// done and what to do next. Leaving it goes back to the list of requests,
// which asks the server again.
type decisionScreen struct {
	base
	heading string
	lines   []string
	note    string
	// pop is how many screens leave with this one: the form it came from too.
	pop int
}

// title is the heading.
func (d decisionScreen) title(*ctx) string { return d.heading }

// helpTopic is the page of keys.
func (decisionScreen) helpTopic() topic { return topicKeys }

// editing is false: the result takes no text.
func (decisionScreen) editing() bool { return false }

// keys lists the way out.
func (decisionScreen) keys() []keyHelp { return []keyHelp{{"enter", "done"}, {"esc", "back"}} }

// update leaves on esc or enter.
func (d decisionScreen) update(_ *ctx, msg tea.Msg) (screen, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok && (k.String() == "esc" || k.String() == "enter") {
		return d, func() tea.Msg { return backMsg{n: d.pop, reload: true, note: d.note} }
	}
	return d, nil
}

// view draws the lines of the result.
func (d decisionScreen) view(c *ctx) []string {
	var out []string
	for _, l := range d.lines {
		out = append(out, wrap(clean(l), c.w)...)
	}
	return out
}

// decision is one change to be decided, as its summary shows it: the words of
// what will happen, the call that does it and the result that follows.
type decision struct {
	heading string
	cmd     func() string
	lines   func(c *ctx) []string
	// yes is the item that sends, with what it does; change is the item that
	// goes back to the form.
	yes, yesWhat, change string
	// send makes the call from the summary's id; its answer is a decidedMsg.
	send func(c *ctx, owner int) tea.Cmd
}

// summary opens the summary of the decision over its form. Nothing is sent
// until yes is chosen; a refusal of the server shows under the items, and the
// form is one step back with every value kept.
func (d decision) summary(c *ctx) tea.Cmd {
	s := summaryScreen{base: base{c.newID()}, heading: d.heading, topic: topicKeys}
	s.cmd = d.cmd
	s.lines = d.lines
	s.items = func() []stepChoice {
		return []stepChoice{{d.yes, d.yesWhat}, {d.change, "back to the form, every value kept"}, {"Cancel", "leave, deciding nothing"}}
	}
	s.choose = func(c *ctx, s summaryScreen, label string) (screen, tea.Cmd) {
		switch label {
		case d.change:
			return s, back(false, "")
		case "Cancel":
			return s, func() tea.Msg { return backMsg{n: 2} }
		}
		s.busy, s.msg = true, ""
		return s, d.send(c, s.id)
	}
	s.answer = func(c *ctx, s summaryScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		done, ok := msg.(decidedMsg)
		if !ok {
			return s, nil, false
		}
		res := decisionScreen{base: base{c.newID()}, heading: d.heading + ": done", lines: done.lines, note: done.note, pop: 2}
		return s, func() tea.Msg { return replaceMsg{s: res} }, true
	}
	return push(s, nil)
}

// requestHeading describes a request for the top of a form: what was asked, on
// which tenant and by whom, the asker's words marked as claims.
func requestHeading(r *v1.KeyRequest) []string {
	return []string{
		"Request " + clean(r.GetId()) + ": " + output.Role(r.GetRole()) + " asked on tenant " + orWords(clean(r.GetTenant()), "(removed)") + ", masked: " + maskedWord(r.GetMasked()) + ".",
		"Holder (the asker's claim): " + clean(r.GetHolder()) + ". Why (the asker's claim): " + orWords(clean(r.GetJustification()), "none given") + ".",
	}
}

// approveExpiry are the lengths of life an approval may give, the first being
// the installation's own default, which sends none.
func approveExpiry(now time.Time, loc *time.Location) []expiryOption {
	out := []expiryOption{{words: "the installation's default lifetime (setting key.default-lifetime)"}}
	for _, o := range []struct {
		words string
		span  time.Duration
	}{{"7 days", 7 * 24 * time.Hour}, {"30 days", 30 * 24 * time.Hour}, {"90 days", 90 * 24 * time.Hour}, {"a year", 365 * 24 * time.Hour}} {
		end := now.Add(o.span)
		out = append(out, expiryOption{words: o.words + ": until " + end.In(loc).Format("2006-01-02") + ", " + relTime(end, now), span: o.span})
	}
	return out
}

// approveDraft is the approval as the form describes it.
type approveDraft struct {
	req    *v1.KeyRequest
	code   string
	role   v1.Role
	expiry expiryOption
	masked bool
	// holder replaces the asker's when it was changed; empty keeps theirs.
	holder string
}

// approveRoles are the roles an approval may give: never above the one asked,
// never admin.
func approveRoles(asked v1.Role) []string {
	var out []string
	for _, w := range roleChoices {
		if r := roleFromChoice(w); r != v1.Role_ROLE_ADMIN && r != v1.Role_ROLE_UPLOADER && r <= asked {
			out = append(out, w)
		}
	}
	if len(out) == 0 {
		out = []string{output.Role(asked)}
	}
	return out
}

// approveCommand is the command that does the same as the draft; the code is a
// placeholder, never what was typed.
func approveCommand(d approveDraft) string {
	words := []string{"nopacs key approve", clean(d.req.GetId()), "--code CODE", "--role", output.Role(d.role)}
	if d.expiry.span > 0 {
		words = append(words, "--expires", itoa(int64(d.expiry.span/(24*time.Hour)))+"d")
	}
	if d.masked && !d.req.GetMasked() {
		words = append(words, "--masked")
	}
	if d.holder != "" {
		words = append(words, "--holder", shellArg(d.holder))
	}
	return strings.Join(words, " ")
}

// newApproveRequest asks for the code the asker read out and how to approve:
// the role, how long the key works and whether it is masked, preset to what
// was asked, and the holder as the asker wrote it. A summary follows before
// anything is approved.
func newApproveRequest(c *ctx, r *v1.KeyRequest) screen {
	id := r.GetId()
	roles := approveRoles(r.GetRole())
	opts := approveExpiry(c.now(), c.loc)
	expiry := make([]string, len(opts))
	for i, o := range opts {
		expiry[i] = o.words
	}
	masked := formField{label: lblKeyMasked, choices: maskedChoices}
	if r.GetMasked() {
		masked.choices = []string{maskedAsked}
	}
	intro := func(isMasked bool) []string {
		out := append(requestHeading(r),
			"Type the code the asker read out to you by phone or in a chat you trust: it ties the request to that person. You may give a lower role, a shorter life or a masked key, never a higher role. The key's secret stays with its asker; it never reaches you or the server.")
		if !isMasked {
			out = append(out, unmaskedWarning)
		}
		return out
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Approve key request " + clean(id),
		intro:   intro(r.GetMasked()),
		fields: []formField{
			{label: lblRequestCode, hint: "the code the asker read out, such as BCDF-GHJK; five wrong codes refuse the request"},
			{label: lblKeyRole, choices: approveRoles(r.GetRole()), sel: max(slices.Index(roles, output.Role(r.GetRole())), 0), hint: "the role asked, or a lower one"},
			{label: lblKeyExpires, choices: expiry},
			masked,
			filled(lblKeyHolder, "who holds the key; as the asker wrote it, change it to replace it", clean(r.GetHolder())),
		},
		verb:    "go on to the summary",
		topic:   topicKeys,
		refusal: true,
	}
	f.changed = func(c *ctx, f formScreen, i int) (formScreen, tea.Cmd) {
		f.intro = intro(r.GetMasked() || f.fields[f.index(lblKeyMasked)].sel == 1)
		return f, nil
	}
	read := func(f formScreen) (approveDraft, error) {
		d := approveDraft{req: r, code: f.valueOf(lblRequestCode), role: roleFromChoice(f.valueOf(lblKeyRole)),
			expiry: opts[f.fields[f.index(lblKeyExpires)].sel], masked: r.GetMasked() || f.fields[f.index(lblKeyMasked)].sel == 1}
		if holder := f.valueOf(lblKeyHolder); holder != clean(r.GetHolder()) {
			d.holder = holder
		}
		switch {
		case d.code == "" || len(d.code) > maxRequestCode:
			return d, fault.New(fault.Invalid, "type the code the asker read out to you: at most 64 characters")
		case len(d.holder) > 256:
			return d, fault.New(fault.Invalid, "the holder is at most 256 bytes")
		}
		return d, nil
	}
	f.cmdOf = func(f formScreen) string {
		d, _ := read(f)
		return approveCommand(d)
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		d, err := read(f)
		if err != nil {
			return nil, err
		}
		return overForm(f.id, approveDecision(d).summary(c)), nil
	}
	return f
}

// approveDecision is the approval of a request as its summary shows it and the
// call that makes it.
func approveDecision(d approveDraft) decision {
	r := d.req
	return decision{
		heading: "Approve key request " + clean(r.GetId()) + ": summary",
		cmd:     func() string { return approveCommand(d) },
		lines: func(c *ctx) []string {
			holder := orWords(clean(d.holder), clean(r.GetHolder())+" (as the asker wrote it)")
			lines := []string{"Nothing is approved yet. Choose Approve the request to approve it:", "",
				"key for " + holder + ", " + output.Role(d.role) + " on " + orWords(clean(r.GetTenant()), "(removed)") + ", expires " + d.expiry.words}
			if d.masked {
				lines = append(lines, "masked: for an outside model or tool; it is never answered an original value")
			} else {
				lines = append(lines, unmaskedWarning)
			}
			return append(lines, "", "The code you typed ties this to its asker; five wrong codes refuse the request. The key's secret stays with the asker.")
		},
		yes: "Approve the request", yesWhat: "approve now: the key its asker made then works", change: "Change the details",
		send: func(c *ctx, owner int) tea.Cmd {
			req := &v1.ApproveKeyRequestRequest{Id: r.GetId(), Code: d.code, Role: d.role, Masked: d.masked, Holder: d.holder}
			if d.expiry.span > 0 {
				req.ExpireAfter = durationpb.New(d.expiry.span)
			}
			cl, loc, now := c.client, c.loc, c.now()
			return c.call(owner, func(ctx context.Context) tea.Msg {
				res, err := client.Call(ctx, cl, "key approve", func(ctx context.Context) (*v1.ApproveKeyRequestResponse, error) {
					return cl.Access.ApproveKeyRequest(ctx, req)
				})
				return answer(res, err, func(a *v1.ApproveKeyRequestResponse) tea.Msg {
					k := a.GetKey()
					lines := []string{"Approved: key " + output.KeyLabel(k) + " now works for its asker.", "",
						"Role: " + output.Role(d.role) + " on " + orWords(clean(r.GetTenant()), "(removed)"),
						"Expires: " + expiryText(k, now, loc),
						"Masked: " + maskedWord(k.GetMasked())}
					if !k.GetMasked() {
						lines = append(lines, unmaskedWarning)
					}
					return decidedMsg{note: "key request " + clean(r.GetId()) + " approved", lines: append(lines, "",
						"Tell the asker: nopacs key request status finishes the request on their computer. What the key may do: nopacs grant list "+shellArg(k.GetId()))}
				})
			})
		},
	}
}

// refuseCommand is the command that refuses one request, or every pending one,
// as the draft describes it.
func refuseCommand(id, tenant, reason string, all bool) string {
	words := []string{"nopacs key refuse"}
	if all {
		words = append(words, "--all-pending")
		if tenant != "" {
			words = append(words, "--tenant", clean(tenant))
		}
	} else {
		words = append(words, clean(id))
	}
	return strings.Join(append(words, "--reason", shellArg(orWords(reason, "TEXT"))), " ")
}

// checkRefuseReason refuses a reason the server would: it must say something
// and fits in 500 bytes.
func checkRefuseReason(reason string) error {
	switch {
	case reason == "":
		return fault.New(fault.Invalid, "say why: the asker is shown the reason, and it is kept in the audit log")
	case len(reason) > maxRefuseReason:
		return fault.New(fault.Invalid, "the reason is at most 500 bytes")
	}
	return nil
}

// newRefuseRequest asks for the reason one request is refused, then shows a
// summary before anything is sent.
func newRefuseRequest(c *ctx, r *v1.KeyRequest) screen {
	id := r.GetId()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Refuse key request " + clean(id),
		intro: append(requestHeading(r),
			"The asker is shown the reason when they follow the request, and their key file and context are removed. Say why in words they can act on; it is also kept in the audit log."),
		fields:  []formField{{label: lblRequestReason, hint: "why, as the asker is shown it: at most 500 bytes"}},
		verb:    "go on to the summary",
		topic:   topicKeys,
		refusal: true,
	}
	f.cmdOf = func(f formScreen) string { return refuseCommand(id, "", f.value(0), false) }
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		reason := f.value(0)
		if err := checkRefuseReason(reason); err != nil {
			return nil, err
		}
		d := decision{
			heading: "Refuse key request " + clean(id) + ": summary",
			cmd:     func() string { return refuseCommand(id, "", reason, false) },
			lines: func(c *ctx) []string {
				return append([]string{"Nothing is refused yet. Choose Refuse the request to refuse it:", ""}, append(requestHeading(r), "",
					"Reason the asker will be shown: "+clean(reason), "", "A refused request cannot be decided again; the asker has to ask anew.")...)
			},
			yes: "Refuse the request", yesWhat: "refuse now, with this reason", change: "Change the reason",
			send: func(c *ctx, owner int) tea.Cmd {
				return refuseCall(c, owner, &v1.RefuseKeyRequestRequest{Id: id, Reason: reason}, "Refused key request "+clean(id)+".")
			},
		}
		return overForm(f.id, d.summary(c)), nil
	}
	return f
}

// refuseCall refuses what req names and answers with the result's lines; a
// count of one request is worded as the one said, a count of many by itself.
func refuseCall(c *ctx, owner int, req *v1.RefuseKeyRequestRequest, one string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "key refuse", func(ctx context.Context) (*v1.RefuseKeyRequestResponse, error) {
			return cl.Access.RefuseKeyRequest(ctx, req)
		})
		return answer(res, err, func(r *v1.RefuseKeyRequestResponse) tea.Msg {
			text := one
			if req.GetAllPending() {
				text = "Refused " + plural(int(r.GetRefused()), "pending key request") + "."
			}
			return decidedMsg{note: strings.TrimSuffix(text, "."), lines: []string{text, "", "Each asker is shown the reason when they follow their request."}}
		})
	})
}

// newRefuseAllFlow reads the tenants the caller administers, then opens the
// form that refuses every pending request, or those of one tenant.
func newRefuseAllFlow(c *ctx) tea.Cmd {
	return withChoices(c, "", "Refuse every pending key request", refuseCommand("", "", "", true), choiceWant{tenantsFor: v1.Role_ROLE_ADMIN},
		func(c *ctx, set choiceSet) screen { return newRefuseAll(c, set) })
}

// newRefuseAll is the form of the reason and, optionally, the one tenant whose
// requests are refused; the summary it opens says how many will be refused.
func newRefuseAll(c *ctx, set choiceSet) screen {
	items := append([]pickItem{{word: everyTenantWords, desc: "every pending request, whatever tenant it asks on"}}, set.picks[pickTenant]...)
	tenantOf := func(f formScreen) string {
		if t := f.valueOf(lblRequestTenant); t != everyTenantWords {
			return t
		}
		return ""
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Refuse every pending key request",
		intro: []string{
			"Clears a flood of requests: every request still waiting is refused at once, or only those asking on one tenant. Each asker is shown the reason, and their key file and context are removed. A summary says how many before anything is sent.",
		},
		fields: []formField{
			pickerField(lblRequestTenant, "every tenant, or the one whose requests are refused", "tenant", items, everyTenantWords),
			{label: lblRequestReason, hint: "why, as every asker is shown it: at most 500 bytes"},
		},
		verb:    "go on to the summary",
		topic:   topicKeys,
		refusal: true,
	}
	f.cmdOf = func(f formScreen) string { return refuseCommand("", tenantOf(f), f.valueOf(lblRequestReason), true) }
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		reason, tenant := f.valueOf(lblRequestReason), tenantOf(f)
		if err := checkRefuseReason(reason); err != nil {
			return nil, err
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "key requests", func(ctx context.Context) (*v1.ListKeyRequestsResponse, error) {
				return cl.Access.ListKeyRequests(ctx, &v1.ListKeyRequestsRequest{State: v1.KeyRequestState_KEY_REQUEST_STATE_PENDING, Tenant: tenant, PageSize: 1000})
			})
			return answer(res, err, func(r *v1.ListKeyRequestsResponse) tea.Msg {
				n := len(r.GetKeyRequests())
				if n == 0 {
					return failMsg{fault.New(fault.Invalid, "no key request is pending"+forTenant(tenant)+": there is nothing to refuse")}
				}
				return openOverMsg{open: refuseAllDecision(n, r.GetNextPageToken() != "", tenant, reason).summary(c)}
			})
		}), nil
	}
	return f
}

// forTenant words the tenant a refusal is limited to, or nothing.
func forTenant(tenant string) string {
	if tenant == "" {
		return ""
	}
	return " for tenant " + clean(tenant)
}

// refuseAllDecision is the refusal of every pending request as its summary
// shows it, with how many will be refused: at least n when the server has more
// than one page of them.
func refuseAllDecision(n int, more bool, tenant, reason string) decision {
	count := plural(n, "pending key request")
	if more {
		count = "at least " + count
	}
	return decision{
		heading: "Refuse every pending key request: summary",
		cmd:     func() string { return refuseCommand("", tenant, reason, true) },
		lines: func(c *ctx) []string {
			return []string{"Nothing is refused yet. Choose Refuse them all to refuse " + count + forTenant(tenant) + ":", "",
				count + forTenant(tenant) + " will be refused.", "Reason every asker will be shown: " + clean(reason), "",
				"A refused request cannot be decided again; each asker has to ask anew."}
		},
		yes: "Refuse them all", yesWhat: "refuse " + count + " now, with this reason", change: "Change the reason",
		send: func(c *ctx, owner int) tea.Cmd {
			return refuseCall(c, owner, &v1.RefuseKeyRequestRequest{AllPending: true, Tenant: tenant, Reason: reason}, "")
		},
	}
}
