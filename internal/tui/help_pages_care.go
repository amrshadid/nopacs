package tui

// pagesCare are the pages about looking after what the archive holds: how long
// it is kept, copies, corrections, de-identification and routing.
func pagesCare() map[topic]helpPage {
	return map[topic]helpPage{
		topicRetention: {
			name: "retention",
			what: []string{
				"A retention rule says how long a kind of data is kept and what happens after: keep at least this long, then it becomes due, and a person reviews it or it is deleted. A rule matches data by receiver, route or storage.",
				"\"Due\" means the keep period has passed. Nothing is disposed of unless you ask for it, a hold stops disposal of what it covers, and a paused clock (see the retention clocks on the home screen) stops everything until the time is confirmed.",
			},
			keys: []keyHelp{
				{"u", "the studies due now for the rule, with the reason each is or is not disposable; reads only"},
				{"t", "the tenant's retention state and clock"},
				{"a", "create a rule (an admin): a form, checked by the server"},
				{"e", "changes the selected rule in a form the server checks"},
				{"d", "removes the selected rule; asks first"},
				{"x", "dispose: previews what would go, then asks you to confirm; deletes only what is due and not held"},
			},
			cmds: []keyHelp{
				cmd("nopacs retention rule list <tenant>", "the rules"),
				cmd("nopacs retention due <tenant> [--rule NAME]", "what is due"),
				cmd("nopacs retention dispose <tenant> --rule NAME --reason TEXT --preview", "see what a disposal would do; --confirm TOKEN does it"),
			},
			more: "docs/use/retention.md",
		},
		topicHolds: {
			name: "holds",
			what: []string{
				"A hold stops disposal of the data it covers (a patient, a study, a series, or the whole tenant) for as long as it is active, whatever a retention rule says. Placing and releasing a hold both record a reason.",
			},
			keys: []keyHelp{
				{"p", "place a hold: asks what it covers and why"},
				{"H", "in the catalog: holds the row, and the marked rows too if you choose, one hold each"},
				{"r", "release the selected hold: asks for a reason; disposal may then proceed for what is due"},
			},
			cmds: []keyHelp{
				cmd("nopacs hold list <tenant>", "the holds"),
				cmd("nopacs hold place <tenant> <patient>[/<study>] --reason TEXT", "place one"),
				cmd("nopacs hold release <tenant> <id> --reason TEXT", "release one"),
			},
			more: "docs/use/retention.md",
		},
		topicReplicas: {
			name: "replicas and storages in step",
			what: []string{
				"A replica is a second storage that keeps a copy of a primary one. If the primary fails, a replica can take over; a scrub compares the copies and a repair fixes what differs.",
				"The columns say how many series are in step and how many are waiting. Switch makes a replica the primary; its receivers refuse new data while it switches.",
			},
			keys: []keyHelp{
				{"a", "attach a replica to a storage: asks for the primary and the tier"},
				{"d", "detach the selected replica, after asking"},
				{"r", "repairs what differs from the primary; asks first"},
				{"s", "makes the replica the primary; its receivers refuse new data while it switches; asks first"},
				{"b", "copies what the replica lacks; asks first"},
				{"c", "asks an archive tier to bring data back"},
				{"v", "lists a sample of the objects the storage holds; reads only"},
			},
			cmds: []keyHelp{
				cmd("nopacs replica list <tenant>", "the replicas"),
				cmd("nopacs replica attach <tenant> <storage> --primary NAME", "attach one"),
				cmd("nopacs replica verify <tenant> <storage>", "compare a random sample with the primary"),
				cmd("nopacs replica repair <tenant> <storage> --all", "repair what a scrub found"),
			},
			more: "docs/operate/replicas.md",
		},
		topicRecall: {
			name: "storage sample",
			what: []string{
				"A sample lists some of the objects a storage holds, each with its size and checksum, so a person can compare them with another copy or an outside tool.",
			},
			cmds: []keyHelp{cmd("nopacs replica verify <tenant> <storage> --count N", "the same check, done by the server")},
			more: "docs/operate/replicas.md",
		},
		topicFindings: {
			name: "scrub findings",
			what: []string{
				"A scrub reads the storages and compares them with the catalog. A finding is an object that does not match: missing, damaged, or not in the catalog. Nothing is changed by a scrub; a repair is a separate, asked-for step.",
			},
			keys: []keyHelp{
				{"s", "start a scrub of a storage; asks which"},
				{"b", "rebuild the catalog from a storage: compares first, replaces only when you choose"},
				{"r", "repairs the selected finding; asks first"},
				{"a", "repairs every finding; asks first"},
			},
			cmds: []keyHelp{
				cmd("nopacs job scrub <tenant> [--storage NAME]", "start a scrub"),
				cmd("nopacs job findings <tenant>", "list what it found"),
				cmd("nopacs replica repair <tenant> <storage> --finding ID", "repair one finding"),
			},
			more: "docs/operate/scrub-coverage.md",
		},
		topicTransfers: {
			name: "transfers",
			what: []string{
				"A transfer copies or moves a patient or study from this tenant to another, keeping the archive whole on both sides. The preview says what would move; nothing happens until you confirm.",
			},
			keys: []keyHelp{
				{"n", "start a transfer: asks what and to which tenant, shows a preview, then asks you to confirm; rows marked in the catalog go too if you choose, one transfer each, with one preview and one confirmation"},
				{"r", "read the transfer's state again"},
				{"w", "open the job that does the work"},
			},
			cmds: []keyHelp{
				cmd("nopacs transfer list <tenant>", "the transfers"),
				cmd("nopacs transfer create <tenant> <patient> --to TENANT --reason TEXT --preview", "see what one would do"),
			},
			more: "docs/use/transferring.md",
		},
		topicCorrections: {
			name: "corrections",
			what: []string{
				"A correction is a recorded change to what is archived: delete, relabel, replace, edit headers, move or merge. Each has a reason, is previewed before it runs, and can be undone while its originals are kept; purge removes the originals for good.",
			},
			keys: []keyHelp{
				{"n", "asks what and why, previews, then asks you to confirm"},
				{"l", "gives a patient, study or series a new label; previews and asks"},
				{"m", "replaces a file with another; previews and asks"},
				{"e", "changes headers; previews and asks"},
				{"o", "moves a study to another patient; previews and asks"},
				{"g", "merges a patient into another; previews and asks"},
				{"u", "undo the selected correction while its originals are kept; asks first"},
				{"p", "purge the originals: cannot be undone; asks you to type the id"},
				{"enter", "open the correction; a delete shows the values it still holds arrivals by"},
				{"a", "on a purged delete: lets one held value arrive again (a patient label, a study, series or instance); you choose the value, type the id and give a reason"},
			},
			cmds: []keyHelp{
				cmd("nopacs correction list <tenant>", "the corrections"),
				cmd("nopacs correction relabel <tenant> <patient> --label LABEL --reason TEXT --preview", "see one before doing it"),
				cmd("nopacs correction undo <tenant> <id> --reason TEXT", "undo one"),
			},
			more: "docs/use/correcting.md",
		},
		topicProfiles: {
			name: "de-identification profiles",
			what: []string{
				"A profile says what is removed, replaced or kept in every DICOM file before it is archived, in a document that is versioned. If a removed value is found again afterward, the file is quarantined, never archived as it is.",
				"Try a profile on a file before using it: it shows what would change, without storing anything.",
			},
			keys: []keyHelp{
				{"t", "try the profile on a file: shows the result; stores nothing"},
				{"x", "explain on a file: says why each element was kept or changed"},
				{"d", "diff two versions of the profile"},
				{"u", "re-run on archived data: changes the archive; asks first"},
				{"n", "a new version from a document file: check it first (every problem by its rule, nothing stored), then create it; t on the result tries it"},
			},
			cmds: []keyHelp{
				cmd("nopacs profile list <tenant>", "the profiles"),
				cmd("nopacs profile validate <tenant> --document FILE", "check a document; stores nothing"),
				cmd("nopacs profile create <tenant> <name> --document FILE", "store it as the next version"),
				cmd("nopacs profile try <tenant> --profile NAME FILE", "see what a profile does to a file"),
				cmd("nopacs profile explain <tenant> --profile NAME FILE", "the reason for each change"),
			},
			more: "docs/use/profiles.md and docs/concepts/deidentification.md",
		},
		topicRoutes: {
			name: "routes",
			what: []string{
				"A route sends a received file to a storage with a profile, chosen by what the file says (modality, sender, AE title). A receiver's rules are versioned as a set; the running version is marked.",
			},
			keys: []keyHelp{
				{"h", "the hits of a rule: how many receptions each rule matched; reads only"},
				{"enter", "open the selected row; changes nothing"},
			},
			cmds: []keyHelp{
				cmd("nopacs route list <tenant> <receiver>", "the versions of the rule set"),
				cmd("nopacs route hits <tenant> <receiver>", "what each rule matched"),
				cmd("nopacs route explain <tenant> <receiver> --file FILE.dcm", "which rule a file would take, and why"),
			},
			more: "docs/use/routing.md",
		},
		topicRuleSets: {
			name: "rule sets",
			what: []string{
				"A rule set is one version of a receiver's routing rules. A new version is checked and then made the running one by activating it; the earlier ones are kept so a change can be undone by activating one again.",
			},
			keys: []keyHelp{
				{"n", "make a new version from a file; does not run it yet"},
				{"a", "activate the selected version: it starts routing new files; asks first"},
				{"f", "force activate: activates even when the check warns; asks first"},
				{"x", "says which rule a file would take, and why; reads only"},
				{"d", "runs the version over archived studies to see what it would have done; reads only"},
				{"z", "run none: stops routing by rules; asks first"},
			},
			cmds: []keyHelp{
				cmd("nopacs route create <tenant> <receiver> FILE --comment TEXT", "make a version"),
				cmd("nopacs route activate <tenant> <receiver> <version>", "make one the running version"),
				cmd("nopacs route dry-run <tenant> <receiver> --version N", "see what it would have done"),
			},
			more: "docs/use/routing.md",
		},
		topicCoverage: {
			name: "de-identification coverage",
			what: []string{
				"Coverage lists the DICOM elements the archive holds, by tag, with how many instances carry each, including private elements and their creators. It shows what de-identification would have to cover, so a profile can be checked against what is really there.",
			},
			keys: []keyHelp{{"r", "refresh: builds a new report from the archive; reads only, can take a while"}},
			cmds: []keyHelp{cmd("nopacs deid coverage <tenant> [--refresh]", "the same report")},
			more: "docs/concepts/deidentification.md",
		},
		topicTemplates: {
			name: "pixel templates",
			what: []string{
				"A pixel template names rectangles of an image to blank out for one device (manufacturer, model and image size), where burned-in text such as a patient name is known to sit.",
			},
			keys: []keyHelp{
				{"a", "create templates from a file: checked before they are stored"},
				{"d", "remove the selected template, after asking"},
			},
			cmds: []keyHelp{
				cmd("nopacs deid template list <tenant>", "the templates"),
				cmd("nopacs deid template import <tenant> FILE", "add several from a file"),
			},
			more: "docs/use/pixel-templates.md",
		},
		topicSwitch: {
			name: "storage switch",
			what: []string{
				"A switch makes a replica the primary storage. While it runs, the receivers that write to the old primary refuse new data, so nothing is written to the storage being left. The screen reads the switch's progress.",
			},
			keys: []keyHelp{{"r", "read the status again"}},
			cmds: []keyHelp{cmd("nopacs job list <tenant>", "the jobs, the switch among them")},
			more: "docs/operate/moving-off-a-storage.md",
		},
	}
}
