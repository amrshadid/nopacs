// SPDX-License-Identifier: Apache-2.0

package tui

// The topics of the worklist, of the installation's own events and of
// download links.
const (
	topicWorklist   topic = "worklist"
	topicInstEvents topic = "installationevents"
	topicLinks      topic = "links"
	// topicPackages is the page of download packages.
	topicPackages topic = "packages"
	// topicDatasets is the page of dataset snapshots.
	topicDatasets topic = "datasets"
	// topicStudyLinks is the page of study links.
	topicStudyLinks topic = "studylinks"
	// topicPrepared is the page of prepared studies and patients.
	topicPrepared topic = "prepared"
)

// pagesFeeds are the pages of the screens that schedule a modality's work,
// follow the installation's own changes and hand a file to whoever needs it
// without a key.
func pagesFeeds() map[topic]helpPage {
	return map[topic]helpPage{
		topicWorklist: {
			name: "worklist",
			what: []string{
				"The worklist is the procedure steps scheduled on the tenant's modalities. A platform writes each step as its order is placed; a DICOM receiver whose worklist block lists the modality answers it by Modality Worklist C-FIND, so the scanner shows the patient and the exam without anyone typing them.",
				"A step holds the order's values as its system holds them, never de-identified, since the modality writes them into its images. So this list shows only the step's id, status, modality and stations, whether its study arrived, and, to an operator whose key is not masked, when it was made and when it leaves. choosing values shows one step's values to such an operator, behind a warning, and the read is audited.",
				"How to schedule a modality and know when its study is complete: (1) on the screen of the receiver the modality talks to, choose worklist: mark worklist queries and MPPS, and list the modality as a caller with its stations, TITLE@CIDR=STATION; (2) here, a and the exam's patient, modality, station and start, or tab then the DICOM JSON form with the step's DICOM JSON, or the platform's own call; (3) the modality queries, performs the step and reports it by MPPS: the status moves to in progress, then completed; (4) the study's arrivals (tab on a study, then how it arrived) show the MPPS's instances arriving, and the event study-completed says the study is whole, which a webhook can deliver.",
				"A step is removed with its values worklist.keep after its study arrives, its MPPS ends or it is canceled, or worklist.expire after its scheduled start when it was never performed. The list follows the tenant's events, so a status moves as the modality reports.",
			},
			keys: []keyHelp{
				{"enter", "the step without its values: status, modality, stations, whether it arrived, and its times where answered; changes nothing"},
				{"f", "steps the status shown: every status, scheduled, in progress, completed, discontinued, canceled; changes nothing"},
				{"a", "a form of the common attributes: the patient's name and ID, the accession, the modality, the station chosen from those the receivers' worklists answer, and the start; the two identifiers the order needs are made; makes the step, scheduled; the values are never shown in the command or the bottom line"},
				{"J", "a form: the step's DICOM JSON pasted or typed, or a file that holds it (at most 32 KiB), for attributes the form of common ones does not have; makes the step, scheduled"},
				{"c", "the DICOM JSON form again, whose document replaces the step's attributes whole; a step that ended is changed no more"},
				{"x", "asks you to type the step's id, then cancels it: no modality is answered it again"},
				{"v", "reads the step with its values (its attributes, Study Instance UID and scheduled start), under a warning; audited; an operator whose key is not masked only"},
			},
			cmds: []keyHelp{
				cmd("nopacs worklist list <tenant> [--status scheduled]", "the steps without their values, and how many are at each status"),
				cmd("nopacs worklist create <tenant> --file STEP.json", "schedule a step from its DICOM JSON; - reads standard input"),
				cmd("nopacs worklist update <tenant> <step> --file STEP.json", "replace a step's attributes whole"),
				cmd("nopacs worklist cancel <tenant> <step>", "cancel a step"),
				cmd("nopacs worklist show <tenant> <step>", "one step with its values (operator, never a masked key)"),
				cmd("nopacs receiver update <tenant> <name> --wl-find --wl-mpps --wl-caller TITLE@CIDR=ST1", "turn the worklist on at a receiver"),
			},
			more: "docs/use/worklist.md",
		},
		topicInstEvents: {
			name: "installation events",
			what: []string{
				"The installation's own feed, as it happens: a key made, revoked, renewed, extended, suspended, blocked or expiring; a grant set or removed; a tenant made, removed or its state changed; and every change of configuration, the installation's and each tenant's (receivers, senders, storages, nodes, webhooks, routes, retention rules, profiles, settings), naming the tenant.",
				"Each line names ids, the acting key and the audit entry that records the change, never a key's value. Only an admin on the installation follows it. Choosing kind shown (tab) shows one kind of event at a time; enter opens the audit log where the entry is, the acting key's changes, so who did what is one key away.",
			},
			keys: []keyHelp{
				{"f", "steps the kind shown: every kind, keys, grants, tenants, configuration; changes nothing"},
				{"enter", "opens the audit log of the event's scope with the acting key's changes, the cursor on the event's entry when it is among them"},
				{"ctrl+p", "pauses the feed; ctrl+p again follows on from where it stopped"},
			},
			cmds: []keyHelp{
				cmd("nopacs tenant watch --installation", "follow the installation's feed, a line an event"),
				cmd("nopacs tenant watch --installation --type key-changed --json", "one kind of event, as JSON documents"),
				cmd("nopacs audit list --key-id <id>", "the entries of the key that acted"),
				cmd("nopacs webhook create @installation <name> <url>", "deliver the installation's feed to a platform"),
			},
			more: "docs/reference/events.md",
		},
		topicLinks: {
			name: "download links",
			what: []string{
				"A download link is a URL any HTTP client fetches without a key (a browser, curl, a pipeline's node) for a few minutes: one instance's file, or each instance of a series. It is checked at every fetch as the key that made it: revoking that key, or removing its grant, ends every link it made at once.",
				"A link is a credential: whoever holds it fetches the file until it ends. Hand it only to whom the fetch is meant for. The program never writes it to a log or into the command shown beside the screen. The local socket's operator holds no key to revoke, so links are made only with a key over the network; a masked key makes none for a series archived as received.",
			},
			keys: []keyHelp{
				{"L", "on a series or instance row: makes the links, shows each joined to the server's address with when they end, and copies the first to the clipboard where the terminal allows it (OSC 52)"},
				{"esc", "leaves the links; they stay valid until they end"},
			},
			cmds: []keyHelp{
				cmd("nopacs series link <tenant> <patient>/<study>/<series>", "a link for each instance of a series"),
				cmd("nopacs series link <tenant> <patient>/<study>/<series> --instance ID --lifetime 5m", "one instance's link, for five minutes"),
			},
			more: "docs/use/links.md",
		},
		topicPackages: {
			name: "download packages",
			what: []string{
				"A download package is a set (a patient, a study, a series, or what a search finds) frozen when it is made and served as one archive, a tar or a ZIP of stored files, behind one link that needs no key. A platform built on the archive hands the link to its user's browser or tool, which fetches straight from the archive and resumes a cut transfer by range.",
				"A package is made in steps: pick what it holds and its shape, then a plan shows the files, the bytes and the exact length of each archive the server will serve, and what it leaves out; only then is the package made, and its link drawn once on a screen of its own. The server keeps only the link's hash, so a link that is lost cannot be shown again: make another package.",
				"A package is ready (served), preparing (its bytes are being written; its link answers 503 until it is ready), gone (a member was deleted, replaced or edited since: its link answers 410 and a new package is made), revoked or ended. A key sees the packages it made; an admin on the tenant sees every package. The local socket's operator holds no key, so it makes none.",
			},
			keys: []keyHelp{
				{"a", "make a package: asks what it holds and its shape, then shows the plan before anything is made"},
				{"enter", "the selected package: where it stands, what it holds, its life and what it left out"},
				{"r", "revoke the selected package: asks for its id; its link answers 410 Gone at once and a transfer under way is cut"},
			},
			cmds: []keyHelp{
				cmd("nopacs dataset package create <tenant> <patient>/<study> --lifetime 2d", "make a package, with its plan first"),
				cmd("nopacs dataset package list <tenant>", "the packages"),
				cmd("nopacs dataset package revoke <tenant> <id> --yes", "end a link now"),
			},
			more: "docs/use/packages.md",
		},
		topicDatasets: {
			name: "dataset snapshots",
			what: []string{
				"A dataset snapshot is a list that never changes: the instances a search or a list of UIDs named at one moment, each with the SHA-256 and size of its bytes, its revision and the profile that de-identified it. Make one before a model is trained or a study run, and which images it used has an exact answer later.",
				"One digest stands for the whole list. Put it in a paper or beside the model: whoever keeps the list checks it with sha256sum, without the archive.",
				"A snapshot copies no file and keeps none. A delete, a purge, a hold and a retention rule act as if it did not exist. Its instances are current (the same bytes are served), superseded (replaced or edited since), withdrawn (deleted) or offline (the same bytes, out of reach now). To keep the files, export the snapshot: a download package of those very bytes, which names what it lacks.",
			},
			keys: []keyHelp{
				{"a", "make a snapshot of what a search finds (operator)"},
				{"enter", "the selected snapshot: its moment, its size, its digest and its making"},
				{"i", "on a snapshot: its instances, and what became of each"},
				{"e", "on a snapshot: export its files as a download package, with the plan first"},
				{"d", "on a snapshot: delete the list, and no file; asks for its id (operator)"},
			},
			cmds: []keyHelp{
				cmd("nopacs dataset snapshot create <tenant> --search 'Modality == \"MR\"'", "make one"),
				cmd("nopacs dataset snapshot resolve <tenant> <id>", "what became of each instance"),
				cmd("nopacs dataset snapshot members <tenant> <id> --lines", "the list, as its digest is of it"),
				cmd("nopacs dataset package create <tenant> --snapshot <id> --layout bagit", "export the files"),
			},
			more: "docs/use/datasets.md",
		},
		topicPrepared: {
			name: "prepared studies",
			what: []string{
				"A prepared study or patient is made before any of its files arrive: labels and stable ids set aside, so a platform knows where the images will be. A prepared study is found by its Study Instance UID, one the server makes and shows once, or one given.",
				"Files with that UID that arrive at a receiver that accepts given labels (the switch on the receiver's edit form) are archived under the prepared labels and ids. A receiver without it holds them.",
				"Until its first file is archived a record is in no catalog: DICOMweb and C-FIND do not find it. A series cannot be prepared. A record is waiting, then filled, or expired when nothing arrived in time.",
			},
			keys: []keyHelp{
				{"a", "prepare: a study asks for the patient, the study label, optionally the UID, and how long; a patient for its label"},
				{"e", "change the label or the expiry of a waiting record"},
				{"d", "remove a waiting record: asks for its id and a reason"},
				{"enter", "the selected record: where it stands, what it is filed under and its life; changes nothing"},
				{"f", "steps the state shown: every state, waiting, filled, expired; changes nothing"},
				{"p", "from the studies, the prepared patients; changes nothing"},
			},
			cmds: []keyHelp{
				cmd("nopacs receiver update <tenant> <receiver> --accept-given-labels", "archive a prepared study's files under its labels"),
				cmd("nopacs prepared study create <tenant> <patient>/<study>", "prepare a study and print its UID once"),
				cmd("nopacs prepared study list <tenant> --state waiting", "what still waits for files"),
				cmd("nopacs prepared study remove <tenant> <id> --reason TEXT --yes", "free its labels and UID"),
			},
			more: "docs/use/prepared-studies.md",
		},
		topicStudyLinks: {
			name: "study links",
			what: []string{
				"A study link opens one study, read-only, in a DICOMweb viewer outside the archive, until it ends or is revoked. A platform built on the archive makes it with its own key and gives it to its user's viewer, so the platform's key never reaches a browser.",
				"The link is drawn once, on a screen of its own: the server keeps only its SHA-256. A viewer takes it as its DICOMweb root, or takes the tenant's root with the token in a header. It opens the study as the archive holds it: a series that arrives later is seen, a relabel keeps the link, a deleted study is not found.",
				"Links are off until an admin of the tenant sets study-link.enabled to true in the tenant's settings. Set back to false, it stops every open link at once, and those that have not expired open again when it is turned on.",
				"A link is open, revoked or expired, and is listed for a day after its end. It reads as the key that made it and ends with that key. A key sees the links it made; an admin on the tenant sees every link.",
			},
			keys: []keyHelp{
				{"a", "make a link: asks for the study, how long and what for, then draws the link once"},
				{"enter", "the selected link: where it stands, the study it opens and its life"},
				{"r", "revoke the selected link: asks for its id; its viewer is refused at once"},
			},
			cmds: []keyHelp{
				cmd("nopacs setting set study-link.enabled true --tenant <tenant>", "let the tenant make and serve links"),
				cmd("nopacs study link create <tenant> <patient>/<study> --lifetime 2d", "make a link"),
				cmd("nopacs study link list <tenant> <patient>/<study>", "who may read a study from outside now"),
				cmd("nopacs study link revoke <tenant> <id> --yes", "end a link now"),
			},
			more: "docs/use/study-links.md",
		},
	}
}
