package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is sending from the program: S on a subject, a session or a scan
// (in the catalog or a search's results) picks one of the tenant's senders and
// makes a send job, then shows the job, live; the rows marked in the catalog
// may go in the same step, one job each.

// sendActions is the key that sends what a row stands for, offered to an
// operator on the tenant who is not a masked key: what leaves the archive,
// and for whom, is a person's choice, and the server refuses a masked key a
// send job. S, since s sorts the catalog's lists.
func sendActions(c *ctx, tenant string, ref func(any) []string) []action {
	if !c.acc.onTenantPlain(tenant, v1.Role_ROLE_OPERATOR) {
		return nil
	}
	return []action{{key: "S", help: "send", needsRow: true, plain: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
		path := ref(r)
		if len(path) == 0 {
			return nil
		}
		return newSendFlow(c, tenant, path)
	}}}
}

// searchRef is the labels a search result row stands for.
func searchRef(r any) []string {
	switch s := r.(type) {
	case *v1.Subject:
		return []string{s.GetLabel()}
	case *v1.Session:
		return []string{s.GetSubjectLabel(), s.GetLabel()}
	case *v1.Scan:
		return []string{s.GetSubjectLabel(), s.GetSessionLabel(), s.GetLabel()}
	}
	return nil
}

// sendCommand is the command that sends the same.
func sendCommand(tenant, sender, path string) string {
	if sender == "" {
		sender = "S"
	}
	return "nopacs job create " + clean(tenant) + " --sender " + clean(sender) + " " + clean(path) + " --wait"
}

// newSendFlow reads the tenant's senders, then opens the form that sends path.
func newSendFlow(c *ctx, tenant string, path []string) tea.Cmd {
	target := strings.Join(path, "/")
	return withChoices(c, tenant, "Send "+clean(target), sendCommand(tenant, "", target), choiceWant{senders: true}, func(c *ctx, set choiceSet) screen {
		return newSendForm(c, tenant, target, set)
	})
}

// sentMsg is the answer of the jobs a send made, in the order of their
// targets.
type sentMsg struct {
	sender string
	jobs   []string
}

// newSendForm asks which sender to send a target to, and whether the rows
// marked in the catalog go too. The answer opens the job, live, or the jobs of
// the sender when there are several.
func newSendForm(c *ctx, tenant, target string, set choiceSet) screen {
	marked := c.marked.marked(tenant)
	fields := []formField{choiceOr("Sender", set.senders, 0, "the tenant has no sender: add one on the nodes screen (N, then a)")}
	if others := othersMarked(c, tenant, target); others > 0 {
		fields = append(fields, markedChoice(others, "one job each"))
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Send " + clean(target),
		intro: []string{
			"A send job sends what " + clean(target) + " holds now to the sender's peer; what is archived into it later is sent by a new job.",
			"A sender that is switched off keeps its jobs queued until it is switched on. Only instances archived de-identified are sent, unless the sender allows identified ones.",
		},
		fields:  fields,
		verb:    "send",
		refusal: true,
		cmd:     sendCommand(tenant, "", target),
		topic:   topicJobs,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if len(set.senders) == 0 {
			return nil, fault.New(fault.Precondition, "the tenant has no sender: add one first")
		}
		targets := []string{target}
		if markedWanted(f) {
			for _, m := range marked {
				if m != target {
					targets = append(targets, m)
				}
			}
		}
		return createSendJobs(c, f.id, tenant, f.valueOf("Sender"), targets), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		sent, ok := msg.(sentMsg)
		if !ok {
			return f, nil, false
		}
		if len(sent.jobs) == 1 {
			js, cmd := newJobDetail(c, tenant, sent.jobs[0])
			return f, tea.Batch(func() tea.Msg { return replaceMsg{s: js, cmd: cmd} }, say("job "+sent.jobs[0]+" sends "+clean(target)+" to "+clean(sent.sender))), true
		}
		ls, cmd := newJobListOf(c, tenant, sent.sender)
		return f, tea.Batch(func() tea.Msg { return replaceMsg{s: ls, cmd: cmd} }, say(plural(len(sent.jobs), "job")+" send to "+clean(sent.sender))), true
	}
	return f
}

// createSendJobs makes one send job per target, in order, and stops at the
// first refusal: the jobs made before it stay, and the answer lists them, the
// target refused and the ones not tried (partialMsg).
func createSendJobs(c *ctx, owner int, tenant, sender string, targets []string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		var jobs []string
		for i, t := range targets {
			parts := strings.SplitN(t, "/", 3)
			sj := &v1.SendJob{Sender: sender, SubjectLabel: parts[0]}
			if len(parts) > 1 {
				sj.SessionLabel = parts[1]
			}
			if len(parts) > 2 {
				sj.ScanLabel = parts[2]
			}
			res, err := client.Call(ctx, cl, "job create", func(ctx context.Context) (*v1.CreateJobResponse, error) {
				return cl.Jobs.CreateJob(ctx, &v1.CreateJobRequest{Tenant: tenant, Kind: &v1.CreateJobRequest_Send{Send: sj}})
			})
			if err != nil {
				if len(jobs) > 0 {
					return partialOf(tenant, "send jobs to "+clean(sender), targets, jobs, i, refusalLine(err))
				}
				return failMsg{err}
			}
			jobs = append(jobs, res.GetJob().GetId())
		}
		return sentMsg{sender: sender, jobs: jobs}
	})
}
