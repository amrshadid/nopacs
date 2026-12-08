// SPDX-License-Identifier: Apache-2.0

package tui

import "strings"

// purposeMinHeight is the least terminal height that has room for the line of
// what a screen is for: a shorter one keeps its rows for the screen.
const purposeMinHeight = 20

// maxPurposeRows is the most lines the purpose takes; a longer text ends in an
// ellipsis, so the screens keep their room.
const maxPurposeRows = 2

// purposeOwner is a screen that says what it is for itself, because it is
// opened from a row or a step and stands for no place of the registry.
type purposeOwner interface{ ownPurpose() string }

// purposeText is what the screen on top says it is for, from its place, or ""
// for a screen that explains itself in its body (a form, with its
// introduction; the home menu, with its summary) or that no place stands for.
func purposeText(c *ctx, s screen) string {
	switch s.(type) {
	case formScreen, helpScreen:
		return ""
	}
	// A screen a list or a flow opens is no place of its own; it carries what
	// it is for.
	if o, ok := s.(purposeOwner); ok {
		if text := o.ownPurpose(); text != "" {
			return text
		}
	}
	ref, ok := c.placeOf(s.sid())
	if !ok {
		return ""
	}
	p, ok := placeByID(ref.id)
	if !ok {
		return ""
	}
	return fill(p.Purpose, ref.args)
}

// purposeLines are the lines drawn under the title: what the screen is for,
// folded to the width, at most maxPurposeRows of them.
func (m model) purposeLines() []string {
	c := m.c
	if c.h < purposeMinHeight {
		return nil
	}
	text := strings.TrimSpace(clean(purposeText(c, m.top())))
	if text == "" {
		return nil
	}
	lines := fold(text, c.w)
	if len(lines) > maxPurposeRows {
		lines = lines[:maxPurposeRows]
		lines[maxPurposeRows-1] = trunc(lines[maxPurposeRows-1]+" "+ellipsis, c.w)
	}
	for i, l := range lines {
		lines[i] = c.st.faint(trunc(l, c.w))
	}
	return lines
}

// syncChrome works out how many lines the screen on top gives to the command
// and to its purpose, so its body is that many lines shorter.
func (m model) syncChrome() {
	m.c.hintRows = len(m.hintLines())
	m.c.purposeRows = len(m.purposeLines())
}

// placePurposes is what each place is for, by the place's id: the sentence
// drawn under the title of its screen, which says what it holds or does and
// what a person can do from it.
var placePurposes = map[string]string{
	"home": "Pick what to work on: a line opens its screen, and a number opens it at once.",

	// The installation.
	"tenants":           "Each tenant is one independent archive. Open one to see what it holds and what may be done to it, or make a new one.",
	"keys":              "A key is what a person or a system shows the API. Open one to see its grants, renew or revoke it, or make a new one.",
	"keys/requests":     "Requests from people who hold no key, waiting for you. What the asker wrote is their claim. Approve with the code they read out, or refuse with a reason.",
	"keys/key":          "One key: who holds it, when it ends and what it may do. Renew, extend, revoke or reinstate it from here.",
	"keys/key/grants":   "What this key may do: a role on a tenant or on the installation. A key with no grant is refused everything.",
	"settings":          "The installation's defaults, in areas you recognize. A tenant may override those marked so. Open an area, pick a setting, change it.",
	"settings/list":     "Every setting of the installation by name, with its value and where the value comes from. Pick one to change it.",
	"audit":             "Everything done on the installation: by which key, what, when and from where, newest first. Open an entry to read it whole.",
	"audit/keys":        "The public keys that sign the audit log. Anyone holding them can check the seal without trusting this server.",
	"audit/seal":        "Checks that the audit log has not been altered: each entry is chained to the one before it and signed.",
	"audit/checkpoints": "The signed marks the audit log makes on its own, each fixing everything before it. A checkpoint can be verified outside the server.",
	"clocks":            "Retention counts time from the server's clock. A tenant whose clock jumped is paused until you confirm the time; nothing is disposed meanwhile.",
	"contexts":          "A context is a saved way to reach one server: its address and the file that holds your key. Switch to another without leaving.",
	"keys/mine":         "A key's holder renews it here before it ends: the new key is written to a file you choose and shown only once.",
	"events":            "The installation's own events as they happen: keys, grants, tenants and every change of configuration. It follows the server live.",
	"webhooks":          "A webhook delivers the installation's events to a URL a platform serves, signed, one at a time, in order. Add one or open one.",

	// A tenant.
	"tenant":             "What this tenant holds, and where to go next: pick a place with the arrows.",
	"tenant/setup":       "The first steps for a new tenant, in order. Each says what it is for; a step done is marked, and the next one is offered.",
	"tenant/status":      "How the tenant stands now: what it holds, files arriving, space used, the state of its receivers and senders, and what waits.",
	"tenant/settings":    "This tenant's settings in areas: receiving, de-identification, space, retention and more. Each shows whether the value is its own or inherited.",
	"tenant/grants":      "Who may do what on this tenant: each line is a key, its holder and its role (reader, writer, operator or admin). Add a grant or remove one.",
	"tenant/audit":       "Everything done on this tenant: by which key, what, when and from where, newest first. Open an entry to read it whole.",
	"tenant/seal":        "Checks that this tenant's audit log has not been altered: each entry is chained to the one before it and signed.",
	"tenant/checkpoints": "The signed marks the tenant's audit log makes on its own, each fixing everything before it, so a change after it shows.",
	"tenant/export":      "Hand this tenant to another installation: it becomes read-only and its database is written, encrypted, to a file. A command does it.",

	// Webhooks and the worklist.
	"tenant/webhooks":           "Each webhook sends this tenant's events to a URL a platform serves, signed, in order. Add one, or open one to test it or see its deliveries.",
	"tenant/webhook":            "One webhook: where it delivers, which event types it sends, how it is doing and what to do if it stopped.",
	"tenant/webhook/test":       "The result of sending a test event to the webhook's URL: the answer it gave, or why none came.",
	"tenant/webhook/deliveries": "The deliveries of this webhook, newest first: each event sent and the answer the platform gave.",
	"tenant/worklist":           "The procedure steps scheduled for the tenant's modalities. A scanner asking by Modality Worklist is shown the patient and exam from here.",
	"tenant/worklist/step":      "The values one scheduled step gives a scanner that asks for its worklist: the patient, the exam and the modality.",

	// Storages and replicas.
	"tenant/storages":       "A storage is where the archive's bytes live: a directory or a bucket. Open one for its space and care, or add one.",
	"tenant/storage":        "One storage: where it is, how full, how it is cared for. Test it, change it, add a replica of it or move to another.",
	"tenant/storage/move":   "Moving off this storage, step by step: attach a new one, copy what it lacks, wait, then switch. Each step can be left and resumed.",
	"tenant/storage/test":   "The result of writing a small object to the storage, reading it back and removing it: it shows what the server can do there.",
	"tenant/replicas":       "A replica is a second storage kept in step with a primary one. Attach an empty storage, wait for it, and it can take over.",
	"tenant/replica/repair": "What a scrub found that differs between this storage and its primary. Each finding is repaired only when you ask.",
	"tenant/replica/switch": "What switching would do: the replica becomes the primary and receivers writing to the old one refuse new data meanwhile.",

	// Nodes, receivers, senders.
	"tenant/nodes":               "A node is another archive this tenant asks which studies it holds, and pulls from. Add one, try it, or ask it a question.",
	"tenant/node":                "One node: its address and AE title, what the server saw when it last tried it. Try it, ask it, or pull studies from it.",
	"tenant/node/echo":           "The result of trying the node from the server: an echo, then a search that matches nothing. Nothing was pulled in.",
	"tenant/receivers":           "A receiver is how data comes in: a DICOM listener, an upload endpoint or an import. Closed until you list who may send.",
	"tenant/receiver":            "One receiver: who may send to it, where it writes, how it routes and de-identifies. Change it or turn it on or off from here.",
	"tenant/receiver/naming":     "How this receiver labels what it archives: the patient, study and series labels that replace the original names, and the rule that makes them.",
	"tenant/receiver/routes":     "The rules that send each file this receiver gets to a storage, by what the file says. The running version of the rules is marked.",
	"tenant/receiver/rule-set":   "One version of this receiver's routing rules, rule by rule, and whether it is the one running.",
	"tenant/receiver/versions":   "Every version of this receiver's routing rules. One runs; a new version is made from one of these and kept until you activate it.",
	"tenant/receiver/route/new":  "Make a new version of the routing rules: add, move or remove rules, then try it on the archive before it is activated.",
	"tenant/receiver/route/hits": "Which rule routed the receptions of this version of the rules, and how many, so a rule that never matches shows.",
	"tenant/senders":             "A sender is a place this tenant sends studies to: a DICOM peer or a DICOMweb server. Add one, test it, or send to it.",
	"tenant/sender":              "One sender: where it sends, how, and whether it may send identified data. Test it, change it or turn it on or off.",
	"tenant/sender/test":         "The result of testing the sender from the server: whether the peer answered, and where a step stopped if it did not.",

	// Receptions and the catalog.
	"tenant/receptions":       "A reception is one incoming transfer from one sender: files received, archived, duplicate or held in quarantine. Newest first.",
	"tenant/receptions/of":    "The receptions of one receiver, newest first: how many files came, were archived, were duplicates or were held.",
	"tenant/reception":        "One reception: its files, its step, its timing and where it came from. A stuck one can be retried or discarded.",
	"tenant/catalog":          "The archive as a researcher sees it: patients, each with studies, series and instances. Labels are the de-identified names.",
	"tenant/patient":          "The studies of one patient. Open a study for its series; mark studies to download, send or correct them.",
	"tenant/study":            "The series of one study. Open a series for its instances; mark series to download, send or correct them.",
	"tenant/series":           "One series: its modality, size and instances. Read its headers, get download links, or see how it arrived.",
	"tenant/series/instances": "The instances of one series, the DICOM files. Open one to read its header, element by element.",
	"tenant/series/header":    "The header of one instance: each DICOM element with its tag, name and value. Patient names are the de-identified ones.",
	"tenant/series/links":     "Links anyone can fetch for a few minutes without a key, made as you. Revoking your key ends every link at once.",
	"tenant/ingest":           "How this study arrived: the receptions that brought its files. Open one to see its steps and where each file went.",
	"tenant/selection":        "What you have marked in the catalog and search results. From here download it, send it, transfer it or delete it as a batch.",
	"tenant/search":           "Search headers instead of walking the catalog: pick attributes, add conditions, count the matches and open the results.",
	"tenant/search/saved":     "Searches kept by name in this tenant: yours, and the ones shared with every key that has a grant. Enter runs one under your own key; d removes one.",
	"tenant/topics":           "The topic names in use in this tenant, with their level and how many rows hold each. A topic grants nothing.",
	"tenant/topic":            "The topics of one patient, study or series, with when and by which key each was added. A topic grants nothing.",
	"tenant/search/results":   "The patients, studies, series or instances whose headers match your conditions, with how many match. Mark rows, then use the selection.",

	// Jobs, transfers.
	"tenant/jobs":         "A job is work the server does in the background and keeps through a restart: sending, importing, scrubbing, deleting. Open one for its progress.",
	"tenant/jobs/of":      "The jobs that send to one sender, newest first, with their progress and what was sent or refused.",
	"tenant/job":          "One job: its state, its progress, its timing and the counts of what was done. Cancel or retry it from here.",
	"tenant/job/failures": "What failed in this job, one line each, with the reason. Nothing here was lost: a retry tries these again.",
	"tenant/job/units":    "The units this import was split into, each with its own state, so you see which were read and which stopped.",
	"tenant/job/files":    "The files this import looked at, each with what became of it.",
	"tenant/job/report":   "What the retrieve pulled in: each study with its state and the files that came, as the receiver took them.",
	"tenant/job/targets":  "The targets of a batch delete, each with its outcome and the correction that recorded it.",
	"tenant/transfers":    "A transfer copies or moves a patient or study to another tenant, keeping both archives whole. Each shows how far it has come.",
	"tenant/transfer":     "One transfer: what was asked, where it goes and how far it has come: instances copied, confirmed in the target, waiting or failed.",

	// Retention, holds, corrections.
	"tenant/retention":        "How long this tenant keeps data and what happens next: its clock, its rules, what is due and what a hold protects.",
	"tenant/retention/rules":  "A rule says how long a kind of data is kept and what happens after: a review, or a deletion. Add a rule or open one.",
	"tenant/retention/rule":   "One rule: what it matches, how long it keeps the data and what follows. Change it, or remove it; a removal asks first.",
	"tenant/retention/remove": "What removing this rule would do: which data stops being governed by it. Nothing changes until you confirm.",
	"tenant/retention/due":    "The studies whose retention time has passed. Nothing is removed by this list: you review them, or dispose of them, as you choose.",
	"tenant/holds":            "A hold stops disposal of what it covers, whatever a rule says, until it is released. Placing and releasing both record a reason.",
	"tenant/hold":             "One hold: what it covers, why it was placed and whether it is active. Releasing it records a reason too.",
	"tenant/corrections":      "A correction is a recorded change to what is archived: delete, relabel, replace, edit or move. Each is previewed and can be undone.",
	"tenant/correction":       "One correction: what it changed, why, and whether the originals are still kept. Undo it, or purge the originals for good.",
	"tenant/rejections":       "A rejection note is a sender's word that instances it sent are wrong. Each applied note hides them through ordinary deletes, undone together.",
	"tenant/rejection":        "One rejection note: who sent it, each instance it named with its outcome, and the correction that hid it. Undo it during the grace period.",

	// De-identification and care.
	"tenant/findings":         "What a scrub found that does not match the catalog: missing, damaged or unknown objects. Nothing changes until you repair.",
	"tenant/templates":        "A pixel template names the rectangles to blank out on one device's images, where burned-in text is known to sit.",
	"tenant/template":         "One pixel template: the device and image size it applies to, and the rectangles it blanks. Change it, preview it on samples, or remove it.",
	"tenant/template/change":  "The rectangles of this template. Add, edit or remove one, then preview on samples; nothing is saved before you confirm.",
	"tenant/coverage":         "Every DICOM element the archive holds, by tag, with how many instances carry it, so a profile can be checked against what is there.",
	"tenant/lookup":           "A lookup table gives chosen codes to original values, such as a study's own subject codes. Only names and counts are shown here.",
	"tenant/quarantine":       "Files the archive would not accept as they came: not DICOM, a value de-identification could not remove, a conflict. You decide each.",
	"tenant/held":             "One held file: why it was refused and what it holds. Release it, reject it or replace it; nothing is archived until you decide.",
	"tenant/held/header":      "The header of a held file, element by element, as it came. Values here are the original ones: they are not de-identified.",
	"tenant/uploads":          "The latest uploads to this tenant through its upload receivers, newest first, with how many files each archived or held.",
	"tenant/profiles":         "A profile says what is removed, replaced or kept in every file before it is archived. Open one for its versions, or make one.",
	"tenant/profile":          "The versions of this profile, newest first; the one in force is marked. Make a new version, try one on a file, or put one in force.",
	"tenant/profile/version":  "One version of the profile: the rules it holds and what it does to a file. Try it, compare it or put it in force.",
	"tenant/profile/edit":     "Edit the profile's rules one at a time, from the DICOM dictionary. Saving makes a new version; the one in force does not change.",
	"tenant/profile/document": "Edit the whole profile document in your editor. Saving makes a new version; the one in force does not change until you say so.",
}
