package tui

// pagesData are the pages about data coming in and being read: nodes,
// receivers, senders, jobs, receptions, quarantine, storages, the catalog and
// search.
func pagesData() map[topic]helpPage {
	return map[topic]helpPage{
		topicNodes: {
			name: "DICOM nodes",
			what: []string{
				"This screen holds the DICOM nodes this tenant talks to, in three directions. A receiver (in) may send studies in: it listens on a port under an AE title. A sender (out) is a peer it sends studies to: a host, a port and the AE title it calls. A node (pull) is another archive it asks which studies it holds and pulls whole studies in from: a DICOM peer or a DICOMweb service.",
				"The dot and word in the HEALTH column say whether the node is up, starting, off or down; for a node, the result of the last try made in this study, or \"not tried\". The pane under the table says who may call a receiver, where a sender sends, or how a node is asked and which receiver its studies land through.",
			},
			keys: []keyHelp{
				{"enter", "its settings, and routes (receivers) or limits (senders); changes nothing"},
				{"t", "tries a sender's peer step by step, or a node (a C-ECHO, or a search for one study); a failing step is a result, not an error"},
				{"e", "asks you to type the node's name, then switches it on or off"},
				{"w", "the receptions of a receiver, or the jobs of a sender, narrowed to this node"},
				{"a", "a guided form: the kind (a DICOM, DICOMweb or import receiver, a sender, or a node to pull from) and the name, then what that kind needs, its storage, profile version and receiver chosen among the tenant's; a receiver or sender starts switched off"},
				{"Q", "on a node: asks it which studies, series or instances match a condition; shows its ORIGINAL values, kept nowhere (an operator, never a masked key)"},
				{"R", "on a node: pulls whole studies in from it, as a job (an operator, never a masked key)"},
				{"c", "changes the node: a receiver's storage, de-identification, forwarding, AE title, port, callers and Query/Retrieve; a sender's peer, sign-in, TLS and limits; a node's address, AE titles, model, method, receiver, bounds and sign-in; only what you change is sent (an admin; a node or sender never to a masked key)"},
				{"d", "asks you to type the node's name, then removes it; a receiver's receptions stay, what a node pulled in stays, and a node with a retrieve not ended is refused"},
			},
			cmds: []keyHelp{
				cmd("nopacs receiver list <tenant>", "the nodes that send in"),
				cmd("nopacs sender list <tenant>", "the nodes it sends out to"),
				cmd("nopacs sender test <tenant> <name>", "try the connection to a peer"),
				cmd("nopacs receiver update <tenant> <name> --enabled", "switch a receiver on (--enabled=false switches it off)"),
				cmd("nopacs node list <tenant>", "the nodes it pulls from"),
				cmd("nopacs node create <tenant> <name> --host H --port N --called-aet T --calling-aet T --receiver R", "add a DICOM node (a DICOMweb one takes --url and --authentication)"),
				cmd("nopacs node echo <tenant> <name>", "try a node"),
			},
			more: "docs/use/receiving.md, docs/use/sending.md and docs/use/pulling.md",
		},
		topicQuery: {
			name: "asking a node",
			what: []string{
				"Asking a node says which studies, series or instances another archive holds that match a condition, without pulling anything in. The node answers with ORIGINAL values: its patients' names and identifiers as it holds them, never de-identified.",
				"The answers are shown on one screen and kept nowhere: not on disk, not in a log, not in the audit log, which records only the node, the level and how many matched. Leaving the screen forgets them. A masked key is never offered it, since the answers are original values.",
				"The condition is an \"and\" of attributes by keyword: PatientID == \"P-0042\" and StudyDate >= 2024-01-01. Allowed: ==, in, >= and <= or between on dates and times, like with * and ?, and present. Not allowed: or, not and catalog fields. A series query names its study; an image query its series too.",
			},
			keys: []keyHelp{
				{"enter", "on the form: next field, then asks the node; the pane under the results holds every attribute of the selected match"},
				{"x", "on a study row: marks it for a retrieve, kept in this screen only"},
				{"a", "marks every study, or none when all are marked"},
				{"R", "pulls the marked studies in (or the one under the cursor when none is marked): asks for a reason, then opens the job live (an operator)"},
				{"esc", "leaves the results, forgetting them, and returns to the form to refine the condition"},
			},
			cmds: []keyHelp{
				cmd("nopacs node query <tenant> <node> '<condition>' --level study", "ask a node"),
				cmd("nopacs node query <tenant> <node> '<condition>' --fields StudyDescription --limit 50", "more attributes, fewer matches"),
				cmd("nopacs node query <tenant> <node> '<condition>' --hide PatientName", "blank an attribute in what is shown"),
			},
			more: "docs/use/pulling.md",
		},
		topicRetrieve: {
			name: "pulling studies in",
			what: []string{
				"A retrieve pulls whole studies in from a node as a job, one study per unit, at most as many at once as the node allows. Each file comes in through the receiver the node names, so routing, de-identification, quarantine and checksums apply as to any arrival.",
				"The studies are named by the node's own Study Instance UIDs, marked in a query or typed. The server keeps them sealed until the job ends and never shows them again; the report names studies by the UID this archive gave them. A retrieve job is never retried: ask again with a new one.",
				"The report says, for each study, how many instances the node said it holds and sent, and how many were received, archived, found already held or quarantined. A study that differs from what was expected is marked, with why; with verify instances, each instance the catalog lacks is listed by its archived UID.",
			},
			keys: []keyHelp{
				{"enter", "on the form: next field, then pulls; on the report, opens the study under the cursor"},
				{"R", "on a retrieve job: its report; the report follows the job while it runs"},
				{"c", "on the job: cancels it; what already arrived stays"},
			},
			cmds: []keyHelp{
				cmd("nopacs node retrieve <tenant> <node> --study UID --reason TEXT", "pull studies in"),
				cmd("nopacs node retrieve <tenant> <node> --from-query '<condition>' --verify-instances --reason TEXT", "pull the studies a query matches now"),
				cmd("nopacs job report <tenant> <id>", "what a retrieve found, study by study"),
				cmd("nopacs job watch <tenant> <id>", "follow the job"),
			},
			more: "docs/use/pulling.md",
		},
		topicReceivers: {
			name: "receivers",
			what: []string{
				"A receiver is how data comes in: a DICOM listener (a port and an AE title), a DICOMweb endpoint, or an import from a folder. Each lists who may send (closed by default), the storage it writes to, and its de-identification.",
				"Health says whether it is up. When it is down the pane under the table says why and what to do.",
				"A DICOM receiver may also answer Query/Retrieve (C-FIND, C-MOVE, C-GET) on its own AE title and port, to the callers its block lists by address range or client certificate (never by AE title alone), with what the archive holds, de-identified. A C-MOVE sends only to the tenant's DICOM senders the block names. Its screen counts the callers it refused while the screen is open; each refusal is also in the audit log.",
			},
			keys: []keyHelp{
				{"enter", "open the receiver: panels of where it listens, its health, who may send (each caller rule on a row), where data goes, its limits, and a DICOM receiver's Query/Retrieve block and the refusals seen; u its routes, v the versions of its rule set; changes nothing"},
				{"c", "a form filled with what the receiver holds: enabled, storage, de-identification with its force reason beside it, forwarding, AE title, port and callers; only what you change is sent. Forwarding and a force reason are not offered to a masked key. A change to a profile version nobody tried is refused and points to T"},
				{"Q", "on a DICOM receiver's screen: a short form of its Query/Retrieve block (services, models, callers as TITLE@CIDR or TITLE+sha256:DIGEST, C-MOVE destinations, TLS only, and answering what was archived as received, an installation admin's choice); sends the block alone, whole. Never offered to a masked key"},
				{"W", "on a DICOM receiver's screen: a short form of its worklist and MPPS block (services, callers with their stations as TITLE@CIDR=ST1,ST2, TLS only); sends the block alone. Never offered to a masked key"},
				{"M", "on a DICOM receiver's screen: a short form of its storage commitment block (callers, destinations by called AE title, wait, when committed, TLS only; off removes it); warns once when a caller's report could go nowhere. Never offered to a masked key"},
				{"T", "on the receiver's screen: tries a profile version over what the receiver last received and shows what it would change and hold; stores nothing but the record of the trial, which a later change of the profile needs (an admin, never a masked key)"},
				{"I", "on an import receiver's screen: starts an import job that reads a folder under its root; the job opens live"},
				{"e", "asks you to type its name, then switches it on or off"},
				{"d", "asks you to type its name, then stops it and removes its configuration; its receptions stay"},
			},
			cmds: []keyHelp{
				cmd("nopacs receiver list <tenant>", "the receivers and their health"),
				cmd("nopacs receiver create <tenant> <name> --storage S --profile P@N --aet T --port N", "make a DICOM receiver"),
				cmd("nopacs receiver update <tenant> <name> --enabled", "switch one on, or change any field"),
				cmd("nopacs receiver update <tenant> <name> --qr-find --qr-caller VIEWER@10.20.0.0/24", "answer Query/Retrieve (the whole block; --no-qr removes it)"),
				cmd("nopacs tenant watch <tenant> --type qr-refused", "follow the Query/Retrieve refusals"),
				cmd("nopacs receiver delete <tenant> <name> --yes", "remove one"),
			},
			more: "docs/use/receiving.md and docs/use/query-retrieve.md",
		},
		topicSenders: {
			name: "senders",
			what: []string{
				"A sender is a place the tenant sends studies to: a DICOM peer or a DICOMweb server. A job is what does the sending, with progress and failures; a sender only holds where and how.",
				"Health says up, down (with the reason) or not connected yet. A credential is never shown here, only whether one is held.",
			},
			keys: []keyHelp{
				{"enter", "open the sender: panels of where it sends, its health (failed tries, next try, last success), its limits and what it may send; t there tests the connection; changes nothing"},
				{"c", "on the sender's screen, or in the nodes list: a form filled with what the sender holds (a DICOM peer, or a DICOMweb URL and sign-in), its limits and TLS; only what you change is sent. A new URL or sign-in needs the credential again, from a file only you can read or typed as stars (an admin, never a masked key)"},
			},
			cmds: []keyHelp{
				cmd("nopacs sender list <tenant>", "the senders and their health"),
				cmd("nopacs sender create <tenant> <name> --type dimse --host H --port N --called-aet T --calling-aet T", "make one"),
				cmd("nopacs sender create <tenant> <name> --type stow --url U --authentication KIND --credential-file PATH", "make a DICOMweb one"),
				cmd("nopacs sender update <tenant> <name> --FIELD VALUE", "change any field"),
				cmd("nopacs sender test <tenant> <name>", "try its peer, each step in turn"),
			},
			more: "docs/use/sending.md",
		},
		topicJobs: {
			name: "jobs",
			what: []string{
				"A job is work the server does in the background and keeps through a restart: sending studies, importing a folder, a scrub, a rebuild, a batch delete. Each has a state, a progress bar and counts.",
				"The list follows the tenant's events, so progress moves as it happens.",
			},
			keys: []keyHelp{
				{"enter", "open the job: progress as bars with their counts, its state, what it does, its timing and failures; f lists the failures; changes nothing"},
				{"c", "cancel the job, after asking; what was already done stays"},
				{"r", "retry: makes a new job for what failed, after asking"},
				{"n", "on the list: starts an import job, choosing an import receiver and the folder under its root; the job opens live (an operator)"},
				{"i", "on an import job: lists the files that did not reach the archive, with why, and the record of each (an operator; paths can name a person)"},
				{"n", "on an import job: lists its units, each folder with what became of its files; enter lists one unit's files"},
				{"R", "on a retrieve job: its report, study by study: what the node said it sent, what arrived, what differs and why; enter on a study shows its quarantine reasons and missing archived UIDs"},
			},
			cmds: []keyHelp{
				cmd("nopacs job list <tenant> [--in-progress]", "the jobs"),
				cmd("nopacs job import <tenant> <receiver> [<path>]", "start an import"),
				cmd("nopacs job files <tenant> <id>", "an import's files left out"),
				cmd("nopacs job units <tenant> <id>", "an import's units"),
				cmd("nopacs job report <tenant> <id>", "a retrieve's report, study by study"),
				cmd("nopacs job show <tenant> <id>", "one job"),
				cmd("nopacs job cancel <tenant> <id>", "stop one"),
				cmd("nopacs job retry <tenant> <id>", "make a new job for the failures"),
			},
			more: "docs/use/sending.md",
		},
		topicReceptions: {
			name: "receptions",
			what: []string{
				"A reception is one incoming transfer from one sender: files received, stored, found duplicate or held in quarantine. It moves through steps until its study is archived.",
				"The list updates as studies arrive.",
			},
			keys: []keyHelp{
				{"enter", "open the reception: its files as a bar of those archived, its step, its timing and where it came from; changes nothing"},
				{"r", "a failed reception only: runs its files again as a new reception, once the cause is mended; asks which receiver, then opens the new one"},
				{"d", "a failed reception only: removes its files that were not archived, for good; asks you to type its id and a reason"},
				{"i (on a study)", "in the catalog, how a study arrived: each of its receptions in order, and whether it has settled"},
			},
			cmds: []keyHelp{
				cmd("nopacs reception list <tenant> [--in-progress]", "the receptions, newest first"),
				cmd("nopacs reception show <tenant> <id>", "one reception"),
				cmd("nopacs reception retry <tenant> <id> [--receiver R]", "run a failed one again"),
				cmd("nopacs reception discard <tenant> <id> --reason TEXT --yes", "remove a failed one's files"),
				cmd("nopacs study ingest <tenant> <patient>/<study>", "how a study arrived"),
			},
			more: "docs/use/receiving.md and docs/use/study-complete.md",
		},
		topicQuarantine: {
			name: "quarantine",
			what: []string{
				"Quarantine holds a file the archive would not accept as it came: not DICOM, a value de-identification could not remove, a conflict. Nothing held is lost or archived by accident; a person decides.",
				"Release sends the file through the pipeline again, as it first was; reject removes its bytes for good and keeps its record.",
			},
			keys: []keyHelp{
				{"enter", "decide on the file: panels of why it was held, what it is, when, and what each of the two choices does"},
				{"r (on a file)", "release it again; asks for a reason (optional) and, in place of the routing's, a storage (for an unrouted file), a profile version (an admin's) or a receiver"},
				{"d (on a file)", "reject it: removes its bytes for good; asks you to type its id and a reason"},
				{"H (on a file)", "its header as received, by tag; changes nothing"},
				{"T (on a file)", "tries a profile version over the held file in memory; nothing is stored and the file stays held"},
				{"R (on a file)", "a file that differs from an archived one: puts it in place of the archived instance; asks you to type its id and a reason"},
			},
			cmds: []keyHelp{
				cmd("nopacs quarantine list <tenant>", "the files held"),
				cmd("nopacs quarantine release <tenant> <id> [--storage S] [--profile P@N] [--receiver R]", "release one"),
				cmd("nopacs profile try <tenant> --profile P@N --record <id>", "try a version over a held file"),
				cmd("nopacs correction replace <tenant> <id> --reason TEXT", "replace an archived instance with a held file"),
				cmd("nopacs quarantine reject <tenant> <id> --reason TEXT", "reject one"),
			},
			more: "docs/use/receiving.md",
		},
		topicStorages: {
			name: "storages",
			what: []string{
				"A storage is where the bytes of the archive live: a directory or an S3 bucket. Receivers write to a storage; the program reaches it only through its driver, so nothing else knows which kind it is.",
				"The use column is a bar of what is used against the capacity, or against what is used and free when there is no capacity limit, with the numbers beside it. A storage whose free space is not known shows only what is used. The card under the table says the same for the selected storage in words.",
			},
			keys: []keyHelp{
				{"enter", "open the storage: where it is, its space as a bar, and its care (encryption, the scrub's reach as a bar); changes nothing"},
				{"a", "a guided form: the name and type, then the root and path of a directory, or the endpoint, bucket and keys of a bucket (the secret drawn as stars); its test runs after"},
				{"t", "writes, reads, compares and removes a small object, and says which step failed and why"},
				{"d", "asks you to type the name, then removes the storage's configuration; no file is deleted, and the server refuses one in use"},
			},
			cmds: []keyHelp{
				cmd("nopacs storage list <tenant>", "the storages"),
				cmd("nopacs storage create <tenant> <name> --type dir --root R", "add one"),
				cmd("nopacs storage delete <tenant> <name> --yes", "remove one not in use"),
				cmd("nopacs storage status <tenant>", "use against capacity, free space, encryption, scrub"),
				cmd("nopacs storage test <tenant> <name>", "check that the storage can be read and written"),
			},
			more: "docs/operate/running.md",
		},
		topicCatalog: {
			name: "catalog",
			what: []string{
				"The catalog is the archive as a researcher sees it: a patient has studies, a study has series, a series has instances (the DICOM files). Labels are the de-identified names, never the originals.",
				"Open a row to go down a level; the number of instances and the size are always shown. Newest first unless a key says otherwise.",
			},
			keys: []keyHelp{
				{"enter", "go down a level, or show the header at the instance level; changes nothing"},
				{"d", "download the row's files to a folder; asks where, and takes the marked rows too if you choose, one after the other into the same folder"},
				{"s", "steps through the orders the server answers (newest first, by name, and for studies by study date) and reads from the first row again"},
				{"x", "mark or unmark the row; the marked rows go along when an action that takes several is started from another row (each asks for its own role)"},
				{"b", "batch delete the marked rows: lists them, asks for a reason and your confirmation"},
				{"H", "places a hold on the row, and on the marked rows if you choose, one hold each; asks for a reason (an admin)"},
				{"t", "transfers a patient or study to another tenant; the marked rows go too if you choose, with one preview and one confirmation (an admin)"},
				{"e", "changes headers; previews first and asks before anything changes"},
				{"o", "moves a study to another patient; previews first and asks"},
				{"g", "merges a patient into another; previews first and asks"},
				{"S", "sends the row to one of the tenant's senders as a send job (rows picked with x go too if you choose, one job each); the job opens after, live"},
				{"i", "on a study, how it arrived: its receptions in order; on a series, its record"},
			},
			cmds: []keyHelp{
				cmd("nopacs catalog patients <tenant>", "the patients"),
				cmd("nopacs catalog studies <tenant> <patient>", "a patient's studies"),
				cmd("nopacs catalog series <tenant> <patient> <study>", "a study's series"),
				cmd("nopacs series show <tenant> <patient>/<study>/<series> --metadata", "one series with its headers"),
				cmd("nopacs dataset download <tenant> <patient>/<study> --out DIR", "copy the files out"),
				cmd("nopacs job create <tenant> --sender S <patient>/<study> --wait", "send it to a peer"),
			},
			more: "docs/use/reading.md",
		},
		topicDownload: {
			name: "download",
			what: []string{
				"A download copies archived files to a folder on this machine, whole and checked: each file's checksum is verified against the archive's record, so a damaged copy is reported and never silently kept.",
			},
			cmds: []keyHelp{cmd("nopacs dataset download <tenant> <patient>/<study> --out DIR", "the same, from the command line, with --parallel and --limit-rate")},
			more: "docs/use/reading.md",
		},
		topicBatch: {
			name: "batch targets",
			what: []string{
				"A batch delete job works through a list of targets chosen earlier. This list shows each target with its outcome and its correction, so a person can see what was done and what was refused.",
			},
			cmds: []keyHelp{cmd("nopacs correction batch-targets <tenant> <job>", "the same list"), cmd("nopacs job show <tenant> <id>", "the job's progress")},
			more: "docs/use/correcting.md",
		},
		topicSearch: {
			name: "search results",
			what: []string{
				"Search finds series, studies or patients whose headers match conditions you wrote, such as Modality = MR. The result is a list at the level you chose, with how many rows match.",
				"Facet values count the matches by one attribute, for example how many of each modality.",
			},
			keys: []keyHelp{
				{"f", "change the search: back to the builder; changes nothing"},
				{"v", "facet values: counts of a chosen attribute among the matches"},
			},
			cmds: []keyHelp{
				cmd("nopacs search <tenant> \"Modality = MR\" --level series", "the same search"),
				cmd("nopacs search <tenant> --count --facet Modality", "counts by one attribute"),
			},
			more: "docs/use/searching.md",
		},
		topicSearchAttrs: {
			name: "search builder",
			what: []string{
				"The builder lists the attributes the tenant can search, with what each means, an example, and how many series have a value. Pick attributes, add conditions, run and count, then open the results.",
				"An attribute not yet ready for search is still being filled from the archive; the READY column says so.",
			},
			keys: []keyHelp{
				{"s", "type a condition, for example Modality = MR; checked as you press enter"},
				{"r", "run the search and count the matches; reads only"},
				{"l", "choose the level: series, study or patient"},
				{"x", "removes the last condition"},
				{"c", "clears all the conditions"},
				{"e", "examples in plain words"},
				{"v", "values of the selected attribute"},
				{"b", "backfill the selected attribute that is still being filled: you type its name, then the job opens live; one runs at a time (an admin)"},
			},
			cmds: []keyHelp{
				cmd("nopacs search <tenant> \"<condition>\" --level series", "run a search"),
				cmd("nopacs search backfill <tenant> <attribute>", "make an attribute searchable for data archived before"),
			},
			more: "docs/use/searching.md",
		},
	}
}
