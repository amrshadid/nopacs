// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"slices"
	"sort"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds what is done with a held file besides the plain release
// and reject: a release that names the storage, the profile version or the
// receiver in place of the routing's, the file's header as received, a try
// of a profile version over the file, and a replace of the archived instance
// by it.

// The words of a release's choices that keep what the routing would choose.
const (
	originReceiver  = "the one it came to"
	lblReason       = "Reason"
	lblReleaseStore = "Storage"
	lblReleaseProf  = "Profile"
	lblReleaseVers  = "Version"
	lblReleaseRecv  = "Receiver"
	lblReleaseFace  = "Face"
)

// releaseFaceWords are the choices for a file held because its face could not
// be removed: checked again like any release, or archived with its face.
var releaseFaceWords = []string{"try to remove it again", "keep it: archive as it came"}

// newReleaseFlow reads the tenant's storages, profile versions and receivers,
// then opens the release form of a held file.
func newReleaseFlow(c *ctx, tenant string, f *v1.QuarantinedFile) tea.Cmd {
	return withChoices(c, tenant, "Release "+clean(f.GetId()), "nopacs quarantine release "+clean(tenant)+" "+clean(f.GetId())+" --reason TEXT",
		choiceWant{storages: true, profiles: c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN), receivers: true}, func(c *ctx, set choiceSet) screen {
			return newReleaseForm(c, tenant, f, set)
		})
}

// newReleaseForm asks why a file is released and, when it should not go as
// the routing says, which storage, profile version or receiver it goes by. A
// file held as unrouted starts on the first storage, since a person decides
// where it goes; a profile version is offered to an admin only, as the server
// asks.
func newReleaseForm(c *ctx, tenant string, file *v1.QuarantinedFile, set choiceSet) screen {
	id := file.GetId()
	// Only the online tier's primary storages may be named, and a file held as
	// unrouted has no storage the routing would choose, so one starts picked.
	var stores []pickItem
	for _, it := range set.picks[pickStorage] {
		if slices.Contains(set.storages, it.word) {
			stores = append(stores, it)
		}
	}
	preset := ""
	if file.GetReason() == v1.QuarantineReason_QUARANTINE_REASON_UNROUTED && len(stores) > 0 {
		preset = stores[0].word
	}
	var recvs []pickItem
	for _, it := range set.picks[pickReceiver] {
		if it.word != file.GetReceiver() && slices.Contains(set.receivers, it.word) {
			recvs = append(recvs, it)
		}
	}
	// The reason is last: a text field sends on enter, where a picker opens.
	fields := []formField{
		unpicked(pickerField(lblReleaseStore, "empty: the one the routing chooses", "storage", stores, preset), preset),
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN) {
		pf, vf := versionFields(tenant, set, lblReleaseProf, lblReleaseVers, "", 0)
		pf = unpicked(pf, "")
		pf.hint = "empty: the one its route or receiver names"
		fields = append(fields, pf, vf)
	}
	fields = append(fields, unpicked(pickerField(lblReleaseRecv, "empty: the one it came to ("+orWords(clean(file.GetReceiver()), "removed")+")", "receiver", recvs, ""), ""))
	why, more := "optional: why it is released, kept with its record", ""
	// Archiving a face is the choice of who may turn defacing off, an admin of
	// the installation whose key is not masked; the server refuses any other.
	if file.GetReason() == v1.QuarantineReason_QUARANTINE_REASON_DEFACE_FAILED && mayMark(c) {
		fields = append(fields, formField{label: lblReleaseFace, choices: releaseFaceWords, hint: "keeping it archives a person's face; audited, and it needs a reason"})
		why, more = "why it is released, kept with its record; required to keep the face", " [--undefaced]"
	}
	fields = append(fields, formField{label: lblReason, hint: why})
	f := formScreen{
		base:    base{c.newID()},
		heading: "Release " + clean(id),
		intro: []string{
			"The file is received again and checked as it was the first time: " + quarantineWhy(file.GetReason()),
			"A file held as unrouted is released naming a storage; one a profile could not process, through a fixed profile version (an admin's choice). Leave a choice empty to go as the routing says.",
		},
		fields:  fields,
		verb:    "release",
		pop:     2,
		refusal: true,
		cmd:     "nopacs quarantine release " + clean(tenant) + " " + clean(id) + " [--storage S] [--profile P@N] [--receiver R]" + more + " [--reason TEXT]",
		topic:   topicQuarantine,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		req := &v1.ReleaseQuarantinedFileRequest{Tenant: tenant, Id: id, Reason: f.valueOf(lblReason), Storage: f.valueOf(lblReleaseStore),
			ReleaseUndefaced: f.index(lblReleaseFace) >= 0 && f.valueOf(lblReleaseFace) == releaseFaceWords[1]}
		if req.GetReleaseUndefaced() && req.GetReason() == "" {
			return nil, fault.New(fault.Invalid, "say why the file is archived with its face")
		}
		if f.valueOf(lblReleaseProf) != "" {
			ref, err := versionOf(f, lblReleaseProf, lblReleaseVers)
			if err != nil {
				return nil, err
			}
			p := ref.Name
			if ref.Version > 0 {
				p = versionWord(ref.Name, ref.Version)
			} else if i := slices.IndexFunc(set.profiles, func(w string) bool { n, _ := splitProfile(w); return n == ref.Name }); i >= 0 {
				p = set.profiles[i]
			}
			rc := &v1.Receiver{}
			if err := setDeid(rc, p); err != nil {
				return nil, err
			}
			req.Profile = rc.GetProfile()
		}
		if r := f.valueOf(lblReleaseRecv); r != "" {
			req.Receiver = r
		} else if file.GetReceiver() == "" {
			return nil, fault.New(fault.Invalid, "the receiver it came to was removed: choose one it runs by")
		}
		return releaseFile(c, f.id, req), nil
	}
	return f
}

// unpicked leaves a picker with nothing picked when no word was preset: a
// release with one storage, profile or receiver to name must still go as the
// routing says unless a person names it.
func unpicked(f formField, preset string) formField {
	if preset == "" {
		f.sel = -1
	}
	return f
}

// heldFileActions are the keys of a held file's screen besides its two
// decisions: its header, a try of a profile over it, and a replace. A held
// file is the sender's original: its header, even without values, and a try
// over it (which answers one question about each value per run) are refused
// a masked key, so neither is offered to one.
func heldFileActions(tenant string) []action {
	return []action{
		{key: "H", help: "header", group: "Look", need: v1.Role_ROLE_OPERATOR, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			f, _ := ref.(*v1.QuarantinedFile)
			s, cmd := newHeldHeader(c, tenant, f.GetId(), false)
			return push(s, cmd)
		}},
		{key: "T", help: "try a profile", group: "Look", need: v1.Role_ROLE_OPERATOR, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			f, _ := ref.(*v1.QuarantinedFile)
			return withChoicesThen(c, tenant, "Try a profile on "+clean(f.GetId()), "nopacs profile try "+clean(tenant)+" --profile P@N --record "+clean(f.GetId()),
				choiceWant{profiles: true}, nil, func(c *ctx, set choiceSet) (screen, tea.Cmd) {
					return newTryHeldForm(c, tenant, f.GetId(), set).startReads(c)
				})
		}},
		{key: "R", help: "replace the archived one", group: "Decide", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			f, _ := ref.(*v1.QuarantinedFile)
			if f.GetReason() != v1.QuarantineReason_QUARANTINE_REASON_DIFFERENT_FILE && f.GetReason() != v1.QuarantineReason_QUARANTINE_REASON_REPAIRS_DAMAGED {
				return say("only a file held as a different file, or one that repairs a damaged instance, replaces an archived instance")
			}
			return push(newReplaceHeld(c, tenant, f.GetId()), nil)
		}},
	}
}

// newReplaceHeld asks why, and for the file's id typed, then puts the held
// file in place of the archived instance with its SOP Instance UID.
func newReplaceHeld(c *ctx, tenant, id string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Replace with " + clean(id),
		intro: []string{
			"The held file is de-identified as its receiver says, then put in place of the archived instance with its SOP Instance UID; the file leaves the quarantine.",
			"The old revision stays, unserved, until the correction is purged; the way back is another replace from the old file.",
		},
		fields:   []formField{{label: "Type the id", hint: id}, {label: lblReason, hint: "why, kept with the correction"}},
		want:     id,
		confirms: true,
		verb:     "replace",
		pop:      2,
		refusal:  true,
		cmd:      "nopacs correction replace " + clean(tenant) + " " + clean(id) + " --reason TEXT",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(1) == "" {
			return nil, fault.New(fault.Invalid, "say why the instance is replaced")
		}
		return replaceInstance(c, f.id, tenant, id, f.value(1)), nil
	}
	return f
}

// newTryHeldForm asks which profile version to try over a held file; the
// file never leaves the server, and nothing is stored.
func newTryHeldForm(c *ctx, tenant, id string, set choiceSet) formScreen {
	pf, vf := versionFields(tenant, set, "Profile", "Version", "", 0)
	f := formScreen{
		base:    base{c.newID()},
		heading: "Try a profile on " + clean(id),
		intro: []string{
			"The held file is de-identified in memory exactly as a receiver naming the version would, then checked for every value the version removed. Nothing is stored, and the file stays held.",
			"A version that passes here is the one to release it through (release, then Profile).",
		},
		fields:  []formField{pf, vf, {label: "Show values", choices: valuesChoices(c), hint: "yes: the values before and after; recorded in the audit log, refused to a masked key"}},
		verb:    "try",
		refusal: true,
		cmd:     "nopacs profile try " + clean(tenant) + " --profile P@N --record " + clean(id),
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if len(set.picks[pickProfile]) == 0 {
			return nil, fault.New(fault.Precondition, "the tenant has no profile to try")
		}
		ref, err := versionOf(f, "Profile", "Version")
		if err != nil {
			return nil, err
		}
		show := f.valueOf("Show values") == "yes"
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "profile try", func(ctx context.Context) (*v1.TryProfileResponse, error) {
				return cl.Profiles.TryProfile(ctx, &v1.TryProfileRequest{Tenant: tenant, Profile: trialProfileOf(ref), QuarantineRecords: []string{id}, ShowValues: show})
			})
			return answer(res, err, func(r *v1.TryProfileResponse) tea.Msg { return trialMsg{res: r, show: show} })
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(trialMsg)
		if !ok {
			return nil, nil, false
		}
		d := detailScreen{base: base{c.newID()}, heading: "Trial of " + clean(f.valueOf("Profile")) + " on " + clean(id), ref: m, panels: trialPanels}
		return d, nil, true
	}
	return f
}

// heldHeader is a held file's header as the server answered it, and whether
// its values were asked for.
type heldHeader struct {
	json     string
	tooLarge bool
	values   bool
}

// newHeldHeader makes the screen of a held file's header as received: one
// line per attribute, by tag, read from the server's DICOM JSON. Without
// values the server answers each attribute's VR only; v asks again with the
// values, which the server records in its audit log, since they are the
// sender's originals (a name, an identifier). It is never offered to a masked
// key, which the server refuses the header itself.
func newHeldHeader(c *ctx, tenant, id string, values bool) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Header of " + clean(id), ref: heldHeader{values: values}, loading: true, topic: topicQuarantine}
	d.cmd = "nopacs quarantine show " + clean(tenant) + " " + clean(id) + " --header"
	if values {
		d.cmd += " --show-values     (the values are recorded as read in the audit log)"
	}
	d.panels = func(c *ctx, ref any) []panelSpec {
		h, _ := ref.(heldHeader)
		shown := "hidden: each attribute's VR only; choose show values to see the values, and the read is recorded in the audit log"
		if h.values {
			shown = "shown, as the sender sent them; this read is recorded in the audit log"
		}
		return []panelSpec{rowsPanel(c, "Header as received", append([]pair{{"Values", shown}}, heldHeaderPairs(h)...))}
	}
	cl := c.client
	d.refetch = func(c *ctx, owner int, _ any) tea.Cmd {
		return c.call(owner, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "quarantine show", func(ctx context.Context) (*v1.GetQuarantinedFileResponse, error) {
				return cl.Quarantine.GetQuarantinedFile(ctx, &v1.GetQuarantinedFileRequest{Tenant: tenant, Id: id, IncludeHeader: true, ShowValues: values})
			})
			return answer(res, err, func(r *v1.GetQuarantinedFileResponse) tea.Msg {
				return detailMsg{ref: heldHeader{json: r.GetHeaderJson(), tooLarge: r.GetHeaderTooLarge(), values: values}}
			})
		})
	}
	if !c.acc.maskedKey() {
		key, help := "v", "show values"
		if values {
			help = "hide values"
		}
		d.actions = []action{{key: key, help: help, group: "Look", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newHeldHeader(c, tenant, id, !values)
			return func() tea.Msg { return replaceMsg{s: s, cmd: cmd} }
		}}}
	}
	return d, d.refetch(c, d.id, nil)
}

// heldHeaderPairs are a header's attributes in tag order, or why there are
// none.
func heldHeaderPairs(h heldHeader) []pair {
	switch {
	case h.tooLarge:
		return []pair{{"Header", "too large to show here; the command line writes it whole"}}
	case h.json == "":
		return []pair{{"Header", "none: the file's bytes were not kept, or it is not DICOM"}}
	}
	var tags map[string]json.RawMessage
	if err := json.Unmarshal([]byte(h.json), &tags); err != nil {
		return []pair{{"Header", "the server's answer could not be read as DICOM JSON"}}
	}
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	ps := make([]pair, 0, len(keys))
	for _, k := range keys {
		ps = append(ps, pair{tagLabel(k, tags), attributeText(tags[k])})
	}
	return ps
}
