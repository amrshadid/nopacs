// SPDX-License-Identifier: Apache-2.0

package tui

// pagesCare are the pages about looking after what the archive holds: how long
// it is kept, copies, corrections, de-identification and routing.
func pagesCare() map[topic]helpPage {
	return map[topic]helpPage{
		topicRetention: {
			name: "retention",
			what: []string{
				"A retention rule says how long a kind of data is kept and what happens after: keep at least this long, then it becomes due, and a person reviews it or it is deleted. A rule matches data by receiver, route or storage, or every study.",
				"\"Due\" means the due period has passed. Nothing is disposed of unless you ask for it, a hold stops disposal of what it covers, and a paused clock stops everything until the time is confirmed. The summary draws what the rules make due in each of the next twelve months; the server counts them, in calendar months of UTC.",
				"A rule is made in steps: what it matches, its periods and action, then the server's own check of what it would make due. Nothing is saved before the check, and leaving the steps saves nothing; the save is a separate key, and a rule that deletes also asks for its name typed.",
			},
			keys: []keyHelp{
				{"r", "the rules"},
				{"n", "the studies due now, held ones marked; reads only"},
				{"m", "the studies that come due within 30 days, from the rules and the catalog as they stand; the same screen offers 90 days and a year; reads only, nothing is disposed of from them"},
				{"h", "the holds"},
				{"a", "add a rule (an admin): steps, a check, then the save"},
				{"e", "change the selected rule, from its stored values; only what you change is sent, with the version of the rule you read"},
				{"d", "remove the selected rule: shows what stops being due, and what becomes due when the notice ends, then asks for its name"},
				{"x", "dispose: previews what would go, then asks you to confirm; deletes only what is due and not held; on a due row, only that study"},
				{"c", "confirm the time after a clock jump (an admin)"},
			},
			cmds: []keyHelp{
				cmd("nopacs retention rule list <tenant>", "the rules"),
				cmd("nopacs retention rule create <tenant> <name> --dispose-after 2y --test-only", "see what a rule would make due; nothing is saved"),
				cmd("nopacs retention due <tenant> [--rule NAME] [--before 30d]", "what is due, or comes due"),
				cmd("nopacs retention dispose <tenant> --rule NAME --reason TEXT --preview", "see what a disposal would do; --confirm TOKEN does it"),
			},
			more: "docs/use/retention.md",
		},
		topicHolds: {
			name: "holds",
			what: []string{
				"A hold stops disposal of the data it covers (a patient, a study, a series, or the whole tenant) for as long as it is active, whatever a retention rule says. Placing and releasing a hold both record a reason.",
				"A hold is placed in steps: pick what it covers from the catalog and say why, then a summary shows what it covers (the series, instances and bytes the server counts now, placing nothing) and only then is the hold placed. Release is a key of the hold's own screen, which shows what it covers.",
			},
			keys: []keyHelp{
				{"a", "place a hold (an admin): asks what it covers and why, then shows the summary"},
				{"H", "in the catalog: holds the row, and the marked rows too if you choose, one hold each"},
				{"r", "release the selected hold: asks for its id and a reason; disposal may then proceed for what is due"},
			},
			cmds: []keyHelp{
				cmd("nopacs hold list <tenant>", "the holds"),
				cmd("nopacs hold place <tenant> <patient>[/<study>] --reason TEXT", "place one"),
				cmd("nopacs hold release <tenant> <id> --reason TEXT --yes", "release one"),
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
				{"a", "attach a replica: the Storage list offers only a storage that is no replica, is named by no receiver and holds nothing, and the form says why it leaves the others out; a summary of what the copy reads comes before anything is attached (from a storage's own screen, a presets it as the primary)"},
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
				{"d", "delete: pick the target from the catalog and say why, previews, then asks you to type it"},
				{"l", "gives a patient, study or series a new label: shows the label before and after and what is under it, then asks you to type the target"},
				{"m", "replaces a file with a held quarantined file you pick; asks"},
				{"e", "changes headers; previews and asks"},
				{"o", "moves a study to another patient; previews and asks"},
				{"g", "merges a patient into another; previews and asks"},
				{"u", "undo the selected correction while its originals are kept; asks first"},
				{"p", "purge the originals: cannot be undone; asks you to type the id"},
				{"enter", "open the correction; a delete shows the values it still holds arrivals by"},
				{"w", "on a purged delete: lets one held value arrive again (a patient label, a study, series or instance); you choose the value, type the id and give a reason"},
			},
			cmds: []keyHelp{
				cmd("nopacs correction list <tenant>", "the corrections"),
				cmd("nopacs correction delete <tenant> <patient>/<study> --reason TEXT --preview", "see what a delete would remove"),
				cmd("nopacs correction relabel <tenant> <patient> --label LABEL --reason TEXT", "relabel"),
				cmd("nopacs correction undo <tenant> <id> --reason TEXT", "undo one"),
			},
			more: "docs/use/correcting.md",
		},
		topicProfiles: {
			name: "de-identification profiles",
			what: []string{
				"A profile says what is removed, replaced or kept in every DICOM file before it is archived, in a document that is versioned. If a removed value is found again afterward, the file is quarantined, never archived as it is.",
				"Try a profile on a sample before using it: a file here, a held file or an archived instance. It shows what would change and what the version before did, without storing anything.",
				"A profile opens on its versions, each with where it is in force; a version opens on what it does in plain words, its bases and its own rules. A new version is made from one in the rules editor (e) or in your own editor (choose open its document in your editor, from tab), checked by the server at each change, and stored only after the comparison and a note.",
			},
			keys: []keyHelp{
				{"enter", "a profile's versions, then what a version does; changes nothing"},
				{"t", "a file here, a held file or an archived instance, element by element, against the version before; stores nothing"},
				{"x", "which rule decides each element, and the rules that match it and do not; no value is shown"},
				{"c", "the bases, the rules and their effect on the elements a file holds"},
				{"w", "a receiver's version stacked over the tenant's base profile"},
				{"e", "pick the element, the action and a condition; the server checks each change; stored after the comparison and a note"},
				{"E", "$VISUAL or $EDITOR on a file only you can read, removed once read; the same check, comparison and note"},
				{"f", "the receiver's change opens next and is tested before it is saved"},
				{"a", "checked, compared with the latest version, then stored with a note"},
				{"r", "changes the archive; asks first"},
			},
			cmds: []keyHelp{
				cmd("nopacs profile list <tenant>", "the profiles"),
				cmd("nopacs profile versions <tenant> <name>", "a profile's versions"),
				cmd("nopacs profile describe <tenant> <name>[@N]", "what a version does in plain words"),
				cmd("nopacs profile edit <tenant> <name>", "a new version in your editor"),
				cmd("nopacs profile validate <tenant> --document FILE", "check a document; stores nothing"),
				cmd("nopacs profile create <tenant> <name> --document FILE", "store it as the next version"),
				cmd("nopacs profile try <tenant> --profile NAME FILE", "see what a profile does to a file"),
				cmd("nopacs profile explain <tenant> --profile NAME FILE", "the reason for each change"),
				cmd("nopacs profile diff <tenant> NAME@N NAME@M", "what changes between two versions"),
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
				"A rule set is one version of a receiver's routing rules. A new version is made from the one under the cursor by adding, changing, moving and removing its archive rules: each rule is a match (a field of the file, a test and a value), a storage and, if you choose, a profile version, all picked from what the tenant holds. A version made is stored and not running.",
				"Running one is a second step: try it on the receiver's latest studies, read what it would have done, then run it by typing the receiver's name. Forcing past a profile version not tried over the receiver's last receptions is its own choice, with a reason. Every version is kept, so activating an earlier one undoes a change.",
			},
			keys: []keyHelp{
				{"v", "make a new version from the one under the cursor, as a list of rules to add, change, move and remove; not running yet"},
				{"n", "make a new version from a file; not running yet"},
				{"a", "activate the selected version: it starts routing new files; the receiver's name is typed first"},
				{"f", "force activate: although a profile version was not tried; a reason is asked and the receiver's name typed first"},
				{"x", "says which rule a file would take, and why; reads only"},
				{"d", "dry run: the version over the latest studies, to see what it would have done; the result offers to run it"},
				{"z", "run none: stops routing by rules; the receiver's name is typed first"},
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
				"Adding one is guided: start from a sample (a held file, an archived instance or a file here), check the rectangles against the outline, preview the result on samples, save, then preview releasing the held files of that device.",
			},
			keys: []keyHelp{
				{"a", "add a template from a sample"},
				{"e", "change the rectangles of the selected template: one atomic update"},
				{"d", "remove the selected template, after asking where it is in force"},
				{"p", "preview it on samples"},
				{"o", "draw its outline"},
				{"h", "the held files of its device"},
			},
			cmds: []keyHelp{
				cmd("nopacs deid template list <tenant>", "the templates"),
				cmd("nopacs deid template create <tenant>", "add templates"),
				cmd("nopacs deid template update <tenant>", "change one"),
				cmd("nopacs deid template import <tenant> FILE", "add several from a file"),
			},
			more: "docs/use/pixel-templates.md",
		},
		topicLookup: {
			name: "lookup tables and codes",
			what: []string{
				"A lookup table gives chosen codes to original values, such as a study's own subject codes. The list shows names and counts, never a value or a code.",
				"Find the codes of a value goes forward only, from a value you hold to where its data is. The value is typed into a hidden field and is gone when the screen is left.",
			},
			keys: []keyHelp{{"a", "add codes to a table from a CSV file: counted first, stored all or none"}},
			cmds: []keyHelp{
				cmd("nopacs profile lookup list <tenant>", "the tables"),
				cmd("nopacs profile lookup import <tenant> TABLE FILE", "add codes"),
				cmd("nopacs deid code <tenant> --attribute NAME --value -", "find the codes of a value"),
			},
			more: "docs/use/command-line.md",
		},
		topicSwitch: {
			name: "storage switch",
			what: []string{
				"A switch makes a replica the primary storage. While it runs, the receivers that write to the old primary refuse new data, so nothing is written to the storage being left. The screen reads the switch's progress.",
				"Moving a tenant to another storage is five steps: attach an empty storage as a replica, copy what it lacks, wait until it is in step, preview the switch, confirm it. The storage's screen names the next step; choose \"move to another storage\" there. The program keeps no note of where you stopped: the step is worked out from what the server says each time, so you can leave at any step and come back, even from another machine.",
				"Before the confirmation nothing is lost: undo an attach by detaching the replica. After it, the names stay and the places swap; switching again swaps them back.",
			},
			keys: []keyHelp{{"r", "read the status again"}, {"u", "on the move screen: undo the attach by detaching the replica"}},
			cmds: []keyHelp{cmd("nopacs job list <tenant>", "the jobs, the switch among them")},
			more: "docs/operate/moving-off-a-storage.md",
		},
	}
}
