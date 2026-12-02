package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the guided forms that add and change a receiver: each
// reads the tenant's storages, profile versions and senders first, so a
// person chooses among what exists, and the server's refusal is shown on the
// form beside what was typed.

// asReceivedChoice is the word the de-identification choice gives to archiving
// what arrives as it was received.
const asReceivedChoice = "as received (no de-identification)"

// The labels of the receiver forms' fields, read back by label because a field
// is offered or not by the type and the caller.
const (
	lblStorage  = "Storage"
	lblDeid     = "De-identify"
	lblAET      = "AE title"
	lblPort     = "Port"
	lblWho      = "Who may send"
	lblCallers  = "Callers"
	lblKeys     = "Keys"
	lblRoot     = "Root"
	lblLayout   = "Layout"
	lblPattern  = "Pattern"
	lblDepth    = "Unit depth"
	lblEnabled  = "Enabled"
	lblForward  = "Forward to"
	lblForceWhy = "Force reason"
)

// whoChoices are who may send to a DICOM receiver: only the callers listed, or
// everyone, which is asked for in so many words and never what an empty list
// means.
var whoChoices = []string{"only the callers listed", "any caller (open to everyone)"}

// layoutChoices are how an import reads a file's path, by the contract's words.
var layoutChoices = []string{"plain", "pattern"}

// receiverKind is the type of receiver a person adds.
type receiverKind int

// The types of receiver the forms add.
const (
	kindDimse receiverKind = iota
	kindStow
	kindImport
)

// deidChoices are the de-identification choices of a tenant: each profile at
// its latest version, the current one when it is older, and archiving as
// received only where the tenant allows it.
func deidChoices(set choiceSet, current string) []string {
	out := append([]string{}, set.profiles...)
	if current != "" && current != asReceivedChoice && !slices.Contains(out, current) {
		out = append([]string{current}, out...)
	}
	if set.asReceived || current == asReceivedChoice {
		out = append(out, asReceivedChoice)
	}
	return out
}

// deidWord is a receiver's de-identification as the form's choice names it.
func deidWord(rc *v1.Receiver) string {
	switch {
	case rc.GetProfile() != nil:
		return rc.GetProfile().GetName() + "@" + strconv.Itoa(int(rc.GetProfile().GetVersion()))
	case rc.GetAsReceived() != nil:
		return asReceivedChoice
	}
	return ""
}

// setDeid puts a de-identification choice on a receiver.
func setDeid(rc *v1.Receiver, word string) error {
	if word == asReceivedChoice {
		rc.Deidentification = &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}}
		return nil
	}
	ref, err := profile.ParseRef(word)
	if err != nil || ref.Version == 0 {
		return fault.New(fault.Invalid, "choose a profile version to de-identify with")
	}
	rc.Deidentification = &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: ref.Name, Version: ref.Version}}
	return nil
}

// parseCallers reads a comma list of callers: an AE title, an address range
// in CIDR form (it holds a "/"), or both as TITLE@RANGE.
func parseCallers(list string) *v1.AllowedCallers {
	out := &v1.AllowedCallers{}
	for t := range strings.SplitSeq(list, ",") {
		t = strings.TrimSpace(t)
		switch aet, cidr, both := strings.Cut(t, "@"); {
		case t == "":
		case both:
			out.Rules = append(out.Rules, &v1.CallerRule{CallingAeTitle: strings.TrimSpace(aet), AddressRange: strings.TrimSpace(cidr)})
		case strings.Contains(t, "/"):
			out.Rules = append(out.Rules, &v1.CallerRule{AddressRange: t})
		default:
			out.Rules = append(out.Rules, &v1.CallerRule{CallingAeTitle: t})
		}
	}
	return out
}

// callersText writes caller rules back as the comma list parseCallers reads.
func callersText(a *v1.AllowedCallers) string {
	parts := make([]string, 0, len(a.GetRules()))
	for _, r := range a.GetRules() {
		switch {
		case r.GetCallingAeTitle() != "" && r.GetAddressRange() != "":
			parts = append(parts, r.GetCallingAeTitle()+"@"+r.GetAddressRange())
		case r.GetAddressRange() != "":
			parts = append(parts, r.GetAddressRange())
		default:
			parts = append(parts, r.GetCallingAeTitle())
		}
	}
	return strings.Join(parts, ",")
}

// commaList splits a comma list into its non-empty items.
func commaList(s string) []string {
	var out []string
	for t := range strings.SplitSeq(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// choiceOr is a choice field of the words given, or a hint field saying there
// are none when the list is empty, so a form never offers an empty choice.
func choiceOr(label string, words []string, sel int, none string) formField {
	if len(words) == 0 {
		return formField{label: label, hint: none}
	}
	return formField{label: label, choices: words, sel: sel}
}

// choiceOrNone is choiceOr for a field of an edit, where a name typed with
// nothing to choose would be sent as a change: with no words the field takes
// no text and says there is none to choose.
func choiceOrNone(label string, words []string, sel int, none string) formField {
	if len(words) == 0 {
		return emptyChoice(label, none)
	}
	return formField{label: label, choices: words, sel: sel}
}

// forwardField is the choice of the senders a receiver forwards what it
// archives to: a set to mark, among the tenant's senders and any it holds that
// is gone, none marked forwarding to none. A tenant with no sender and a receiver
// forwarding to none have nothing to choose, and the field says so and takes
// no text.
func forwardField(senders, held []string) formField {
	if len(senders) == 0 && len(held) == 0 {
		return emptyChoice(lblForward, "the tenant has no sender to forward to: add one first (N on the tenant)")
	}
	return multiOf(lblForward, "space marks the senders what is archived is sent on to; none marked forwards to none", senders, nil, held)
}

// stowKeysField is the choice of the keys a DICOMweb receiver lists: a set to
// mark among the keys that hold a grant on the tenant, each shown with its
// holder, and any listed that no longer does. A caller who may not list the
// keys types their ids, as the command line takes them, never a whole key.
func stowKeysField(set choiceSet, held []string, textHint string) formField {
	if len(set.tenantKeys) == 0 {
		f := filled(lblKeys, textHint, strings.Join(held, ","))
		f.keyID = true
		return f
	}
	ids := make([]string, 0, len(set.tenantKeys))
	labels := map[string]string{}
	for _, k := range set.tenantKeys {
		ids = append(ids, k.id)
		labels[k.id] = k.id + " " + orWords(k.holder, "no holder")
	}
	return multiOf(lblKeys, "space marks the keys that may store; each holds the writer role or more on the tenant. None marked: nobody may store", ids, labels, held)
}

// receiverKindWord is how the first step names each type of receiver.
var receiverKindWords = map[receiverKind]string{
	kindDimse:  "DICOM receiver",
	kindStow:   "DICOMweb (STOW-RS) receiver",
	kindImport: "import receiver",
}

// newCreateReceiverFlow reads the tenant's choices, then opens the form of the
// type of receiver chosen.
func newCreateReceiverFlow(c *ctx, tenant, name string, kind receiverKind) tea.Cmd {
	heading := "Add " + receiverKindWords[kind] + " " + clean(name)
	// Archiving as received is never offered to a masked key: whether
	// identified data enters the archive is a person's choice, and the server
	// refuses it one.
	want := choiceWant{storages: true, profiles: true, asReceived: !c.acc.maskedKey(), importRoots: kind == kindImport, tenantKeys: kind == kindStow}
	return withChoices(c, tenant, heading, receiverAddCommand(tenant, name, kind), want, func(c *ctx, set choiceSet) screen {
		return newCreateReceiverForm(c, tenant, name, kind, set)
	})
}

// receiverAddCommand is the command that adds the same receiver.
func receiverAddCommand(tenant, name string, kind receiverKind) string {
	base := "nopacs receiver create " + clean(tenant) + " " + clean(name)
	switch kind {
	case kindStow:
		return base + " --type stow --storage S --profile P@N --allow-key ID"
	case kindImport:
		return base + " --type import --storage S --profile P@N --root R --layout plain"
	}
	return base + " --storage S --profile P@N --aet T --port N --allow-aet T"
}

// newCreateReceiverForm is the guided form of one type of receiver, its storage
// and de-identification chosen among what the tenant has.
func newCreateReceiverForm(c *ctx, tenant, name string, kind receiverKind, set choiceSet) screen {
	deid := deidChoices(set, "")
	fields := []formField{
		choiceOr(lblStorage, set.storages, 0, "the tenant has no storage a receiver may write to: add one first (o on the tenant)"),
		choiceOr(lblDeid, deid, 0, "the tenant has no profile and does not allow archiving as received: make a profile first (p on the tenant)"),
	}
	intro := []string{"It is added switched off: press e on it in the nodes list to switch it on."}
	switch kind {
	case kindDimse:
		intro = append([]string{"Scanners send to this AE title on this port. List who may call: AE titles, address ranges such as 10.20.0.0/24, or TITLE@RANGE, separated by commas. Nobody may send until a caller is listed."}, intro...)
		fields = append(fields,
			formField{label: lblAET, hint: "up to 16 characters, such as NOPACS"},
			formField{label: lblPort, hint: "empty: the server picks one of the tenant's allotted ports"},
			formField{label: lblWho, choices: whoChoices},
			formField{label: lblCallers, hint: "such as SCANNER1,10.20.0.0/24,PACS@192.0.2.7/32"})
	case kindStow:
		intro = append([]string{"Instances are stored over HTTP into the tenant's DICOMweb service with a key it lists; a key holds the writer role or more on the tenant. Nobody may store until a key is listed."}, intro...)
		fields = append(fields, stowKeysField(set, nil, "key ids separated by commas, from the keys screen; never a whole key"))
	case kindImport:
		intro = append([]string{"An import never listens: import jobs read files from a root the installation names and allots to the tenant (import.allowed-roots)."}, intro...)
		fields = append(fields,
			choiceOr(lblRoot, set.importRoots, 0, "the name of a root allotted to the tenant"),
			formField{label: lblLayout, choices: layoutChoices},
			formField{label: lblPattern, hint: "pattern only: a regular expression with named parts, such as ^(?P<session>[^/]+)/.+$"},
			formField{label: lblDepth, hint: "pattern only: how many folders from the root make a unit, 1 to 16"})
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add " + receiverKindWords[kind] + " " + clean(name),
		intro:   intro,
		fields:  fields,
		verb:    "add",
		refusal: true,
		cmd:     receiverAddCommand(tenant, name, kind),
		topic:   topicReceivers,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		rc, err := receiverFromAddForm(f, name, kind)
		if err != nil {
			return nil, err
		}
		return addNode(c, f.id, tenant, nodeRef{receiver: rc}), nil
	}
	return f
}

// receiverFromAddForm builds the receiver an add form describes.
func receiverFromAddForm(f formScreen, name string, kind receiverKind) (*v1.Receiver, error) {
	if len(f.fields[f.index(lblStorage)].choices) == 0 {
		return nil, fault.New(fault.Precondition, "the tenant has no storage a receiver may write to: add one first")
	}
	if len(f.fields[f.index(lblDeid)].choices) == 0 {
		return nil, fault.New(fault.Precondition, "the tenant has no profile and does not allow archiving as received: make a profile first")
	}
	rc := &v1.Receiver{Name: name, Storage: f.valueOf(lblStorage)}
	if err := setDeid(rc, f.valueOf(lblDeid)); err != nil {
		return nil, err
	}
	switch kind {
	case kindDimse:
		var port int32
		if p := f.valueOf(lblPort); p != "" {
			var err error
			if port, err = parsePort(p); err != nil {
				return nil, err
			}
		}
		if f.valueOf(lblAET) == "" {
			return nil, fault.New(fault.Invalid, "the AE title is required")
		}
		dm := &v1.DimseReceiver{Port: port, AeTitle: f.valueOf(lblAET)}
		if f.valueOf(lblWho) == whoChoices[1] {
			dm.Callers = &v1.DimseReceiver_AnyCaller{AnyCaller: true}
		} else {
			dm.Callers = &v1.DimseReceiver_AllowedCallers{AllowedCallers: parseCallers(f.valueOf(lblCallers))}
		}
		rc.Type = &v1.Receiver_Dimse{Dimse: dm}
	case kindStow:
		rc.Type = &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: commaList(f.valueOf(lblKeys))}}
	case kindImport:
		im := &v1.ImportReceiver{Root: f.valueOf(lblRoot), Layout: v1.ImportLayout_IMPORT_LAYOUT_PLAIN}
		if im.Root == "" {
			return nil, fault.New(fault.Invalid, "name the root its jobs read")
		}
		if f.valueOf(lblLayout) == "pattern" {
			im.Layout, im.PathPattern = v1.ImportLayout_IMPORT_LAYOUT_PATTERN, f.valueOf(lblPattern)
			depth, err := wholeIn(f.valueOf(lblDepth), "the unit depth", 1, 16)
			if err != nil {
				return nil, err
			}
			im.UnitDepth = depth
		}
		rc.Type = &v1.Receiver_Importer{Importer: im}
	}
	return rc, nil
}

// newEditReceiverFlow reads the tenant's choices, then opens the form that
// changes a receiver.
func newEditReceiverFlow(c *ctx, tenant string, rc *v1.Receiver) tea.Cmd {
	return withChoices(c, tenant, "Change receiver "+clean(rc.GetName()), "nopacs receiver update "+clean(tenant)+" "+clean(rc.GetName())+" --FIELD VALUE",
		choiceWant{storages: true, profiles: true, asReceived: !c.acc.maskedKey(), senders: true, dimseSenders: rc.GetDimse() != nil, tenantKeys: rc.GetStow() != nil}, func(c *ctx, set choiceSet) screen {
			return newEditReceiverForm(c, tenant, rc, set)
		})
}

// newEditReceiverForm is the form that changes a receiver: each field starts
// at what the receiver holds, and only the fields changed are sent, named in
// the update mask, so a field nobody touched is never written over.
func newEditReceiverForm(c *ctx, tenant string, rc *v1.Receiver, set choiceSet) screen {
	enabled := 0
	if rc.GetEnabled() {
		enabled = 1
	}
	storages := set.storages
	if rc.GetStorage() != "" && !slices.Contains(storages, rc.GetStorage()) {
		storages = append([]string{rc.GetStorage()}, storages...)
	}
	deid := deidChoices(set, deidWord(rc))
	fields := []formField{
		{label: lblEnabled, choices: []string{"no", "yes"}, sel: enabled},
		choiceOrNone(lblStorage, storages, choiceIndex(storages, rc.GetStorage()), "the tenant has no storage a receiver may write to"),
		choiceOrNone(lblDeid, deid, choiceIndex(deid, deidWord(rc)), "the tenant has no profile and does not allow archiving as received"),
	}
	if !c.acc.maskedKey() {
		// Forcing past a profile trial is a person's: a masked key points a
		// receiver only at a version a person's trial passed. The reason
		// stands beside the profile it forces.
		fields = append(fields, formField{label: lblForceWhy, hint: "only to point it at a profile version not tried on it, or whose trial held files; audited"})
		// Where what arrives is sent on is a person's choice: a masked key
		// is not offered it, as the server refuses it one.
		fields = append(fields, forwardField(set.senders, rc.GetForwardTo()))
	}
	switch {
	case rc.GetDimse() != nil:
		dm := rc.GetDimse()
		who := 0
		if dm.GetAnyCaller() {
			who = 1
		}
		fields = append(fields,
			filled(lblAET, "up to 16 characters", dm.GetAeTitle()),
			filled(lblPort, "one of the tenant's allotted ports", strconv.Itoa(int(dm.GetPort()))),
			formField{label: lblWho, choices: whoChoices, sel: who},
			filled(lblCallers, "AE titles, address ranges or TITLE@RANGE, separated by commas", callersText(dm.GetAllowedCallers())))
	case rc.GetStow() != nil:
		fields = append(fields, stowKeysField(set, rc.GetStow().GetKeyIds(), "key ids separated by commas; empty: nobody may store"))
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Change receiver " + clean(rc.GetName()),
		intro: []string{
			"Change what you need; only the fields you change are sent. A change of the port, AE title or callers restarts the listener after the stores in flight finish; the storage, de-identification and forwarding apply to what arrives from then on.",
			"Moving to another profile version needs that version tried first on this receiver's last receptions (nopacs receiver try-profile), or a force reason.",
		},
		fields:  fields,
		verb:    "save",
		refusal: true,
		cmd:     "nopacs receiver update " + clean(tenant) + " " + clean(rc.GetName()) + " --FIELD VALUE",
		topic:   topicReceivers,
	}
	start := f
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		next, paths, err := receiverChanges(f, start, rc)
		if err != nil {
			return nil, err
		}
		if len(paths) == 0 {
			return nil, fault.New(fault.Invalid, "nothing changed: change a field, or esc to leave it as it is")
		}
		why := f.valueOf(lblForceWhy)
		return updateReceiver(c, f.id, tenant, next, paths, why), nil
	}
	// A refusal of a profile version nobody tried points to the trial, which
	// is made from the receiver's own screen.
	f.result = func(_ *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		fail, ok := msg.(failMsg)
		if !ok || f.valueOf(lblDeid) == start.valueOf(lblDeid) || f.valueOf(lblForceWhy) != "" {
			return nil, nil, false
		}
		f.busy, f.msg = false, pointsToTrial(refusalLine(fail.err))
		return f, nil, true
	}
	return f
}

// receiverChanges compares an edit form with the form as it was filled from
// the receiver, and returns the receiver to send and the mask paths of what the
// person changed: a field left as it was is never sent, even where the
// receiver's own value had no choice of its own to start from.
func receiverChanges(f, start formScreen, rc *v1.Receiver) (*v1.Receiver, []string, error) {
	next := &v1.Receiver{Name: rc.GetName()}
	var paths []string
	changed := func(label string) bool { return f.index(label) >= 0 && f.valueOf(label) != start.valueOf(label) }
	if changed(lblEnabled) {
		next.Enabled, paths = f.valueOf(lblEnabled) == "yes", append(paths, "enabled")
	}
	if changed(lblStorage) {
		next.Storage, paths = f.valueOf(lblStorage), append(paths, "storage")
	}
	if changed(lblDeid) {
		if err := setDeid(next, f.valueOf(lblDeid)); err != nil {
			return nil, nil, err
		}
		paths = append(paths, "deidentification")
	}
	if changed(lblForward) {
		next.ForwardTo, paths = commaList(f.valueOf(lblForward)), append(paths, "forward_to")
	}
	switch {
	case rc.GetDimse() != nil:
		dm := &v1.DimseReceiver{}
		next.Type = &v1.Receiver_Dimse{Dimse: dm}
		if changed(lblAET) {
			if f.valueOf(lblAET) == "" {
				return nil, nil, fault.New(fault.Invalid, "the AE title is required")
			}
			dm.AeTitle, paths = f.valueOf(lblAET), append(paths, "dimse.ae_title")
		}
		if changed(lblPort) {
			port, err := parsePort(f.valueOf(lblPort))
			if err != nil {
				return nil, nil, err
			}
			dm.Port, paths = port, append(paths, "dimse.port")
		}
		anyNow := f.valueOf(lblWho) == whoChoices[1]
		switch {
		case anyNow && changed(lblWho):
			dm.Callers, paths = &v1.DimseReceiver_AnyCaller{AnyCaller: true}, append(paths, "dimse.any_caller")
		case !anyNow && (changed(lblWho) || changed(lblCallers)):
			dm.Callers = &v1.DimseReceiver_AllowedCallers{AllowedCallers: parseCallers(f.valueOf(lblCallers))}
			paths = append(paths, "dimse.allowed_callers")
		}
		q, differs, err := qrChange(f, changed, rc.GetDimse().GetQueryRetrieve())
		if err != nil {
			return nil, nil, err
		}
		if differs {
			dm.QueryRetrieve, paths = q, append(paths, "dimse.query_retrieve")
		}
		w, differs, err := wlChange(f, changed, rc.GetDimse().GetWorklist())
		if err != nil {
			return nil, nil, err
		}
		if differs {
			dm.Worklist, paths = w, append(paths, "dimse.worklist")
		}
		s, differs, err := commitChange(f, changed, rc.GetDimse().GetCommitment())
		if err != nil {
			return nil, nil, err
		}
		if differs {
			dm.Commitment, paths = s, append(paths, "dimse.commitment")
		}
	case rc.GetStow() != nil:
		if changed(lblKeys) {
			next.Type, paths = &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: commaList(f.valueOf(lblKeys))}}, append(paths, "stow.key_ids")
		}
	}
	return next, paths, nil
}

// updateReceiver sends the fields of a receiver its paths name; a force reason
// points it at a profile version that was not tried, or whose trial held
// files, and is audited.
func updateReceiver(c *ctx, owner int, tenant string, rc *v1.Receiver, paths []string, forceReason string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "receiver update", func(ctx context.Context) (*v1.UpdateReceiverResponse, error) {
			return cl.Receivers.UpdateReceiver(ctx, &v1.UpdateReceiverRequest{Tenant: tenant, Receiver: rc, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths},
				Force: forceReason != "", ForceReason: forceReason})
		})
		return answer(res, err, func(r *v1.UpdateReceiverResponse) tea.Msg {
			return actionDoneMsg{note: "receiver " + clean(rc.GetName()) + " changed: " + strings.Join(paths, ", ")}
		})
	})
}

// getReceiver reads one receiver again, for its screen after a change.
func getReceiver(c *ctx, owner int, tenant, name string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "receiver show", func(ctx context.Context) (*v1.GetReceiverResponse, error) {
			return cl.Receivers.GetReceiver(ctx, &v1.GetReceiverRequest{Tenant: tenant, Name: name})
		})
		return answer(res, err, func(r *v1.GetReceiverResponse) tea.Msg { return detailMsg{ref: r.GetReceiver()} })
	})
}

// newDeleteSender asks for the sender's name to be typed, then removes it; the
// server refuses one a receiver forwards to, a rule names or a job still uses.
func newDeleteSender(c *ctx, tenant, name string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Delete sender " + clean(name),
		intro: []string{
			"This removes the sender and its credential. Its ended jobs stay. The server refuses it while a receiver forwards to it, a routing rule names it or a job of it is queued or running.",
		},
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     "remove",
		pop:      1,
		refusal:  true,
		cmd:      "nopacs sender delete " + clean(tenant) + " " + clean(name) + " --yes",
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "sender delete", func(ctx context.Context) (*v1.DeleteSenderResponse, error) {
				return cl.Senders.DeleteSender(ctx, &v1.DeleteSenderRequest{Tenant: tenant, Name: name})
			})
			return answer(res, err, func(*v1.DeleteSenderResponse) tea.Msg {
				return actionDoneMsg{note: "sender " + clean(name) + " removed"}
			})
		}), nil
	}
	return f
}

// newDeleteReceiver asks for the receiver's name to be typed, then stops it
// and removes its configuration; its receptions stay.
func newDeleteReceiver(c *ctx, tenant, name string, pop int) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Delete receiver " + clean(name),
		intro: []string{
			"This stops the receiver, after the stores in flight finish, and removes its configuration. Its receptions stay, and those in progress go on to their end.",
			"Its name stays held while a reception or a quarantined file names it, so a name in a record always means one receiver.",
		},
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     "remove",
		pop:      pop,
		refusal:  true,
		cmd:      "nopacs receiver delete " + clean(tenant) + " " + clean(name) + " --yes",
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "receiver delete", func(ctx context.Context) (*v1.DeleteReceiverResponse, error) {
				return cl.Receivers.DeleteReceiver(ctx, &v1.DeleteReceiverRequest{Tenant: tenant, Name: name})
			})
			return answer(res, err, func(*v1.DeleteReceiverResponse) tea.Msg {
				return actionDoneMsg{note: "receiver " + clean(name) + " stopped and removed; its receptions stay"}
			})
		}), nil
	}
	return f
}
