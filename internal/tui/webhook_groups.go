// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// This file is how a webhook's event types are chosen: in groups a person
// reads by what happens (a reception, a quarantine, a correction), with a line
// of what each type reports, a few presets, and the count against the limit
// of 16 types a webhook takes, which the screen enforces. A group is expanded
// into its types when it is marked, so a type added to a group later is not
// delivered to a webhook made before it.

// maxWebhookTypes is how many event types one webhook may name.
const maxWebhookTypes = 16

// eventGroup is a heading of the types a person thinks of together.
type eventGroup struct {
	name  string
	types []v1.EventType
}

// eventPreset is a named choice of types that most platforms want.
type eventPreset struct {
	name  string
	types []v1.EventType
}

// The shorter names of the types the groups and presets list.
const (
	evAssociationFailed   = v1.EventType_EVENT_TYPE_ASSOCIATION_FAILED
	evReceptionStep       = v1.EventType_EVENT_TYPE_RECEPTION_STEP
	evReceptionProgress   = v1.EventType_EVENT_TYPE_RECEPTION_PROGRESS
	evFileQuarantined     = v1.EventType_EVENT_TYPE_FILE_QUARANTINED
	evFilesDropped        = v1.EventType_EVENT_TYPE_FILES_DROPPED
	evQuarantineDecided   = v1.EventType_EVENT_TYPE_QUARANTINE_DECIDED
	evReceiverHealth      = v1.EventType_EVENT_TYPE_RECEIVER_HEALTH
	evStorageSpace        = v1.EventType_EVENT_TYPE_STORAGE_SPACE
	evFramesAdded         = v1.EventType_EVENT_TYPE_FRAMES_ADDED
	evJobStep             = v1.EventType_EVENT_TYPE_JOB_STEP
	evJobProgress         = v1.EventType_EVENT_TYPE_JOB_PROGRESS
	evSenderHealth        = v1.EventType_EVENT_TYPE_SENDER_HEALTH
	evScrubFinding        = v1.EventType_EVENT_TYPE_SCRUB_FINDING
	evCatalogChanged      = v1.EventType_EVENT_TYPE_CATALOG_CHANGED
	evCatalogRebuilt      = v1.EventType_EVENT_TYPE_CATALOG_REBUILT
	evReplicaBehind       = v1.EventType_EVENT_TYPE_REPLICA_BEHIND
	evStorageSwitched     = v1.EventType_EVENT_TYPE_STORAGE_SWITCHED
	evHoldChanged         = v1.EventType_EVENT_TYPE_HOLD_CHANGED
	evRetentionClock      = v1.EventType_EVENT_TYPE_RETENTION_CLOCK
	evQuarantineAging     = v1.EventType_EVENT_TYPE_QUARANTINE_AGING
	evSenderIdentified    = v1.EventType_EVENT_TYPE_SENDER_ALLOW_IDENTIFIED
	evQuota               = v1.EventType_EVENT_TYPE_QUOTA
	evStudyMoved          = v1.EventType_EVENT_TYPE_STUDY_MOVED
	evPatientMerged       = v1.EventType_EVENT_TYPE_PATIENT_MERGED
	evTopicsChanged       = v1.EventType_EVENT_TYPE_TOPICS_CHANGED
	evRejectionReceived   = v1.EventType_EVENT_TYPE_REJECTION_RECEIVED
	evRejectionApplied    = v1.EventType_EVENT_TYPE_REJECTION_APPLIED
	evRejectionIgnored    = v1.EventType_EVENT_TYPE_REJECTION_IGNORED
	evRejectionWithdrawn  = v1.EventType_EVENT_TYPE_REJECTION_WITHDRAWN
	evRejectionExpired    = v1.EventType_EVENT_TYPE_REJECTION_EXPIRED
	evStudySettled        = v1.EventType_EVENT_TYPE_STUDY_SETTLED
	evWebhookHealth       = v1.EventType_EVENT_TYPE_WEBHOOK_HEALTH
	evQRRefused           = v1.EventType_EVENT_TYPE_QR_REFUSED
	evCommitmentRequested = v1.EventType_EVENT_TYPE_COMMITMENT_REQUESTED
	evCommitmentAnswered  = v1.EventType_EVENT_TYPE_COMMITMENT_ANSWERED
	evCommitmentRefused   = v1.EventType_EVENT_TYPE_COMMITMENT_REFUSED
	evStepCreated         = v1.EventType_EVENT_TYPE_WORKLIST_STEP_CREATED
	evStepUpdated         = v1.EventType_EVENT_TYPE_WORKLIST_STEP_UPDATED
	evStepCanceled        = v1.EventType_EVENT_TYPE_WORKLIST_STEP_CANCELED
	evStepRemoved         = v1.EventType_EVENT_TYPE_WORKLIST_STEP_REMOVED
	evWorklistRefused     = v1.EventType_EVENT_TYPE_WORKLIST_REFUSED
	evMppsInProgress      = v1.EventType_EVENT_TYPE_MPPS_IN_PROGRESS
	evMppsCompleted       = v1.EventType_EVENT_TYPE_MPPS_COMPLETED
	evMppsDiscontinued    = v1.EventType_EVENT_TYPE_MPPS_DISCONTINUED
	evMppsExpired         = v1.EventType_EVENT_TYPE_MPPS_EXPIRED
	evStudyCompleted      = v1.EventType_EVENT_TYPE_STUDY_COMPLETED
	evRetentionDue        = v1.EventType_EVENT_TYPE_RETENTION_DUE
	evKeyChanged          = v1.EventType_EVENT_TYPE_KEY_CHANGED
	evGrantChanged        = v1.EventType_EVENT_TYPE_GRANT_CHANGED
	evTenantChanged       = v1.EventType_EVENT_TYPE_TENANT_CHANGED
	evConfigChanged       = v1.EventType_EVENT_TYPE_CONFIG_CHANGED
	evDownloadReady       = v1.EventType_EVENT_TYPE_DOWNLOAD_READY
	evDownloadExpired     = v1.EventType_EVENT_TYPE_DOWNLOAD_EXPIRED
	evDownloadRevoked     = v1.EventType_EVENT_TYPE_DOWNLOAD_REVOKED
	evDownloadGone        = v1.EventType_EVENT_TYPE_DOWNLOAD_GONE
	evStudyLinkMade       = v1.EventType_EVENT_TYPE_STUDY_LINK_MADE
	evStudyLinkRevoked    = v1.EventType_EVENT_TYPE_STUDY_LINK_REVOKED
	evStudyLinkExpired    = v1.EventType_EVENT_TYPE_STUDY_LINK_EXPIRED
	evBackupEnded         = v1.EventType_EVENT_TYPE_BACKUP_ENDED
	evStudyPrepared       = v1.EventType_EVENT_TYPE_STUDY_PREPARED
	evPreparedChanged     = v1.EventType_EVENT_TYPE_PREPARED_CHANGED
	evStudyFilled         = v1.EventType_EVENT_TYPE_STUDY_FILLED
	evPreparedExpired     = v1.EventType_EVENT_TYPE_PREPARED_EXPIRED
	evPreparedRemoved     = v1.EventType_EVENT_TYPE_PREPARED_REMOVED
)

// tenantEventGroups are the types a tenant's webhook may deliver, each once,
// under the heading a person looks for it by.
var tenantEventGroups = []eventGroup{
	{"Reception", []v1.EventType{evReceptionStep, evReceptionProgress, evFilesDropped, evReceiverHealth}},
	{"Archive and study settled", []v1.EventType{evStudySettled, evStudyCompleted, evCatalogRebuilt, evStorageSpace, evStorageSwitched, evReplicaBehind,
		evScrubFinding, evQuota, evFramesAdded}},
	{"Quarantine", []v1.EventType{evFileQuarantined, evQuarantineDecided, evQuarantineAging}},
	{"Jobs", []v1.EventType{evJobStep, evJobProgress}},
	{"Sending and Q/R", []v1.EventType{evSenderHealth, evSenderIdentified, evCommitmentRequested, evCommitmentAnswered}},
	{"Corrections", []v1.EventType{evCatalogChanged, evStudyMoved, evPatientMerged, evTopicsChanged}},
	{"Rejection notes", []v1.EventType{evRejectionReceived, evRejectionApplied, evRejectionIgnored, evRejectionWithdrawn, evRejectionExpired}},
	{"Retention and holds", []v1.EventType{evHoldChanged, evRetentionClock, evRetentionDue}},
	{"Worklist and MPPS", []v1.EventType{evStepCreated, evStepUpdated, evStepCanceled, evStepRemoved, evMppsInProgress, evMppsCompleted, evMppsDiscontinued, evMppsExpired}},
	{"Download packages", []v1.EventType{evDownloadReady, evDownloadExpired, evDownloadRevoked, evDownloadGone}},
	{"Prepared studies", []v1.EventType{evStudyPrepared, evPreparedChanged, evStudyFilled, evPreparedExpired, evPreparedRemoved}},
	{"Study links", []v1.EventType{evStudyLinkMade, evStudyLinkRevoked, evStudyLinkExpired}},
	{"Network refusals", []v1.EventType{evAssociationFailed, evQRRefused, evCommitmentRefused, evWorklistRefused}},
	{"Configuration", []v1.EventType{evConfigChanged, evWebhookHealth}},
}

// installationEventGroups are the types an installation's webhook may
// deliver: its own feed.
var installationEventGroups = []eventGroup{
	{"The installation's feed", []v1.EventType{evKeyChanged, evGrantChanged, evTenantChanged, evConfigChanged, evBackupEnded}},
}

// tenantEventPresets are the choices of types a tenant's webhook is most
// often made for; each is at most the limit of 16.
var tenantEventPresets = []eventPreset{
	{"a study is archived and settled", []v1.EventType{evStudySettled}},
	{"anything that failed or was held", []v1.EventType{evFileQuarantined, evQuarantineAging, evAssociationFailed, evQRRefused, evCommitmentRefused,
		evWorklistRefused, evScrubFinding, evReplicaBehind, evStorageSpace, evQuota, evSenderHealth, evReceiverHealth, evWebhookHealth}},
	{"configuration changes", []v1.EventType{evConfigChanged, evSenderIdentified}},
}

// installationEventPresets are the same for an installation's webhook.
var installationEventPresets = []eventPreset{
	{"configuration changes", []v1.EventType{evConfigChanged}},
	{"keys, grants and tenants", []v1.EventType{evKeyChanged, evGrantChanged, evTenantChanged}},
	{"backups ended", []v1.EventType{evBackupEnded}},
}

// eventMeaning is the line of what each type reports; the body of each is in
// the events reference of the documentation.
var eventMeaning = map[v1.EventType]string{
	evAssociationFailed:   "a receiver turned callers away",
	evReceptionStep:       "a reception reached a step",
	evReceptionProgress:   "a reception's counts as it receives or archives, at most every 5 seconds; only when named",
	evFileQuarantined:     "a file was quarantined",
	evFilesDropped:        "a discard rule dropped files as they arrived",
	evQuarantineDecided:   "a quarantined file was released or rejected",
	evReceiverHealth:      "a receiver went up or down",
	evStorageSpace:        "a storage became nearly full, or recovered",
	evFramesAdded:         "a pass that gives older series their frame tables wrote or ended",
	evJobStep:             "a job was made or reached a state",
	evJobProgress:         "a running job's counts, at most every 10 seconds",
	evSenderHealth:        "a sender went up or down",
	evScrubFinding:        "a scrub recorded a finding, or cleared one",
	evCatalogChanged:      "a correction changed what the catalog shows",
	evCatalogRebuilt:      "a rebuild made a new catalog the one in use",
	evReplicaBehind:       "a replica fell behind its alert, or caught up",
	evStorageSwitched:     "a switch made a replica the primary, or was refused",
	evHoldChanged:         "a hold was placed or released",
	evRetentionClock:      "retention paused for a clock jump, or resumed",
	evQuarantineAging:     "what is held in quarantine passed its warning age or size",
	evSenderIdentified:    "a sender's allow-identified mark was set or cleared",
	evQuota:               "what is held against the storage quota passed its warning or bound",
	evStudyMoved:          "a study was filed under another patient",
	evPatientMerged:       "a patient was merged into another",
	evTopicsChanged:       "topics were added to or removed from a patient, study or series",
	evRejectionReceived:   "a sender's rejection note (IHE IOCM) arrived from a listed caller and waits to be applied",
	evRejectionApplied:    "a rejection note was applied: the instances it named are hidden by deletes",
	evRejectionIgnored:    "a rejection note came from a caller or with a title the receiver's policy does not list, and was archived as a document",
	evRejectionWithdrawn:  "a rejection note's deletes were undone, by a person or by a later withdrawal note",
	evRejectionExpired:    "a rejection note's instances not archived yet stopped being waited for",
	evStudySettled:        "a reception reached an end: what the arrival brought, once per arrival",
	evWebhookHealth:       "a webhook was paused, expired, disabled or active again",
	evQRRefused:           "a receiver refused Query/Retrieve attempts of a caller",
	evCommitmentRequested: "a receiver took a storage commitment request",
	evCommitmentAnswered:  "a storage commitment ended: delivered, or given up",
	evCommitmentRefused:   "a receiver refused a storage commitment request",
	evStepCreated:         "a worklist step was made",
	evStepUpdated:         "a worklist step's attributes were replaced or its status moved",
	evStepCanceled:        "a worklist step was canceled",
	evStepRemoved:         "a worklist step was removed by retention",
	evWorklistRefused:     "a receiver refused worklist or MPPS attempts of a caller",
	evMppsInProgress:      "a modality started a procedure step",
	evMppsCompleted:       "a procedure step was completed",
	evMppsDiscontinued:    "a procedure step was discontinued",
	evMppsExpired:         "a procedure step was removed at its keep time before its study was complete",
	evStudyCompleted:      "a completed procedure step's images are all archived or quarantined",
	evRetentionDue:        "a study became due under a retention rule",
	evKeyChanged:          "a key was asked for, made, renewed, extended, revoked or reinstated",
	evGrantChanged:        "a grant was set or removed",
	evTenantChanged:       "a tenant was made, changed or removed",
	evConfigChanged:       "a setting, receiver, storage or webhook changed",
	evDownloadReady:       "a download package that had to be prepared became ready",
	evDownloadExpired:     "a download package reached its end without being revoked",
	evDownloadRevoked:     "a download package's link was revoked",
	evDownloadGone:        "a download package will never serve: a member was deleted, replaced or edited, or its preparation failed",
	evStudyLinkMade:       "a study link was made: someone outside may read a study",
	evStudyLinkRevoked:    "a study link was revoked",
	evStudyLinkExpired:    "a study link reached its end without being revoked",
	evBackupEnded:         "a backup of the server's own ended: whole, failed or interrupted",
	evStudyPrepared:       "a study was prepared before its files arrive: its labels and stable id are set aside",
	evPreparedChanged:     "a waiting prepared patient or study was given another label or expiry, or the UID its files came with",
	evStudyFilled:         "a prepared study's first files were archived, under the id it was prepared with",
	evPreparedExpired:     "a prepared patient or study ended with no file archived for it",
	evPreparedRemoved:     "a waiting prepared patient or study was removed",
}

// groupAbout says, by group name, when its types fire and what a platform does
// with them, so a person marks a group knowing what will be delivered.
var groupAbout = map[string]string{
	"Reception":                 "A reception is one incoming transfer. These fire when one reaches a step, such as stored or done, when a discard rule drops files as they arrive, and when a receiver goes up or down.",
	"Archive and study settled": "These fire when an arrival ends and its study is settled, a storage fills or switches, a replica falls behind, a scrub finds something or a quota is passed.",
	"Quarantine":                "These fire when a file is held back, when someone releases or rejects it, and when what is held grows old or large.",
	"Jobs":                      "These fire when a background job is made or changes state, and, when named, with its running counts.",
	"Sending and Q/R":           "These fire when a sender goes up or down, its allow-identified mark changes, or a storage commitment is asked for or answered.",
	"Corrections":               "These fire when a correction changes what the catalog shows: a study filed under another patient, or patients merged; and when topics are added to or removed from a row.",
	"Rejection notes":           "These fire when a sender's rejection note (IHE IOCM) arrives, is applied, ignored or undone, or stops waiting for instances not archived yet. They name the note and its study's label, never a UID.",
	"Retention and holds":       "These fire when a hold is placed or released, the retention clock pauses or resumes, or a study becomes due.",
	"Worklist and MPPS":         "These fire for a scanner's procedure steps: a step made, updated, canceled or removed, and a modality starting, completing or dropping one.",
	"Download packages":         "These fire for a download package a platform asked for: ready when a prepared one can be fetched, then expired, revoked, or gone when it can never serve, so a platform waits for an event instead of asking again.",
	"Prepared studies":          "These fire for a study set aside before its files arrive: prepared, changed, removed or ended with nothing archived, and filled once its first images are archived, so a platform that keeps the id knows when the study is there.",
	"Study links":               "These fire when a link that opens a study in an outside viewer is made, revoked or expires. They name the link's id alone, so a platform knows who may read what from outside without asking again.",
	"Network refusals":          "These fire when a receiver turns a caller away: a failed association, or a refused Query/Retrieve, storage commitment or worklist request.",
	"Configuration":             "These fire when a setting, receiver, storage or webhook changes, and when a webhook itself is paused, expired or active again.",
	"The installation's feed":   "These fire when a key is made or changed, a grant set or removed, a tenant made or changed, the configuration changes, or a backup of the server's own ends.",
}

// presetAbout says, by preset name, what marking it picks and when it fires.
var presetAbout = map[string]string{
	"a study is archived and settled":  "Marks study-settled alone. It fires once when a study's arrival has ended: the usual cue that the study can be read.",
	"anything that failed or was held": "Marks the types that report trouble: a held file, a refused caller, a scrub finding, a replica behind, a full storage or quota, a sender, receiver or webhook that went down.",
	"configuration changes":            "Marks the types that report a changed setting, receiver, storage or webhook, or a sender's allow-identified mark.",
	"backups ended":                    "Marks backup-ended alone: it fires when a backup of the server's own ends, whole, failed or interrupted, with the reason of one that is not whole.",
	"keys, grants and tenants":         "Marks key-changed, grant-changed and tenant-changed: who may call the API, and which tenants exist.",
}

// eventRowAbout is the line under the screen about the row under the cursor:
// what marking it does and when it fires.
func (s eventTypesScreen) eventRowAbout(r eventRow) string {
	switch r.kind {
	case rowPreset:
		p := eventPresetsFor(s.inst)[r.index]
		text := presetAbout[p.name]
		if p.name == "configuration changes" && s.inst {
			text = "Marks config-changed: a setting, receiver, storage or webhook changed."
		}
		return "Preset: " + text + " It replaces what is marked now (" + plural(len(p.types), "type") + ")."
	case rowEvery:
		return "Every type: marks none, so the webhook delivers every type, with no limit, and types added to the archive later too. Reception progress is sent only when it is named."
	case rowGroup:
		g := eventGroupsFor(s.inst)[r.index]
		return g.name + ": " + groupAbout[g.name] + " Marking the group marks its " + itoa(int64(len(g.types))) + " types now; a type added to the group later is not added to a webhook made before it."
	}
	t := v1.EventType(v1.EventType_value[eventTypePrefix+strings.ToUpper(strings.ReplaceAll(r.word, "-", "_"))])
	return r.word + ": " + eventMeaning[t] + "."
}

// eventGroupsFor are the groups offered to a webhook of a tenant or of the
// installation.
func eventGroupsFor(inst bool) []eventGroup {
	if inst {
		return installationEventGroups
	}
	return tenantEventGroups
}

// eventPresetsFor are the presets offered to a webhook of a tenant or of the
// installation.
func eventPresetsFor(inst bool) []eventPreset {
	if inst {
		return installationEventPresets
	}
	return tenantEventPresets
}

// groupWords are the words of the types of the groups of a webhook's kind, in
// the order the groups list them: the choices of the form's field.
func groupWords(inst bool) []string {
	var out []string
	for _, g := range eventGroupsFor(inst) {
		for _, t := range g.types {
			out = append(out, eventWord(t))
		}
	}
	return out
}

// fieldMarksMsg is the answer of the screen that chose event types: the marks
// of the field it was opened for.
type fieldMarksMsg struct {
	field  int
	picked []bool
}

// applyMarks takes the marks of a field a screen of its own chose, and moves
// on as enter would.
func (f formScreen) applyMarks(c *ctx, m fieldMarksMsg) (screen, tea.Cmd) {
	if m.field < 0 || m.field >= len(f.fields) || len(m.picked) != len(f.fields[m.field].picked) {
		return f, nil
	}
	f.fields = slices.Clone(f.fields)
	f.fields[m.field].picked = m.picked
	f.msg, f.focus = "", m.field
	if m.field < len(f.fields)-1 {
		f.focus++
	} else {
		f.armed = true
	}
	return f.afterChange(c, m.field)
}

// eventsField is the form field of a webhook's event types: its words are the
// types of the groups, none marked means every type, and enter opens the
// screen that marks them by group, preset or one by one.
func eventsField(label string, inst bool, chosen []string) formField {
	words := groupWords(inst)
	fld := multiOf(label, "enter opens the groups and presets; none marked delivers every type but reception progress, up to 16 are named", words, nil, chosen)
	fld.noneText = "every type"
	fld.open = func(c *ctx, f formScreen, i int) tea.Cmd {
		return push(newEventTypesScreen(c, f, i, inst), nil)
	}
	return fld
}

// The kinds of row of the event types screen.
const (
	rowPreset = iota
	rowEvery
	rowGroup
	rowType
)

// eventRow is one line of the event types screen.
type eventRow struct {
	kind  int
	index int    // the preset or group
	word  string // for a type
}

// eventTypesScreen marks the event types of a webhook: the presets first, the
// choice of every type, then each group with its types and what each reports.
// Marking a group marks its types; marking a seventeenth type, or a group or
// preset that would pass the limit, is refused with the count said.
type eventTypesScreen struct {
	base
	form   formScreen
	field  int
	inst   bool
	rows   []eventRow
	marked map[string]bool
	cursor int
	msg    string
}

// newEventTypesScreen opens the marks of a form's field as the screen's own.
func newEventTypesScreen(c *ctx, f formScreen, field int, inst bool) eventTypesScreen {
	s := eventTypesScreen{base: base{c.newID()}, form: f, field: field, inst: inst, marked: map[string]bool{}}
	for _, w := range f.fields[field].chosenWords() {
		s.marked[w] = true
	}
	for i := range eventPresetsFor(inst) {
		s.rows = append(s.rows, eventRow{kind: rowPreset, index: i})
	}
	s.rows = append(s.rows, eventRow{kind: rowEvery})
	for gi, g := range eventGroupsFor(inst) {
		s.rows = append(s.rows, eventRow{kind: rowGroup, index: gi})
		for _, t := range g.types {
			s.rows = append(s.rows, eventRow{kind: rowType, index: gi, word: eventWord(t)})
		}
	}
	return s
}

// title is the heading.
func (eventTypesScreen) title(*ctx) string { return "Event types" }

// helpTopic is the webhooks' page.
func (eventTypesScreen) helpTopic() topic { return topicWebhooks }

// editing is false: the screen takes no text.
func (eventTypesScreen) editing() bool { return false }

// command is the command of the form under it.
func (s eventTypesScreen) command(c *ctx) string { return s.form.command(c) }

// keys lists the screen's keys.
func (eventTypesScreen) keys() []keyHelp {
	return []keyHelp{{"up/down", "move"}, {"space", "mark or unmark"}, {"enter", "keep the marks"}, {"esc", "leave as it was"}}
}

// count is how many types are marked.
func (s eventTypesScreen) count() int {
	n := 0
	for _, on := range s.marked {
		if on {
			n++
		}
	}
	return n
}

// eventWordsOf are the words of a list of types.
func eventWordsOf(types []v1.EventType) []string {
	out := make([]string, len(types))
	for i, t := range types {
		out[i] = eventWord(t)
	}
	return out
}

// toggle marks or unmarks the row under the cursor, refusing what would pass
// the limit.
func (s eventTypesScreen) toggle() eventTypesScreen {
	r := s.rows[s.cursor]
	s.msg = ""
	marked := map[string]bool{}
	for w, on := range s.marked {
		marked[w] = on
	}
	switch r.kind {
	case rowEvery:
		clear(marked)
	case rowPreset:
		clear(marked)
		for _, w := range eventWordsOf(eventPresetsFor(s.inst)[r.index].types) {
			marked[w] = true
		}
	case rowGroup:
		words := eventWordsOf(eventGroupsFor(s.inst)[r.index].types)
		all := true
		for _, w := range words {
			all = all && marked[w]
		}
		for _, w := range words {
			marked[w] = !all
		}
	case rowType:
		marked[r.word] = !marked[r.word]
	}
	n := 0
	for _, on := range marked {
		if on {
			n++
		}
	}
	if n > maxWebhookTypes {
		s.msg = "not marked: a webhook names at most " + itoa(maxWebhookTypes) + " types, and this would make " + itoa(int64(n)) + ". Unmark some, or choose every type."
		return s
	}
	s.marked = marked
	return s
}

// update moves, marks and leaves.
func (s eventTypesScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return s, nil
	}
	switch k.String() {
	case "up":
		s.cursor = max(s.cursor-1, 0)
	case "down":
		s.cursor = min(s.cursor+1, len(s.rows)-1)
	case "pgup":
		s.cursor = max(s.cursor-c.bodyHeight()/2, 0)
	case "pgdown":
		s.cursor = min(s.cursor+c.bodyHeight()/2, len(s.rows)-1)
	case "home":
		s.cursor = 0
	case "end":
		s.cursor = len(s.rows) - 1
	case "space":
		s = s.toggle()
	case "esc":
		return s, back(false, "")
	case "enter":
		fld := s.form.fields[s.field]
		picked := make([]bool, len(fld.choices))
		for i, w := range fld.choices {
			picked[i] = s.marked[w]
		}
		to, field := s.form.id, s.field
		return s, tea.Batch(back(false, ""), func() tea.Msg { return deliverMsg{to: to, msg: fieldMarksMsg{field: field, picked: picked}} })
	}
	return s, nil
}

// rowText draws one row: its mark, its words and, for a type, what it reports.
func (s eventTypesScreen) rowText(st styler, avail int, r eventRow, nameW int) string {
	box := func(on bool) string {
		if on {
			return "[x] "
		}
		return "[ ] "
	}
	switch r.kind {
	case rowPreset:
		p := eventPresetsFor(s.inst)[r.index]
		words := eventWordsOf(p.types)
		same := len(words) == s.count()
		for _, w := range words {
			same = same && s.marked[w]
		}
		return box(same) + "preset: " + p.name + st.faint("  ("+plural(len(words), "type")+")")
	case rowEvery:
		return box(s.count() == 0) + "every type" + st.faint("  (no limit; types added later are delivered too)")
	case rowGroup:
		g := eventGroupsFor(s.inst)[r.index]
		n := 0
		for _, w := range eventWordsOf(g.types) {
			if s.marked[w] {
				n++
			}
		}
		return box(n == len(g.types)) + st.bold(g.name) + st.faint("  ("+itoa(int64(n))+" of "+itoa(int64(len(g.types)))+")")
	}
	t := v1.EventType(v1.EventType_value[eventTypePrefix+strings.ToUpper(strings.ReplaceAll(r.word, "-", "_"))])
	return "    " + box(s.marked[r.word]) + padRight(r.word, nameW) + "  " + st.faint(trunc(eventMeaning[t], max(avail-8-nameW-2, 0)))
}

// view draws the count, the rows around the cursor, and why the last mark was
// refused.
func (s eventTypesScreen) view(c *ctx) []string {
	nameW := 0
	for _, r := range s.rows {
		if r.kind == rowType {
			nameW = max(nameW, width(r.word))
		}
	}
	count := "every type is delivered (none is marked, and there is no limit)"
	if n := s.count(); n > 0 {
		count = itoa(int64(n)) + " of " + itoa(maxWebhookTypes) + " types marked (a webhook names at most " + itoa(maxWebhookTypes) + ")"
	}
	head := append(wrap(count+". Space marks the row under the cursor; the body of each type is in docs/reference/events.md.", c.w), "")
	// What the row under the cursor does stays at the bottom, so each preset,
	// group and type is explained where it is chosen.
	foot := []string{""}
	for _, l := range wrap(s.eventRowAbout(s.rows[s.cursor]), c.w) {
		foot = append(foot, c.st.faint(l))
	}
	if s.msg != "" {
		foot = append(foot, c.st.bad(trunc(s.msg, c.w)))
	}
	room := max(c.bodyHeight()-len(head)-len(foot), 3)
	from := max(min(s.cursor-room/2, len(s.rows)-room), 0)
	lines := slices.Clone(head)
	for i := from; i < min(from+room, len(s.rows)); i++ {
		if i == s.cursor {
			lines = append(lines, c.st.reverse(fit("> "+s.rowText(styler{}, c.w-2, s.rows[i], nameW), c.w)))
		} else {
			lines = append(lines, "  "+s.rowText(c.st, c.w-2, s.rows[i], nameW))
		}
	}
	for len(lines) < len(head)+room {
		lines = append(lines, "")
	}
	return append(lines, foot...)
}
