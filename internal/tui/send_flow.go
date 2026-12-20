// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is sending from the program: S on a patient, a study or a series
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
		return newSendFlowInfo(c, tenant, path, infoOf(r))
	}}}
}

// searchRef is the labels a search result row stands for.
func searchRef(r any) []string {
	switch s := r.(type) {
	case *v1.Patient:
		return []string{s.GetLabel()}
	case *v1.Study:
		return []string{s.GetPatientLabel(), s.GetLabel()}
	case *v1.Series:
		return []string{s.GetPatientLabel(), s.GetStudyLabel(), s.GetLabel()}
	case *v1.SearchInstance:
		return []string{s.GetPatientLabel(), s.GetStudyLabel(), s.GetSeriesLabel(), s.GetSopInstanceUid()}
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
	return newSendFlowInfo(c, tenant, path, refInfo{})
}

// newSendFlowInfo is newSendFlow for a row whose counts are known, so the
// summary the form opens with says how much will be sent.
func newSendFlowInfo(c *ctx, tenant string, path []string, info refInfo) tea.Cmd {
	target := strings.Join(path, "/")
	return withChoices(c, tenant, "Send "+clean(target), sendCommand(tenant, "", target), choiceWant{senders: true, resolveMarks: true}, func(c *ctx, set choiceSet) screen {
		return newSendForm(c, tenant, target, info, set)
	})
}

// newSelectionSend opens the send of the tenant's selection, one job for each
// reference. A send job names a patient, a study or a series, so a selection
// that names an instance is refused here, with what to do, rather than sent as
// something it is not. A selection that leaves a part out is written as the
// references that remain, down to series; one that leaves an instance out
// would need a job per instance, which a send does not take.
func newSelectionSend(c *ctx, tenant string) tea.Cmd {
	refs := c.marked.marked(tenant)
	switch {
	case len(refs) == 0:
		return say("nothing is selected: space marks a row of the catalog")
	case slices.ContainsFunc(c.marked.excludedRefs(tenant), func(r string) bool { return strings.Count(r, "/") >= 3 }):
		return say("the selection leaves an instance out of a series, which a send cannot say: take it again (d on the selection), or leave out the whole series")
	case !c.marked.withoutInstances(tenant):
		return say("a send takes patients, studies and series: the selection names an instance (d takes it out)")
	}
	return withChoices(c, tenant, "Send the selection of "+clean(tenant), sendCommand(tenant, "", "REF"), choiceWant{senders: true, resolveMarks: true}, func(c *ctx, set choiceSet) screen {
		return newSendFormOf(c, tenant, "", refInfo{}, set, true)
	})
}

// sendSummary is what a send will send, counted by this program from the rows
// the references were marked on: the heading, and the lines the plan panel
// draws. A reference opened by name has no count here.
func sendSummary(c *ctx, tenant string, targets []string, info refInfo, fromSelection bool) []string {
	var instances, bytes int64
	unknown := 0
	for _, t := range targets {
		known := refInfo{}
		switch {
		case fromSelection || len(targets) > 1:
			for _, e := range c.marked.entries {
				if !e.excluded && e.ref == t && c.marked.tenant == tenant {
					known = refInfo{e.instances, e.bytes, e.known}
				}
			}
		default:
			known = info
		}
		if known.known {
			instances += known.instances
			bytes += known.bytes
		} else {
			unknown++
		}
	}
	v := planView{heading: "What will be sent", counts: []planCount{{"References", int64(len(targets)), ""}}, computedHere: true}
	if unknown < len(targets) {
		v.counts = append(v.counts, planCount{"Instances", instances, "instances"})
		v.bytes, v.hasBytes = bytes, true
	}
	if unknown > 0 {
		v.notes = append(v.notes, plural(unknown, "reference")+" opened by name: no count is known here, and the job counts when it runs.")
	}
	v.notes = append(v.notes, "Only instances archived de-identified are sent, unless the sender is marked allows identified in the list.")
	return planLines(c.st, v, max(c.w-4, 30))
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
func newSendForm(c *ctx, tenant, target string, info refInfo, set choiceSet) screen {
	return newSendFormOf(c, tenant, target, info, set, false)
}

// newSendFormOf is newSendForm for one target, or, when fromSelection, for the
// references of the selection. It opens on the summary of what will be sent
// and the sender to pick, with what each sender is.
func newSendFormOf(c *ctx, tenant, target string, info refInfo, set choiceSet, fromSelection bool) screen {
	targetsOf := func(f formScreen) []string {
		if fromSelection {
			return c.marked.marked(tenant)
		}
		targets := []string{target}
		if f.index(lblMarkedToo) >= 0 && markedWanted(f) {
			for _, m := range c.marked.marked(tenant) {
				if m != target {
					targets = append(targets, m)
				}
			}
		}
		return targets
	}
	fields := []formField{pickerField("Sender", "the tenant's sender to send to: its kind and whether it takes identified data are listed; none yet: add one on the nodes screen (choose nodes, then a)",
		"sender", set.picks[pickSender], "")}
	if others := othersMarked(c, tenant, target); others > 0 && !fromSelection {
		fields = append(fields, markedChoice(others, "one job each"))
	}
	heading := "Send " + clean(target)
	if fromSelection {
		heading = "Send the selection of " + clean(tenant)
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: heading,
		fields:  fields,
		verb:    "send",
		refusal: true,
		topic:   topicJobs,
	}
	f.intro = append(sendSummary(c, tenant, targetsOf(f), info, fromSelection),
		"", "A send job sends what each reference holds now to the sender's peer; what is archived into it later is sent by a new job.",
		"A sender that is switched off keeps its jobs queued until it is switched on.")
	f.cmdOf = func(f formScreen) string {
		targets := targetsOf(f)
		cmd := sendCommand(tenant, f.valueOf("Sender"), orWords(strings.Join(targets[:min(len(targets), 1)], ""), "REF"))
		if len(targets) > 1 {
			cmd += "   (once for each of " + plural(len(targets), "reference") + ")"
		}
		return cmd
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if len(set.senders) == 0 {
			return nil, fault.New(fault.Precondition, "the tenant has no sender: add one first")
		}
		if f.valueOf("Sender") == "" {
			return nil, fault.New(fault.Invalid, "pick the sender: enter on it opens the list")
		}
		return createSendJobs(c, f.id, tenant, f.valueOf("Sender"), targetsOf(f)), nil
	}
	what := target
	if fromSelection {
		what = "the selection"
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		sent, ok := msg.(sentMsg)
		if !ok {
			return f, nil, false
		}
		if len(sent.jobs) == 1 {
			js, cmd := newJobDetail(c, tenant, sent.jobs[0])
			return f, tea.Batch(func() tea.Msg { return replaceMsg{s: js, cmd: cmd} }, say("job "+sent.jobs[0]+" sends "+clean(what)+" to "+clean(sent.sender))), true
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
			sj := &v1.SendJob{Sender: sender, PatientLabel: parts[0]}
			if len(parts) > 1 {
				sj.StudyLabel = parts[1]
			}
			if len(parts) > 2 {
				sj.SeriesLabel = parts[2]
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
