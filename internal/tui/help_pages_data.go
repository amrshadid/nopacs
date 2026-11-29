package tui

// pagesData are the pages about data coming in and being read: nodes,
// receivers, senders, jobs, receptions, quarantine, storages, the catalog and
// search.
func pagesData() map[topic]helpPage {
	return map[topic]helpPage{
		topicNodes: {
			name: "DICOM nodes",
			what: []string{
				"A node is a DICOM peer this tenant talks to. A receiver is a node that may send in (it listens on a port under an AE title); a sender is a node it sends out to (a host, a port and the AE title it calls). This screen shows both in one table.",
				"The dot and word in the HEALTH column say whether the node is up, starting, off or down. The pane under the table says who may call a receiver, or where a sender sends, and what to do when it is not up.",
			},
			keys: []keyHelp{
				{"enter", "its settings, and routes (receivers) or limits (senders); changes nothing"},
				{"t", "tries a sender's peer step by step; a failing step is a result, not an error"},
				{"e", "asks you to type the node's name, then switches it on or off"},
				{"w", "the receptions of a receiver, or the jobs of a sender, narrowed to this node"},
				{"a", "a guided form: the direction and the name, then what that direction needs; the node starts switched off"},
			},
			cmds: []keyHelp{
				cmd("nopacs receiver list <tenant>", "the nodes that send in"),
				cmd("nopacs sender list <tenant>", "the nodes it sends out to"),
				cmd("nopacs sender test <tenant> <name>", "try the connection to a peer"),
				cmd("nopacs receiver set <tenant> <name> --enabled", "switch a receiver on (--enabled=false switches it off)"),
			},
			more: "docs/use/receiving.md and docs/use/sending.md",
		},
		topicReceivers: {
			name: "receivers",
			what: []string{
				"A receiver is how data comes in: a DICOM listener (a port and an AE title), a DICOMweb endpoint, or an import from a folder. Each lists who may send (closed by default), the storage it writes to, and its de-identification.",
				"Health says whether it is up. When it is down the pane under the table says why and what to do.",
			},
			keys: []keyHelp{
				{"enter", "open the receiver: its settings, and with u its routes, with v the versions of its rule set; changes nothing"},
			},
			cmds: []keyHelp{
				cmd("nopacs receiver list <tenant>", "the receivers and their health"),
				cmd("nopacs receiver add <tenant> <name> --storage S --aet T --port N", "make a DICOM receiver"),
				cmd("nopacs receiver set <tenant> <name> --enabled", "switch one on"),
			},
			more: "docs/use/receiving.md",
		},
		topicSenders: {
			name: "senders",
			what: []string{
				"A sender is a place the tenant sends studies to: a DICOM peer or a DICOMweb server. A job is what does the sending, with progress and failures; a sender only holds where and how.",
				"Health says up, down (with the reason) or not connected yet. A credential is never shown here, only whether one is held.",
			},
			keys: []keyHelp{
				{"enter", "open the sender: where it sends, its limits and health; t there tests the connection; changes nothing"},
			},
			cmds: []keyHelp{
				cmd("nopacs sender list <tenant>", "the senders and their health"),
				cmd("nopacs sender add <tenant> <name> --type dimse --host H --port N --called-aet T --calling-aet T", "make one"),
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
				{"enter", "open the job: progress as a bar and counts; changes nothing"},
				{"c", "cancel the job, after asking; what was already done stays"},
				{"r", "retry: makes a new job for what failed, after asking"},
			},
			cmds: []keyHelp{
				cmd("nopacs job list <tenant> [--in-progress]", "the jobs"),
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
			keys: []keyHelp{{"enter", "open the reception: its counts, subject, session and any failure; changes nothing"}},
			cmds: []keyHelp{
				cmd("nopacs reception list <tenant> [--in-progress]", "the receptions, newest first"),
				cmd("nopacs reception show <tenant> <id>", "one reception"),
				cmd("nopacs reception retry <tenant> <id>", "try a failed one again"),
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
				{"enter", "decide on the file: shows why it was held and the two choices"},
				{"r (on a file)", "release it again into its receiver; asks for a reason"},
				{"d (on a file)", "reject it: removes its bytes for good; asks you to type its id and a reason"},
			},
			cmds: []keyHelp{
				cmd("nopacs quarantine list <tenant>", "the files held"),
				cmd("nopacs quarantine release <tenant> <id> --reason TEXT", "release one"),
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
			keys: []keyHelp{{"enter", "open the storage: type, location, space, tier, capacity, encryption; changes nothing"}},
			cmds: []keyHelp{
				cmd("nopacs storage list <tenant>", "the storages"),
				cmd("nopacs storage status <tenant>", "use against capacity, free space, encryption, scrub"),
				cmd("nopacs storage test <tenant> <name>", "check that the storage can be read and written"),
			},
			more: "docs/operate/running.md",
		},
		topicCatalog: {
			name: "catalog",
			what: []string{
				"The catalog is the archive as a researcher sees it: a subject has sessions, a session has scans, a scan has instances (the DICOM files). Labels are the de-identified names, never the originals.",
				"Open a row to go down a level; the number of instances and the size are always shown. Newest first unless a key says otherwise.",
			},
			keys: []keyHelp{
				{"enter", "go down a level, or show the header at the instance level; changes nothing"},
				{"d", "download the row's files to a folder; asks where"},
				{"s", "steps through the orders the server answers (newest first, by name, and for sessions by study date) and reads from the first row again"},
				{"x", "mark rows for a batch delete (an operator)"},
				{"b", "batch delete the marked rows: lists them, asks for a reason and your confirmation"},
				{"e", "changes headers; previews first and asks before anything changes"},
				{"o", "moves a session to another subject; previews first and asks"},
				{"g", "merges a subject into another; previews first and asks"},
			},
			cmds: []keyHelp{
				cmd("nopacs catalog subjects <tenant>", "the subjects"),
				cmd("nopacs catalog sessions <tenant> <subject>", "a subject's sessions"),
				cmd("nopacs catalog scans <tenant> <subject> <session>", "a session's scans"),
				cmd("nopacs scan show <tenant> <subject>/<session>/<scan> --metadata", "one scan with its headers"),
				cmd("nopacs download <tenant> <subject>/<session> --to DIR", "copy the files out"),
			},
			more: "docs/use/reading.md",
		},
		topicDownload: {
			name: "download",
			what: []string{
				"A download copies archived files to a folder on this machine, whole and checked: each file's checksum is verified against the archive's record, so a damaged copy is reported and never silently kept.",
			},
			cmds: []keyHelp{cmd("nopacs download <tenant> <subject>/<session> --to DIR", "the same, from the command line, with --parallel and --limit-rate")},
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
				"Search finds scans, sessions or subjects whose headers match conditions you wrote, such as Modality = MR. The result is a list at the level you chose, with how many rows match.",
				"Facet values count the matches by one attribute, for example how many of each modality.",
			},
			keys: []keyHelp{
				{"f", "change the search: back to the builder; changes nothing"},
				{"v", "facet values: counts of a chosen attribute among the matches"},
			},
			cmds: []keyHelp{
				cmd("nopacs search <tenant> \"Modality = MR\" --level scan", "the same search"),
				cmd("nopacs search <tenant> --count --facet Modality", "counts by one attribute"),
			},
			more: "docs/use/searching.md",
		},
		topicSearchAttrs: {
			name: "search builder",
			what: []string{
				"The builder lists the attributes the tenant can search, with what each means, an example, and how many scans have a value. Pick attributes, add conditions, run and count, then open the results.",
				"An attribute not yet ready for search is still being filled from the archive; the READY column says so.",
			},
			keys: []keyHelp{
				{"s", "type a condition, for example Modality = MR; checked as you press enter"},
				{"r", "run the search and count the matches; reads only"},
				{"l", "choose the level: scan, session or subject"},
				{"x", "removes the last condition"},
				{"c", "clears all the conditions"},
				{"e", "examples in plain words"},
				{"v", "values of the selected attribute"},
			},
			cmds: []keyHelp{
				cmd("nopacs search <tenant> \"<condition>\" --level scan", "run a search"),
				cmd("nopacs search backfill <tenant> <attribute>", "make an attribute searchable for data archived before"),
			},
			more: "docs/use/searching.md",
		},
	}
}
