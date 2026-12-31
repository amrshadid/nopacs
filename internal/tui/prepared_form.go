// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/randid"
)

// This file is the forms that prepare, change and remove a prepared patient or
// study. A Study Instance UID a person types is drawn as stars and never
// written into the command beside the form, a note or an error; one the server
// makes is drawn once, on a screen of its own.

// The labels of the fields of the prepared forms.
const (
	lblPrepPatient = "Patient label"
	lblPrepStudy   = "Study label"
	lblPrepUID     = "Study Instance UID"
	lblPrepExpires = "Expires in"
	lblPrepID      = "Type the id"
)

// preparedExpiresHint says what the expiry of a new record takes.
const preparedExpiresHint = "removed if nothing arrives within this long, such as 30d; empty for the tenant's prepared.expire"

// preparedIntro says what preparing is, on the forms that do it.
const preparedIntro = "A prepared record sets labels and ids aside before any file. It is in no catalog, DICOMweb or C-FIND answer until its first file is archived. A series cannot be prepared."

// preparedLabelWarning says what a label must never be.
const preparedLabelWarning = "A label is written into lists, events and webhooks as typed: never a patient's name, identifier or birth date."

// preparedKey is the idempotency key of what a form holds and the expiry that
// goes with it: the same values sent again after a lost answer are the same
// request, expiry and all, and make no second record.
type preparedKey struct {
	sent, key string
	expires   *timestamppb.Timestamp
}

// of returns the key and the expiry of the values, making new ones when the
// values changed.
func (k *preparedKey) of(c *ctx, life string, values ...string) (string, *timestamppb.Timestamp, error) {
	sent := strings.Join(append(values, life), "\x00")
	if sent == k.sent && k.key != "" {
		return k.key, k.expires, nil
	}
	expires, err := preparedExpiresAt(c, life)
	if err != nil {
		return "", nil, err
	}
	k.sent, k.key, k.expires = sent, randid.Base32(10), expires
	return k.key, k.expires, nil
}

// preparedExpiresAt is the time a length typed stands for, counted from now;
// nil when none was typed.
func preparedExpiresAt(c *ctx, life string) (*timestamppb.Timestamp, error) {
	if life == "" {
		return nil, nil
	}
	d, err := settings.ParseDuration(life)
	if err != nil {
		return nil, inField(lblPrepExpires, fault.New(fault.Invalid, err.Error()))
	}
	return timestamppb.New(c.now().Add(d).Truncate(time.Microsecond)), nil
}

// preparedExpiresField is the field of a record's expiry.
func preparedExpiresField(hint string) formField {
	return withKind(kindDuration, formField{label: lblPrepExpires, hint: hint})
}

// newPreparedStudyFlow reads the patients that wait, then opens the form that
// prepares a study, so one of them is picked and not typed again.
func newPreparedStudyFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, tenant, "Prepare a study in "+clean(tenant), "nopacs prepared study create "+clean(tenant), choiceWant{preparedPatients: true},
		func(c *ctx, set choiceSet) screen { return newPreparedStudyForm(c, tenant, set.preparedPatients) })
}

// preparedPatientPicks are the waiting patients as a picker offers them.
func preparedPatientPicks(ps []*v1.PreparedPatient) []pickItem {
	out := make([]pickItem, 0, len(ps))
	for _, p := range ps {
		out = append(out, pickItem{word: p.GetLabel(), desc: "prepared, " + p.GetId()})
	}
	return out
}

// newPreparedStudyForm makes the form that prepares a study. A masked key is
// offered no UID field: the server refuses it a UID of its own.
func newPreparedStudyForm(c *ctx, tenant string, patients []*v1.PreparedPatient) formScreen {
	patient := formField{label: lblPrepPatient, hint: "the patient's label; made with the study when new"}
	if len(patients) > 0 {
		patient = pickerField(lblPrepPatient, "choose a patient that waits, or type another label", "patient", preparedPatientPicks(patients), "")
		patient.pick.typed = func(string) error { return nil }
	}
	fields := []formField{patient, {label: lblPrepStudy, hint: "optional: empty lets the naming rule make it when files arrive"}}
	if !c.acc.maskedKey() {
		fields = append(fields, formField{label: lblPrepUID, hidden: true, hint: "optional: the UID the files will carry, drawn as stars; empty: the server makes one and shows it once"})
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Prepare a study in " + clean(tenant),
		intro:   []string{preparedIntro, preparedLabelWarning},
		fields:  append(fields, preparedExpiresField(preparedExpiresHint)),
		verb:    "prepare", refusal: true, topic: topicPrepared, askLeave: true,
	}
	f.cmdOf = func(f formScreen) string {
		cmd := "nopacs prepared study create " + clean(tenant)
		if p := f.valueOf(lblPrepPatient); p != "" {
			if s := f.valueOf(lblPrepStudy); s != "" {
				p += "/" + s
			}
			cmd += " " + cmdWord(p)
		}
		// The placeholder, never what was typed.
		if f.valueOf(lblPrepUID) != "" {
			cmd += " --study-uid UID"
		}
		if s := f.valueOf(lblPrepExpires); s != "" {
			cmd += " --expires " + cmdWord(s)
		}
		return cmd
	}
	key := &preparedKey{}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		req := &v1.CreatePreparedStudyRequest{Tenant: tenant, PatientLabel: f.valueOf(lblPrepPatient), StudyLabel: f.valueOf(lblPrepStudy),
			StudyInstanceUid: f.valueOf(lblPrepUID)}
		if req.GetPatientLabel() == "" {
			return nil, inField(lblPrepPatient, fault.New(fault.Invalid, "a study is prepared under a patient's label"))
		}
		idem, expires, err := key.of(c, f.valueOf(lblPrepExpires), req.GetPatientLabel(), req.GetStudyLabel(), req.GetStudyInstanceUid())
		if err != nil {
			return nil, err
		}
		req.IdempotencyKey, req.ExpireTime = idem, expires
		cl := c.client
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "prepared study create", func(ctx context.Context) (*v1.CreatePreparedStudyResponse, error) {
				return cl.Prepared.CreatePreparedStudy(ctx, req)
			})
			return answer(res, err, func(r *v1.CreatePreparedStudyResponse) tea.Msg { return preparedMadeMsg{tenant: tenant, res: r} })
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(preparedMadeMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		s := m.res.GetStudy()
		note := "study " + clean(s.GetId()) + " prepared"
		if m.res.GetStudyInstanceUid() == "" {
			id := s.GetId()
			return f, func() tea.Msg { return backMsg{n: 1, reload: true, note: note, seek: id} }, true
		}
		sc := newPreparedUIDScreen(c, m)
		return f, backThen(1, note, push(sc, tea.SetClipboard(m.res.GetStudyInstanceUid()))), true
	}
	return f
}

// preparedMadeMsg is a study just prepared; the UID the server made is in it,
// and in no later answer.
type preparedMadeMsg struct {
	tenant string
	res    *v1.CreatePreparedStudyResponse
}

// preparedUIDScreen shows the UID made for a study just prepared.
type preparedUIDScreen struct {
	detailScreen
}

// newPreparedUIDScreen makes the screen of a UID just made. The UID is drawn
// here and in no other view, and is not part of the command shown beside it.
func newPreparedUIDScreen(c *ctx, m preparedMadeMsg) screen {
	id := m.res.GetStudy().GetId()
	d := detailScreen{base: base{c.newID()}, heading: "Prepared study " + clean(id), ref: &m, topic: topicPrepared, crumbText: "study UID",
		cmd: "nopacs prepared study show " + clean(m.tenant) + " " + clean(id), body: preparedUIDBody}
	return preparedUIDScreen{detailScreen: d}
}

// update lets the detail screen take every key: nothing here changes the
// study.
func (s preparedUIDScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// preparedUIDBody draws the UID first, whole and on lines of its own so a
// person can select it and the smallest terminal shows all of it, then what to
// do with it.
func preparedUIDBody(c *ctx, ref any) []string {
	m, _ := ref.(*preparedMadeMsg)
	if m == nil {
		return nil
	}
	lines := []string{c.st.bold("Study Instance UID")}
	for text := clean(m.res.GetStudyInstanceUid()); text != ""; {
		head := cutAt(text, c.w)
		lines = append(lines, head)
		text = text[len(head):]
	}
	for _, l := range fold("This is the only time the UID is shown. It will not be shown again.", c.w) {
		lines = append(lines, c.st.bad(l))
	}
	s := m.res.GetStudy()
	filed := clean(s.GetPatientLabel()) + "/" + output.PreparedStudyLabel(clean(s.GetStudyLabel()))
	lines = append(lines, "")
	lines = append(lines, hangLines("Filed    ", filed, c.w)...)
	lines = append(lines, hangLines("Ends     ", whenText(c, s.GetExpireTime())+", if nothing arrived", c.w)...)
	lines = append(lines, hangLines("Next     ", "use it at the modality or in the software that writes the files", c.w)...)
	return append(lines, hangLines("Copied   ", "the UID, to the terminal's clipboard where it allows it (OSC 52); otherwise copy it from above", c.w)...)
}

// newPreparedPatientForm makes the form that prepares a patient.
func newPreparedPatientForm(c *ctx, tenant string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Prepare a patient in " + clean(tenant),
		intro: []string{"Preparing a study makes its patient too: prepare a patient alone only to have its id before a study is known.",
			preparedLabelWarning},
		fields: []formField{{label: lblPrepPatient, hint: "the label the patient will have"}, preparedExpiresField(preparedExpiresHint)},
		verb:   "prepare", refusal: true, topic: topicPrepared,
	}
	f.cmdOf = func(f formScreen) string {
		cmd := "nopacs prepared patient create " + clean(tenant)
		if p := f.valueOf(lblPrepPatient); p != "" {
			cmd += " " + cmdWord(p)
		}
		if s := f.valueOf(lblPrepExpires); s != "" {
			cmd += " --expires " + cmdWord(s)
		}
		return cmd
	}
	key := &preparedKey{}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		label := f.valueOf(lblPrepPatient)
		if label == "" {
			return nil, inField(lblPrepPatient, fault.New(fault.Invalid, "give the patient's label"))
		}
		idem, expires, err := key.of(c, f.valueOf(lblPrepExpires), label)
		if err != nil {
			return nil, err
		}
		cl := c.client
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "prepared patient create", func(ctx context.Context) (*v1.CreatePreparedPatientResponse, error) {
				return cl.Prepared.CreatePreparedPatient(ctx, &v1.CreatePreparedPatientRequest{Tenant: tenant, Label: label, ExpireTime: expires, IdempotencyKey: idem})
			})
			return answer(res, err, func(r *v1.CreatePreparedPatientResponse) tea.Msg {
				return actionDoneMsg{note: "patient " + clean(r.GetPatient().GetId()) + " prepared", seek: r.GetPatient().GetId()}
			})
		}), nil
	}
	return f
}

// preparedNoLonger is what is said of a record that no longer waits, which can
// be neither changed nor removed.
func preparedNoLonger(kind, id string, state v1.PreparedState) tea.Cmd {
	return say("prepared " + kind + " " + clean(id) + " is " + output.PreparedState(state) + ": only a waiting one is changed or removed")
}

// changePreparedStudyAsk opens the form that changes a study, or says it no
// longer waits.
func changePreparedStudyAsk(c *ctx, tenant string, s *v1.PreparedStudy) tea.Cmd {
	if s.GetState() != v1.PreparedState_PREPARED_STATE_WAITING {
		return preparedNoLonger("study", s.GetId(), s.GetState())
	}
	return push(newChangePreparedStudy(c, tenant, s), nil)
}

// changePreparedPatientAsk opens the form that changes a patient, or says it
// no longer waits.
func changePreparedPatientAsk(c *ctx, tenant string, p *v1.PreparedPatient) tea.Cmd {
	if p.GetState() != v1.PreparedState_PREPARED_STATE_WAITING {
		return preparedNoLonger("patient", p.GetId(), p.GetState())
	}
	return push(newChangePreparedPatient(c, tenant, p), nil)
}

// preparedChanges is what a change form holds that differs from the record:
// the mask of those fields, and the expiry typed.
func preparedChanges(c *ctx, f formScreen, labelField, was, labelPath string) (*fieldmaskpb.FieldMask, *timestamppb.Timestamp, error) {
	mask := &fieldmaskpb.FieldMask{}
	if label := f.valueOf(labelField); label != was {
		if label == "" {
			return nil, nil, inField(labelField, fault.New(fault.Invalid, "a label is replaced, never taken back"))
		}
		mask.Paths = append(mask.Paths, labelPath)
	}
	expires, err := preparedExpiresAt(c, f.valueOf(lblPrepExpires))
	if err != nil {
		return nil, nil, err
	}
	if expires != nil {
		mask.Paths = append(mask.Paths, "expire_time")
	}
	if len(mask.Paths) == 0 {
		return nil, nil, fault.New(fault.Invalid, "nothing is changed: edit the label or give a new expiry")
	}
	return mask, expires, nil
}

// preparedChangeCommand is the command of a change form as its fields are.
func preparedChangeCommand(kind, tenant, id, labelField, was string) func(f formScreen) string {
	return func(f formScreen) string {
		cmd := "nopacs prepared " + kind + " update " + clean(tenant) + " " + clean(id)
		if label := f.valueOf(labelField); label != was && label != "" {
			cmd += " --label " + cmdWord(label)
		}
		if s := f.valueOf(lblPrepExpires); s != "" {
			cmd += " --expires " + cmdWord(s)
		}
		return cmd
	}
}

// preparedChangeHint says what the expiry of a change takes.
const preparedChangeHint = "empty keeps the expiry; else removed if nothing arrives within this long from now, such as 30d"

// newChangePreparedStudy makes the form that changes a waiting study's label
// or expiry, against the study as it was read.
func newChangePreparedStudy(c *ctx, tenant string, s *v1.PreparedStudy) screen {
	id, was, etag := s.GetId(), s.GetStudyLabel(), s.GetEtag()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Change prepared study " + clean(id),
		intro:   []string{"Its id, Study Instance UID and patient stay: remove it and prepare another for those.", preparedLabelWarning},
		fields: []formField{{label: lblPrepStudy, hint: "the study's label", in: field{}.set(was)},
			preparedExpiresField(preparedChangeHint)},
		verb: "change", refusal: true, topic: topicPrepared, pop: 1,
		cmdOf: preparedChangeCommand("study", tenant, id, lblPrepStudy, was),
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		mask, expires, err := preparedChanges(c, f, lblPrepStudy, was, "study_label")
		if err != nil {
			return nil, err
		}
		req := &v1.UpdatePreparedStudyRequest{Tenant: tenant, Id: id, StudyLabel: f.valueOf(lblPrepStudy), ExpireTime: expires, UpdateMask: mask, Etag: etag}
		cl := c.client
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "prepared study update", func(ctx context.Context) (*v1.UpdatePreparedStudyResponse, error) {
				return cl.Prepared.UpdatePreparedStudy(ctx, req)
			})
			return answer(res, err, func(*v1.UpdatePreparedStudyResponse) tea.Msg {
				return actionDoneMsg{note: "prepared study " + clean(id) + " changed"}
			})
		}), nil
	}
	return f
}

// newChangePreparedPatient makes the form that changes a waiting patient's
// label or expiry, against the patient as it was read.
func newChangePreparedPatient(c *ctx, tenant string, p *v1.PreparedPatient) screen {
	id, was, etag := p.GetId(), p.GetLabel(), p.GetEtag()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Change prepared patient " + clean(id),
		intro:   []string{"Its id stays, and a new label is that of every study waiting under it.", preparedLabelWarning},
		fields: []formField{{label: lblPrepPatient, hint: "the patient's label", in: field{}.set(was)},
			preparedExpiresField(preparedChangeHint)},
		verb: "change", refusal: true, topic: topicPrepared, pop: 1,
		cmdOf: preparedChangeCommand("patient", tenant, id, lblPrepPatient, was),
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		mask, expires, err := preparedChanges(c, f, lblPrepPatient, was, "label")
		if err != nil {
			return nil, err
		}
		req := &v1.UpdatePreparedPatientRequest{Tenant: tenant, Id: id, Label: f.valueOf(lblPrepPatient), ExpireTime: expires, UpdateMask: mask, Etag: etag}
		cl := c.client
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "prepared patient update", func(ctx context.Context) (*v1.UpdatePreparedPatientResponse, error) {
				return cl.Prepared.UpdatePreparedPatient(ctx, req)
			})
			return answer(res, err, func(*v1.UpdatePreparedPatientResponse) tea.Msg {
				return actionDoneMsg{note: "prepared patient " + clean(id) + " changed"}
			})
		}), nil
	}
	return f
}

// removePreparedAsk opens the form that removes a record, or says it no longer
// waits.
func removePreparedAsk(c *ctx, tenant, kind, id string, state v1.PreparedState, pop int) tea.Cmd {
	if state != v1.PreparedState_PREPARED_STATE_WAITING {
		return preparedNoLonger(kind, id, state)
	}
	return push(newRemovePrepared(c, tenant, kind, id, pop), nil)
}

// newRemovePrepared asks for the record's id to be typed and for the reason
// the audit log keeps. pop is how many screens the removal leaves, so the
// screen of a record that is gone is left too.
func newRemovePrepared(c *ctx, tenant, kind, id string, pop int) screen {
	intro := "Its labels and its Study Instance UID are free again, and the patient prepared with it stays. Files that arrive later are named by the naming rule."
	if kind == "patient" {
		intro = "Its label is free again, and files that arrive later are named by the naming rule. A patient under which a study waits is refused: remove the study first."
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Remove prepared " + kind + " " + clean(id),
		intro:   []string{intro},
		fields: []formField{{label: lblPrepID, hint: id},
			{label: lblReason, hint: "why, for the audit log, in words that name no patient"}},
		want: id, confirms: true, verb: "remove", pop: pop, refusal: true, topic: topicPrepared,
	}
	f.cmdOf = func(f formScreen) string {
		cmd := "nopacs prepared " + kind + " remove " + clean(tenant) + " " + clean(id)
		if why := f.valueOf(lblReason); why != "" {
			cmd += " --reason " + cmdWord(why)
		}
		return cmd + " --yes"
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		why, cl := f.valueOf(lblReason), c.client
		if why == "" {
			return nil, inField(lblReason, fault.New(fault.Invalid, "say why, for the audit log"))
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			var err error
			if kind == "study" {
				_, err = client.Call(ctx, cl, "prepared study remove", func(ctx context.Context) (*v1.RemovePreparedStudyResponse, error) {
					return cl.Prepared.RemovePreparedStudy(ctx, &v1.RemovePreparedStudyRequest{Tenant: tenant, Id: id, Reason: why})
				})
			} else {
				_, err = client.Call(ctx, cl, "prepared patient remove", func(ctx context.Context) (*v1.RemovePreparedPatientResponse, error) {
					return cl.Prepared.RemovePreparedPatient(ctx, &v1.RemovePreparedPatientRequest{Tenant: tenant, Id: id, Reason: why})
				})
			}
			if err != nil {
				return failMsg{err}
			}
			return actionDoneMsg{note: "prepared " + kind + " " + clean(id) + " removed"}
		}), nil
	}
	return f
}

// preparedByIDFlow reads the record of an id, then opens its change form: the
// way in when only the id is known.
func preparedByIDFlow(c *ctx, tenant, kind, id string) tea.Cmd {
	want := choiceWant{preparedStudy: id}
	if kind == "patient" {
		want = choiceWant{preparedPatient: id}
	}
	return withChoices(c, tenant, "Change prepared "+kind+" "+clean(id), "nopacs prepared "+kind+" update "+clean(tenant)+" "+clean(id), want,
		func(c *ctx, set choiceSet) screen {
			if kind == "patient" {
				return newChangePreparedPatient(c, tenant, set.preparedPatient)
			}
			return newChangePreparedStudy(c, tenant, set.preparedStudy)
		})
}

// readPrepared reads the prepared records a form asks for.
func readPrepared(ctx context.Context, cl *client.Client, tenant string, want choiceWant, set *choiceSet) error {
	if want.preparedPatients {
		token := ""
		for range choicePages {
			res, err := client.Call(ctx, cl, "prepared patient list", func(ctx context.Context) (*v1.ListPreparedPatientsResponse, error) {
				return cl.Prepared.ListPreparedPatients(ctx, &v1.ListPreparedPatientsRequest{Tenant: tenant, State: v1.PreparedState_PREPARED_STATE_WAITING, PageSize: pageSize, PageToken: token})
			})
			if err != nil {
				return err
			}
			set.preparedPatients = append(set.preparedPatients, res.GetPatients()...)
			if token = res.GetNextPageToken(); token == "" {
				break
			}
		}
	}
	if id := want.preparedStudy; id != "" {
		res, err := client.Call(ctx, cl, "prepared study show", func(ctx context.Context) (*v1.GetPreparedStudyResponse, error) {
			return cl.Prepared.GetPreparedStudy(ctx, &v1.GetPreparedStudyRequest{Tenant: tenant, Id: id})
		})
		if err != nil {
			return err
		}
		set.preparedStudy = res.GetStudy()
	}
	if id := want.preparedPatient; id != "" {
		res, err := client.Call(ctx, cl, "prepared patient show", func(ctx context.Context) (*v1.GetPreparedPatientResponse, error) {
			return cl.Prepared.GetPreparedPatient(ctx, &v1.GetPreparedPatientRequest{Tenant: tenant, Id: id})
		})
		if err != nil {
			return err
		}
		set.preparedPatient = res.GetPatient()
	}
	return nil
}
