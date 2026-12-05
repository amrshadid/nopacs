// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the trial of a profile version over what a receiver last
// received. The server records the trial, and only a version tried with no
// file it would hold may be given to the receiver without a force reason, so
// the trial is the step a change of the receiver's profile waits for.

// lblTrialProfile and lblTrialVersion label the trial form's two fields.
const (
	lblTrialProfile = "Profile"
	lblTrialVersion = "Version"
)

// receiverTrialMsg is the answer of a trial over a receiver's last receptions.
type receiverTrialMsg struct {
	receiver string
	res      *v1.TryReceiverProfileResponse
}

// receiverTrialCommand is the command that runs the same trial.
func receiverTrialCommand(tenant, receiver string) string {
	return "nopacs receiver try-profile " + clean(tenant) + " " + clean(receiver) + " --profile P@N"
}

// newReceiverTrialFlow reads the tenant's profiles, then opens the form that
// chooses the version to try over a receiver.
func newReceiverTrialFlow(c *ctx, tenant string, rc *v1.Receiver) tea.Cmd {
	return withChoicesThen(c, tenant, "Try a profile on "+clean(rc.GetName()), receiverTrialCommand(tenant, rc.GetName()),
		choiceWant{profiles: true}, nil, func(c *ctx, set choiceSet) (screen, tea.Cmd) {
			return newReceiverTrialForm(c, tenant, rc, set).startReads(c)
		})
}

// newReceiverTrialForm asks which profile version to try. It starts on the
// version the receiver already runs, so a person trying the next one moves the
// choice or types its number; the server runs the version over the first
// archived file of each series of the receiver's newest studies and stores
// nothing but the record of the trial.
func newReceiverTrialForm(c *ctx, tenant string, rc *v1.Receiver, set choiceSet) formScreen {
	current := rc.GetProfile().GetName()
	var names []pickItem
	for _, p := range set.profiles {
		name, _, _ := strings.Cut(p, "@")
		names = append(names, pickItem{word: name})
	}
	profileField := pickerField(lblTrialProfile, "the profile to try", "profile", names, current)
	if len(names) == 0 {
		profileField = emptyChoice(lblTrialProfile, "the tenant has no profile: make one first (choose profiles on the tenant)")
	}
	versionField := pickerField(lblTrialVersion, "the version to try, newest first", "profile version", nil, "")
	versionField.pick.parent, versionField.pick.read = lblTrialProfile, profileVersionsOf(tenant)
	f := formScreen{
		base:    base{c.newID()},
		heading: "Try a profile on " + clean(rc.GetName()),
		intro: []string{
			"The version is run over the first archived file of each series of the receiver's newest studies, as a re-run's preview runs it. Nothing changes, and no value of any file is shown.",
			"The server records the trial: the receiver may then be pointed at the version without a force reason only when no file of the trial would be held.",
		},
		fields: []formField{
			profileField, versionField,
		},
		verb:    "try",
		refusal: true,
		cmd:     receiverTrialCommand(tenant, rc.GetName()),
		topic:   topicReceivers,
	}
	cl := c.client
	name := rc.GetName()
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if len(set.profiles) == 0 {
			return nil, fault.New(fault.Precondition, "the tenant has no profile to try")
		}
		ref, err := profileRef(f.valueOf(lblTrialProfile))
		if err != nil {
			return nil, err
		}
		if v := f.valueOf(lblTrialVersion); v != "" {
			if ref.Version, err = wholeIn(v, "the version", 1, 1<<20); err != nil {
				return nil, err
			}
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "receiver try-profile", func(ctx context.Context) (*v1.TryReceiverProfileResponse, error) {
				return cl.Receivers.TryReceiverProfile(ctx, &v1.TryReceiverProfileRequest{Tenant: tenant, Receiver: name, Profile: ref.Name, ProfileVersion: ref.Version})
			})
			return answer(res, err, func(r *v1.TryReceiverProfileResponse) tea.Msg { return receiverTrialMsg{receiver: name, res: r} })
		}), nil
	}
	f.result = func(c *ctx, _ formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(receiverTrialMsg)
		if !ok {
			return nil, nil, false
		}
		d := detailScreen{base: base{c.newID()}, heading: "Trial of " + clean(m.res.GetProfile()) + "@" + itoa(int64(m.res.GetProfileVersion())) + " on " + clean(name),
			ref: m, panels: receiverTrialPanels, cmd: receiverTrialCommand(tenant, name), topic: topicReceivers}
		return d, nil, true
	}
	return f
}

// receiverTrialPanels are what a trial found: the counts, the elements it
// changes and why files would be held.
var receiverTrialPanels = func(c *ctx, ref any) []panelSpec {
	m, _ := ref.(receiverTrialMsg)
	r := m.res
	verdict := "no file would be held: the receiver may be pointed at this version (e on the receiver)"
	switch {
	case r.GetFiles() == 0:
		verdict = "no file was read: the receiver has received nothing to try it on, so the version is not yet shown safe"
	case r.GetHeld() > 0:
		verdict = "files would be held: a change needs a force reason (e on the receiver, Force reason)"
	}
	panels := []panelSpec{
		rowsPanel(c, "Trial", []pair{
			{"Profile", r.GetProfile() + "@" + strconv.Itoa(int(r.GetProfileVersion()))},
			{"Tried", whenText(c, r.GetTried())},
			{"Studies read", num(r.GetStudies())},
			{"Files read", num(r.GetFiles())},
			{"Would change", num(r.GetChanged())},
			{"Would hold", num(r.GetHeld())},
			{"Unchanged", num(r.GetUnchanged())},
			{"Not judged", num(r.GetSkipped())},
			{"Result", verdict},
		}),
	}
	elems := make([]pair, 0, len(r.GetElements()))
	for _, e := range r.GetElements() {
		elems = append(elems, pair{e.GetTag() + " " + e.GetAction(), num(e.GetFiles()) + " file(s)"})
	}
	if p := rowsPanel(c, "Elements it changes", elems); len(elems) > 0 {
		p.wide = true
		panels = append(panels, p)
	}
	holds := make([]pair, 0, len(r.GetHolds()))
	for _, h := range r.GetHolds() {
		holds = append(holds, pair{h.GetReason(), num(h.GetFiles()) + " file(s)"})
	}
	if p := rowsPanel(c, "Held for", holds); len(holds) > 0 {
		p.wide = true
		panels = append(panels, p)
	}
	return panels
}

// trialRefusalPointer leads a refusal of a receiver's profile change that
// names a trial, so the person reads where the trial is made before the
// server's longer words, which a narrow screen wraps.
// The edit form opens from the nodes list as well as from the receiver's
// screen, so it names the receiver's screen, where t is, not the way back.
const trialRefusalPointer = "Try the version first (open the receiver's screen, then t). "

// pointsToTrial puts the pointer before a refusal of a profile change that is
// about a trial that was not made or found files it would hold.
func pointsToTrial(refusal string) string {
	low := strings.ToLower(refusal)
	if strings.Contains(low, "tried") || strings.Contains(low, "trial") {
		return trialRefusalPointer + refusal
	}
	return refusal
}
