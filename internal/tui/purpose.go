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
	"tenants":              "Each tenant is one independent archive. Open one to see what it holds and what may be done to it, or make a new one.",
	"keys":                 "A key is what a person or a system shows the API. Open one to see its grants, renew or revoke it, or make a new one.",
	"keys/requests":        "Requests from people who hold no key, waiting for you. What the asker wrote is their claim. Approve with the code they read out, or refuse with a reason.",
	"backup/run":           "Ask the server for a backup into its backup directory or bucket now; it goes on in the server and is listed with the others.",
	"backup/runs":          "The backups the server made into its backup directory or bucket, newest first, each proven whole or saying why not. One can be asked for now.",
	"backup/bucket":        "The bucket the server's own backups go to, in place of a directory. Set it, test it, or stop using it.",
	"backup/bucket/set":    "Set or change the bucket the server's own backups go to. It is tested before anything is saved.",
	"backup/bucket/test":   "The server writes a small object in the backup bucket, reads it back, compares and removes it, and says which step failed.",
	"backup/bucket/remove": "Stop using the backup bucket. Nothing in it is deleted.",
	"keys/blocks":          "The addresses and keys refused for a while because they kept failing. Lift one when its cause is fixed; a caller that keeps failing is blocked again.",
	"keys/key":             "One key: who holds it, when it ends and what it may do. Renew, extend, revoke or reinstate it from here.",
	"keys/key/grants":      "What this key may do: a role on a tenant or on the installation. A key with no grant is refused everything.",
	"settings":             "The installation's defaults, in areas you recognize. A tenant may override those marked so. Open an area, pick a setting, change it.",
	"settings/list":        "Every setting of the installation by name, with its value and where the value comes from. Pick one to change it.",
	"audit":                "Everything done on the installation: by which key, what, when and from where, newest first. Open an entry to read it whole.",
	"audit/keys":           "The public keys that sign the audit log. Anyone holding them can check the seal without trusting this server.",
	"audit/seal":           "Checks that the audit log has not been altered: each entry is chained to the one before it and signed.",
	"audit/checkpoints":    "The signed marks the audit log makes on its own, each fixing everything before it. A checkpoint can be verified outside the server.",
	"clocks":               "Retention counts time from the server's clock. A tenant whose clock jumped is paused until you confirm the time; nothing is disposed meanwhile.",
	"contexts":             "A context is a saved way to reach one server: its address and the file that holds your key. Switch to another without leaving.",
	"keys/mine":            "A key's holder renews it here before it ends: the new key is written to a file you choose and shown only once.",
	"events":               "The installation's own events as they happen: keys, grants, tenants and every change of configuration. It follows the server live.",
	"webhooks":             "A webhook delivers the installation's events to a URL a platform serves, signed, one at a time, in order. Add one or open one.",

	// A tenant.
	"tenant":             "What this tenant holds, and where to go next: pick a place with the arrows.",
	"tenant/setup":       "The first steps for a new tenant, in order. Each says what it is for; a step done is marked, and the next one is offered.",
	"tenant/status":      "How the tenant stands now: what it holds, files arriving, space used, the state of its receivers and senders, and what waits.",
	"tenant/settings":    "This tenant's settings in areas: receiving, de-identification, space, retention and more. Each shows whether the value is its own or inherited.",
	"tenant/grants":      "Who may do what on this tenant: each line is a key, its holder and its role (reader, writer, operator, admin or uploader). Add a grant or remove one.",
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
	"tenant/receiver/route/hits": "Which rule routed the receptions of this version of the rules or dropped files as they arrived, and how many, so a rule that never matches shows.",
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

	// The forms and steps a place opens to do something: each says what it
	// does and what to know before pressing enter.
	"tenants/new":                    "Make a tenant: one more independent archive, with its own catalog, storages, receivers and settings. It starts empty.",
	"keys/new":                       "Make a key for a person or a system, with the role it starts with. It is shown once, when it is made, and rights come only from grants.",
	"keys/key/rules":                 "Say where this key may be used from: the networks it is refused outside of, and the client certificate it must show. Empty lifts a rule.",
	"keys/key/renew":                 "Make a new key with this key's holder and roles, before this one ends. It is shown once, so the holder can switch to it.",
	"keys/key/extend":                "Move the end of this key to a later date, so it goes on working without a new secret.",
	"keys/key/revoke":                "Stop this key now: its next request is refused. Make a new key for whoever still needs one.",
	"keys/key/reinstate":             "A restore suspends the keys it brings back. Choose which of them should work again; the others stay suspended.",
	"audit/export":                   "Write the sealed audit entries and the checkpoints that cover them to a new file, with the public keys that check them outside the server.",
	"contexts/add":                   "Save a name for a server: its address and the path of the file that holds your key. The key itself is never saved here.",
	"backup":                         "Write the installation's databases, encrypted with its key file, to a new file. Checking and restoring it are done on the server's machine.",
	"tenant/grants/set":              "Give a key a role on this tenant, or change the one it holds. The role says what the key may do here, no more.",
	"tenant/grants/unset":            "Take a role away from a key on this tenant. The key keeps whatever other grants it holds.",
	"tenant/remove":                  "Unregister this tenant from the installation. Ask first what it still holds: the screen says what the removal does and what stays.",
	"tenant/reclaim":                 "Make a tenant that was handed to another installation writable again here, when no import of it followed.",
	"tenant/bag":                     "Check a bag written by a download against this tenant: which files are still the same bytes, which changed and which are gone.",
	"tenant/webhook/add":             "Send this tenant's events from now on to a URL a platform serves, signed, one at a time, in order. The secret is shown once.",
	"tenant/webhook/change":          "Change where this webhook delivers or which event types it sends. Events already delivered are not sent again.",
	"tenant/webhook/remove":          "Remove this webhook and its secrets. A delivery in flight finishes; nothing is delivered after it.",
	"tenant/webhook/rotate":          "Make a new secret for this webhook, shown once. The one before keeps signing for the overlap, so the platform can move over without a refusal.",
	"tenant/webhook/resume":          "Start delivering again after the webhook stopped, from where it stopped.",
	"tenant/webhook/skip":            "Move the webhook past the one event the platform keeps refusing, which holds back every event after it. That event is not sent again.",
	"tenant/worklist/add":            "Schedule one exam on a modality: the patient, the procedure and the station that will ask for it by Modality Worklist.",
	"tenant/worklist/json":           "Schedule one exam on a modality from its DICOM JSON, as a hospital system writes it, instead of the fields of the form.",
	"tenant/worklist/cancel":         "Cancel a scheduled step: no modality is answered it again. A step already completed or discontinued cannot be canceled.",
	"tenant/storage/add":             "Add a place for the archive's bytes: a directory below a root the installation names, or an S3 bucket that exists.",
	"tenant/storage/change":          "Change a storage's limit or credentials. Where its files are cannot change once it holds an archived file.",
	"tenant/storage/remove":          "Remove a storage's configuration. No file is deleted, and the server refuses one that holds archived files or that a receiver names.",
	"tenant/replica/attach":          "Make an empty storage a second copy of a primary one. The server copies what the primary holds, then every series archived from now on.",
	"tenant/replica/detach":          "Stop copying to a replica. No file is deleted: its files stay where they are.",
	"tenant/replica/backfill":        "Queue a job that copies to the replica every object of its primary that it does not yet hold verified.",
	"tenant/replica/recall":          "Ask archive-tier storages to bring objects back online, so later reads and jobs find them. A plain read starts no recall.",
	"tenant/replica/verify":          "List a random sample of a storage's objects with their keys, sizes and SHA-256, so a tool outside the server can hash and compare them.",
	"tenant/node/add":                "Add a DICOM node: another archive this tenant asks which studies it holds and pulls them from, with the AE titles both sides call by.",
	"tenant/node/new":                "Add a node: another archive this tenant asks which studies it holds, and pulls studies from. The program tries it before it is saved.",
	"tenant/node/change":             "Change a node's address, titles or limits. The program tries the change before it is saved.",
	"tenant/node/remove":             "Remove a node and its sealed credential. What was pulled from it stays; the server refuses while a retrieve of it runs.",
	"tenant/node/query":              "Ask a node which studies it holds. The answer carries the node's original values and is shown once, kept nowhere.",
	"tenant/node/retrieve":           "Pull whole studies in from a node through the receiver it names, so routing, de-identification and checks apply as to any arrival.",
	"tenant/receiver/add":            "Add a receiver, a way for data to come in: a DICOM listener, an upload endpoint or an import. It admits only the callers you list.",
	"tenant/receiver/change":         "Change what a receiver admits, where it writes and how it de-identifies. A change applies to what arrives after it.",
	"tenant/receiver/answers":        "Choose what a DICOM receiver answers when a peer queries or retrieves from it, and to whom.",
	"tenant/receiver/try":            "Run a profile version over this receiver's newest studies and see what it would hold. Nothing changes and no value is shown.",
	"tenant/receiver/onoff":          "Turn this receiver on or off. Off, it stops listening; on, it admits only the callers it lists.",
	"tenant/receiver/remove":         "Remove this receiver after the stores in flight end. Its receptions stay, and those in progress go on to their end.",
	"tenant/receiver/route/file":     "Make a new version of the routing rules from a file, as the command line writes one. It is kept until you activate it.",
	"tenant/receiver/route/activate": "Make this version of the routing rules the one the receiver runs, for what is received from now on.",
	"tenant/receiver/route/force":    "Run this version of the routing rules although the profile it names was not tried over the receiver's latest receptions.",
	"tenant/receiver/route/explain":  "Try each rule of a version on one file and see which rule decided it, and the comparison that did.",
	"tenant/receiver/route/dryrun":   "Try a version of the routing rules on the receiver's latest studies, beside the rules that routed them. Nothing changes.",
	"tenant/receiver/import":         "Read a folder under the receiver's root and hand each DICOM file in it to the receiver. Nothing in the folder is changed.",
	"tenant/sender/add":              "Add a sender, a place this tenant sends studies to: a DICOM peer or a DICOMweb server. The program tests it before it is saved.",
	"tenant/sender/change":           "Change where a sender sends and how. The program tests the change before it is saved.",
	"tenant/sender/onoff":            "Turn this sender on or off. Turned on, its queued jobs start sending.",
	"tenant/sender/identified":       "Let this sender also send instances that still identify a person: archived as received, or with a pixel risk accepted.",
	"tenant/sender/remove":           "Remove a sender and its sealed credential. Its ended jobs stay; the server refuses while a receiver, a rule or a job still uses it.",
	"tenant/reception/retry":         "Run the files of a failed reception again as a new reception, once the cause is mended.",
	"tenant/reception/discard":       "Remove the files of a failed reception that were not archived. The reception stays failed on record and cannot be run again.",
	"tenant/download":                "Fetch what you marked to a folder on this computer, one file for each instance, each checked against its SHA-256 as it arrives.",
	"tenant/package/new":             "Freeze a set of data as one archive behind one link that fetches without a key until it ends or is revoked.",
	"tenant/package/revoke":          "Stop a package's link now: its next request is answered gone. Make a new package for whoever should fetch again.",
	"tenant/dataset/new":             "Write down which instances a condition finds now, with each one's checksum, so a later study can name exactly the images it used.",
	"tenant/dataset/export":          "Make a download package of the very bytes a snapshot names. An instance replaced or deleted since is left out and named.",
	"tenant/dataset/delete":          "Remove a snapshot's list of instances. No file is removed, and the same list cannot be made again once the catalog has changed.",
	"tenant/study-link/new":          "Make a link that opens one study, read-only, in a DICOMweb viewer outside the archive. Whoever holds it reads the study without a key.",
	"tenant/study-link/revoke":       "End a study link now: its viewer is refused at its next request. Make a new link for whoever should go on.",
	"tenant/prepared/add":            "Prepare a study before its images are made: its labels, its ids and the Study Instance UID its files will carry.",
	"tenant/prepared/change":         "Change the label or the expiry of a prepared study that still waits for its files.",
	"tenant/prepared/remove":         "Remove a prepared study that still waits: its labels and its Study Instance UID are free again.",
	"tenant/prepared/patient/add":    "Prepare a patient alone, to have its id before a study is known.",
	"tenant/prepared/patient/change": "Change the label or the expiry of a prepared patient that still waits.",
	"tenant/prepared/patient/remove": "Remove a prepared patient that still waits and has no waiting study: its label is free again.",
	"tenant/send":                    "Send what you marked to a sender, as a job that keeps its place through a restart. The screen counts what will be sent first.",
	"tenant/edit":                    "Change header values of archived instances, as a recorded correction. The next screen shows everything it would change first.",
	"tenant/move":                    "File a study, with its series, under another patient of the tenant, as a recorded correction that can be undone.",
	"tenant/merge":                   "Merge a whole patient into another patient of the tenant, as one recorded correction that can be undone.",
	"tenant/batch":                   "Delete many studies or series at once, chosen by what you marked or by a filter. The next screen shows what would go.",
	"tenant/search/form":             "Write a condition on the header values of archived files, choose a level, and count what matches.",
	"tenant/search/export":           "Write one row for each match of the search to a new file, as CSV or JSON Lines. The file is readable by you only.",
	"tenant/search/save":             "Keep this search by name, with its level, condition and order, to run it again later. The condition is not shown in logs.",
	"tenant/search/unsave":           "Remove a saved search. Nothing archived changes.",
	"tenant/topic/add":               "Put short names on a patient, study or series so it can be found again. A topic grants nothing.",
	"tenant/topic/remove":            "Take topic names off a patient, study or series. Only the names change; nothing archived is touched.",
	"tenant/search/topics":           "Add topics to, or remove them from, every row the search finds, as a job, up to a bound.",
	"tenant/search/backfill":         "Fill a search attribute for data archived before it was added, as a job. Until it ends, a search naming the attribute is refused.",
	"tenant/search/attribute/add":    "Make one more public DICOM attribute searchable. Type to narrow the list; only attributes that can be added are offered.",
	"tenant/search/attribute/remove": "Stop one extra attribute being searchable. A job then deletes its values and frees its place.",
	"tenant/job/cancel":              "End a job now. What was done stays counted, and what was not sent can be sent again with a retry.",
	"tenant/job/retry":               "Make a new job that sends what an ended job did not, to the same sender.",
	"tenant/transfer/new":            "Copy or move a patient or a study to another tenant, through that tenant's own receiver, so its routing and checks apply.",
	"tenant/retention/add":           "Say how long a kind of data is kept at least and when it is due, and whether due studies are listed for review or deleted.",
	"tenant/retention/change":        "Change how long a rule keeps what it matches, or what happens when it is due. A removal of a period asks first.",
	"tenant/retention/dispose":       "Delete the studies that are due under a rule, the oldest first and none held. The next screen lists what would go.",
	"tenant/retention/clock":         "Retention paused because the clock moved by more than allowed. Read the time from a clock you trust and type it to go on.",
	"tenant/hold/place":              "Stop deletes, purges and retention disposal of what the hold covers, until it is released. A reason is recorded.",
	"tenant/hold/release":            "Release a hold: what it covered may be deleted and disposed of again, as other holds allow. A reason is recorded.",
	"tenant/rejection/undo":          "Show again the data a rejection note hid, as it was, and mark the note undone.",
	"tenant/correction/delete":       "Delete archived data as a recorded correction. The next screen shows what would go; the originals are kept for a grace period.",
	"tenant/correction/relabel":      "Give patients, studies or series new labels. The data is copied under the new label, then switched; nothing is lost.",
	"tenant/correction/replace":      "Put a de-identified held file in place of an archived instance with the same SOP Instance UID.",
	"tenant/correction/undo":         "Show a deleted correction's data again as it was, or stop a relabel that is still copying.",
	"tenant/correction/purge":        "Remove for good the bytes a correction hid or replaced, before its grace period ends. It cannot be undone.",
	"tenant/correction/allow":        "Let files naming a deleted value be archived again instead of held as deleted, as when a withdrawn consent is given again.",
	"tenant/jobs/deid":               "Check what a profile version would leave of each archived instance, or run it in memory over instances to see what it would hold.",
	"tenant/findings/scrub":          "Read every stored object again and compare it with the catalog's length and SHA-256. A scrub only reads.",
	"tenant/findings/rebuild":        "Make the catalog again from the storages, or build a shadow catalog and list how it differs. The compare changes nothing.",
	"tenant/templates/add":           "Name the rectangles of an image to blank for one device and size, starting from a sample whose pixels are never read or shown.",
	"tenant/template/remove":         "Delete a pixel template. Images of that device and size at risk of burned-in text are then held in quarantine.",
	"tenant/template/preview":        "Run the profile over sample files with this template and see whether it fit and which regions it filled. No pixel is shown.",
	"tenant/template/held":           "Decide, all at once, the held files of one device whose template is now in place. The screen counts them first.",
	"tenant/coverage/refresh":        "Queue a job that reads every series' metadata once and builds the coverage report of DICOM elements again.",
	"tenant/profile/rerun":           "Run a newer profile version over data already archived. A changed file becomes a new revision; the one before is kept until the purge.",
	"tenant/lookup/add":              "Add codes to a lookup table from a CSV of value and code. Each value is stored only as a keyed hash, never as given.",
	"tenant/deid/code":               "Go from a value you already hold to where its data is, through its codes. Only an admin may; every call is audited without the value.",
	"tenant/quarantine/decide":       "Decide every held file of the tenant at once: release, reject or replace. The screen counts them first and decides nothing before you confirm.",
	"tenant/held/release":            "Receive a held file again and check it as the first time. It is archived only if the check now passes.",
	"tenant/held/reject":             "Remove a held file's bytes for good. Its record stays, with the reason.",
	"tenant/held/replace":            "De-identify a held file as its receiver says and put it in place of an archived instance. The file leaves the quarantine.",
	"tenant/held/try":                "Run a profile version over a held file in memory, as a receiver would, and check every value it removed. Nothing is stored.",
	"tenant/upload":                  "Send DICOM files from this computer to the tenant through an upload receiver that lists your key.",
	"tenant/profile/effective":       "Show what a receiver runs: its profile stacked over the tenant's base profile, each element with the layer that decides it.",
	"tenant/profile/new":             "Make a new version of a profile from a document in the profile language. The version in force does not change until you say so.",
	"tenant/profile/inforce":         "Make a profile version the one a receiver runs. The change is tested on a sample file before it is saved.",
	"tenant/profile/try":             "Run a profile version over a sample file in memory and check every value it removed. Nothing is stored.",
	"tenant/profile/explain":         "For one file, show each element with the rule that decides it, how it selects it and the rules that match but do not decide.",
	"tenant/profile/diff":            "Show what changes from one profile version to another: the bases, the rules and their effect.",
}
