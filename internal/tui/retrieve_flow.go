// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// This file is pulling studies in from a node: a form for the node, the
// studies, whether to check each instance, and why, and then the job it makes,
// opened live. The studies come from the rows marked in a query's table, or
// are typed here; their UIDs are the node's own (original) ones, which the
// server keeps sealed until the job ends and never answers.

// The labels of the retrieve form's fields.
const (
	lblRNode   = "Node"
	lblRMarked = "Studies"
	lblRTyped  = "More study UIDs"
	lblRVerify = "Verify instances"
	lblRReason = "Reason"
	lblRPatLbl = "Patient label"
	lblRStuLbl = "Study label"
)

// maxRetrieveStudies is the most studies one retrieve names.
const maxRetrieveStudies = 1000

// retrieveCommand is the command that pulls the same.
func retrieveCommand(tenant, node string) string {
	return "nopacs node retrieve " + clean(tenant) + " " + orWords(clean(node), "NODE") + " --study UID --reason TEXT [--patient-label LABEL [--study-label LABEL]] [--verify-instances]"
}

// newRetrieveFlow reads the tenant's nodes, then opens the form that pulls
// studies in; uids are the studies marked in a query, none when it is opened
// from a node.
func newRetrieveFlow(c *ctx, tenant, first string, uids []string) tea.Cmd {
	return withChoices(c, tenant, "Pull studies into "+clean(tenant), retrieveCommand(tenant, first), choiceWant{nodes: true},
		func(c *ctx, set choiceSet) screen { return newRetrieveForm(c, tenant, first, uids, set) })
}

// studiesWords says how many studies.
func studiesWords(n int) string {
	if n == 1 {
		return "1 study"
	}
	return strconv.Itoa(n) + " studies"
}

// typedUIDs reads the UIDs typed in a field, separated by commas or spaces.
func typedUIDs(text string) ([]string, error) {
	if err := checkUIDs(text); err != nil {
		return nil, err
	}
	return strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }), nil
}

// retrieveStartedMsg is the answer of a retrieve job made.
type retrieveStartedMsg struct {
	job, node string
	studyUIDs int64
	labeled   bool
}

// retrieveLabels returns the labels the form gives its one study, none when
// both fields are empty.
func retrieveLabels(f formScreen, studyUIDs []string) ([]*v1.StudyLabels, error) {
	patient, study := f.valueOf(lblRPatLbl), f.valueOf(lblRStuLbl)
	switch {
	case patient == "" && study == "":
		return nil, nil
	case patient == "":
		return nil, fault.New(fault.Invalid, "a study's label is one of its patient's: give the patient label with it")
	case len(studyUIDs) != 1:
		return nil, fault.New(fault.Invalid, "the labels are of one study: pull it by itself, or give each study its labels in a file with nopacs node retrieve --labels")
	}
	if err := tenant.CheckGivenLabels([]tenant.GivenLabels{{StudyUID: studyUIDs[0], Patient: patient, Study: study}},
		func(_ int, field string) string {
			return map[string]string{tenant.GivenLabelsPatient: lblRPatLbl, tenant.GivenLabelsStudy: lblRStuLbl}[field]
		}); err != nil {
		return nil, err
	}
	return []*v1.StudyLabels{{StudyInstanceUid: studyUIDs[0], PatientLabel: patient, StudyLabel: study}}, nil
}

// newRetrieveForm asks which node, which studies (the marked ones and any
// typed), whether to check each study instance by instance, and why. The
// answer opens the job, live, over the form's place, so going back lands on the
// screen the form was opened from.
func newRetrieveForm(c *ctx, tenant, first string, uids []string, set choiceSet) screen {
	fields := []formField{nodePickField(lblRNode, set, first)}
	if len(uids) > 0 {
		fields = append(fields, formField{label: lblRMarked, choices: []string{studiesWords(len(uids)) + " marked in the query"},
			hint: "their UIDs are the node's own: sent to the server and kept sealed there until the job ends"})
	}
	fields = append(fields,
		formField{label: lblRTyped, hint: "optional: Study Instance UIDs as the node holds them, separated by commas or spaces", kind: kindUIDs},
		formField{label: lblRVerify, choices: []string{"no", "yes"}, hint: "yes: ask the node for each study's instances and list those the catalog lacks, by archived UID"},
		formField{label: lblRPatLbl, hint: "optional, for one study: archive it under this patient label instead of the naming rule's; never a name, an id or a date of the patient"},
		formField{label: lblRStuLbl, hint: "optional: the study's label, with the patient's; a file of labels, for at most 200 studies, is given with nopacs node retrieve --labels"},
		formField{label: lblRReason, hint: "why, in your own words: kept with the job and in the audit log"})
	f := formScreen{
		base:    base{c.newID()},
		heading: "Pull studies into " + clean(tenant),
		intro: append([]string{
			"This makes a job that pulls whole studies in from the node, one at a time per association, through the receiver the node names: routing, de-identification, quarantine and checksums apply as to any arrival. Each study waits until its files have been received, then what arrived is counted.",
			"The job is never retried (its original UIDs are deleted when it ends): ask again with a new one. Its report says, study by study, what the node sent, what arrived and what differs.",
		}, missingNode(set, first)...),
		fields:  fields,
		verb:    "pull",
		refusal: true,
		cmd:     retrieveCommand(tenant, first),
		topic:   topicRetrieve,
	}
	f.cmdOf = func(f formScreen) string { return retrieveCommand(tenant, f.valueOf(lblRNode)) }
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if len(set.nodes) == 0 {
			return nil, fault.New(fault.Precondition, "the tenant has no node: add one first")
		}
		typed, err := typedUIDs(f.valueOf(lblRTyped))
		if err != nil {
			return nil, err
		}
		studyUIDs := slices.Clone(uids)
		for _, u := range typed {
			if !slices.Contains(studyUIDs, u) {
				studyUIDs = append(studyUIDs, u)
			}
		}
		switch {
		case len(studyUIDs) == 0:
			return nil, fault.New(fault.Invalid, "name at least one study: mark rows in a query and choose retrieve, or type Study Instance UIDs")
		case len(studyUIDs) > maxRetrieveStudies:
			return nil, fault.New(fault.Invalid, "a retrieve names at most 1000 studies")
		case f.valueOf(lblRReason) == "":
			return nil, fault.New(fault.Invalid, "say why, in words for whoever reads the record later")
		}
		labels, err := retrieveLabels(f, studyUIDs)
		if err != nil {
			return nil, err
		}
		node, err := pickedNode(f, lblRNode)
		if err != nil {
			return nil, err
		}
		req := &v1.RetrieveRequest{Tenant: tenant, Node: node, StudyInstanceUids: studyUIDs,
			VerifyInstances: f.valueOf(lblRVerify) == "yes", Reason: f.valueOf(lblRReason), Labels: labels}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "retrieve", func(ctx context.Context) (*v1.RetrieveResponse, error) {
				return cl.Nodes.Retrieve(ctx, req)
			})
			return answer(res, err, func(r *v1.RetrieveResponse) tea.Msg {
				return retrieveStartedMsg{job: r.GetJob().GetId(), node: req.GetNode(), studyUIDs: r.GetStudies(), labeled: r.GetLabeled() > 0}
			})
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(retrieveStartedMsg)
		if !ok {
			return f, nil, false
		}
		js, cmd := newJobDetail(c, tenant, m.job)
		note := "job " + m.job + " pulls " + studiesWords(int(m.studyUIDs)) + " from node " + clean(m.node) + "; choose report to see it"
		if m.labeled {
			note += "; its label waits, if the study does not arrive, until it expires"
		}
		return f, tea.Batch(func() tea.Msg { return replaceMsg{s: js, cmd: cmd} }, say(note)), true
	}
	return f
}
