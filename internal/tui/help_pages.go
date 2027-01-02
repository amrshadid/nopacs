// SPDX-License-Identifier: Apache-2.0

package tui

// helpPages is the help of every topic. The text sits here, beside the topics,
// and not in each screen, so a person who changes a feature finds its help in
// one place. Each page is short enough to read in a minute.
var helpPages = mergePages(pagesGeneral(), pagesData(), pagesCare(), pagesFlows(), pagesFeeds(), pagesUpload())

// mergePages joins the pages of several files into one table.
func mergePages(parts ...map[topic]helpPage) map[topic]helpPage {
	all := map[topic]helpPage{}
	for _, p := range parts {
		for k, v := range p {
			all[k] = v
		}
	}
	return all
}

// cmd makes one line of a page's command list.
func cmd(command, what string) keyHelp { return keyHelp{command, what} }

// pagesGeneral are the pages about the program, the tenant and what is
// installation-wide.
func pagesGeneral() map[topic]helpPage {
	return map[topic]helpPage{
		topicProgram: {
			name: "this program",
			what: []string{
				"This is the interactive program of nopacs, a medical imaging archive. Every screen is a task: pick a tenant (one independent archive), then open what it holds or what you may do to it.",
				"Press ? on any screen for its help page, esc to go back, q to quit. A screen that shows things changing on their own says \"live\" in the top line; ctrl+p pauses it. With no key for 5 minutes it refreshes once a minute, and after 15 it pauses, until the next key.",
				"Under most screens a dim line shows the command of the command line that does the same, so what you learn here works in scripts.",
			},
			keys: []keyHelp{{"esc", "go back one screen; stops a request that is waiting"}, {"q", "quit the program from any screen where no text is being typed"}},
			cmds: []keyHelp{
				cmd("nopacs --help", "lists every command"),
				cmd("nopacs health", "tells a server that is down from one that refuses the key"),
			},
			more: "docs/use/command-line.md, section The interactive program",
		},
		topicHome: {
			name: "home",
			what: []string{
				"Home is the start: who you are connected as, what that key may do, and one line per tenant with what it holds, how its receivers stand and how many files wait in quarantine.",
				"The numbered list opens the installation-wide screens: tenants, keys, settings, the audit log, retention clocks and the servers (contexts) this command line knows. Only what your grants allow is listed.",
				"\"Back up the installation\" is for an admin on the installation whose key is not masked: choose it and press enter; a form asks for a new file to write, readable by you alone and never replacing a file, and shows its size and SHA-256 when it is whole.",
			},
			keys: []keyHelp{
				{"up/down", "move the cursor over the list"},
				{"enter", "opens the screen on the cursor; the numbers open the numbered one; nothing changes by opening it"},
				{"ctrl+r", "reads the summary again; it also refreshes by itself while this screen is open"},
			},
			cmds: []keyHelp{
				cmd("nopacs tenant list", "the tenants and their state"),
				cmd("nopacs backup create --out FILE", "the same backup"),
				cmd("nopacs tenant status <tenant>", "what one tenant holds and how its receivers stand"),
			},
			more: "docs/start/first-archive.md",
		},
		topicTenants: {
			name: "tenants",
			what: []string{
				"A tenant is one independent archive inside the installation: its own database, its own storages, receivers, keys' grants and settings. Nothing in one tenant is visible from another.",
				"The state column says whether its database answers. A tenant that is not ready shows its reason under the table.",
			},
			keys: []keyHelp{
				{"enter", "its own screen; changes nothing"},
				{"n", "a form: the name and where its database is (SQLite, or Postgres whose address this program reads from a variable or a file and never shows); the new tenant is selected after"},
				{"d", "unregisters the tenant after you type its name; nothing is deleted from disk"},
			},
			cmds: []keyHelp{
				cmd("nopacs tenant list", "list the tenants"),
				cmd("nopacs tenant create <name>", "make a tenant (an admin)"),
				cmd("nopacs tenant show <name>", "one tenant in full"),
			},
			more: "docs/concepts/archive.md",
		},
		topicTenant: {
			name: "a tenant",
			what: []string{
				"This is one tenant, as four panels: Holds (patients, studies, series, instances, and receptions arriving now), Space (each storage and the quota), Nodes (the receivers that take data in and the senders that send it out, with their state, AE title and port) and Waiting (what needs a decision: quarantined files, a quota past its warning, scrub findings, corrections, retention due or paused). Under them are the places that open everything it has, grouped by what you come to do and reached by the arrows and enter: no letter opens a place.",
				"A space bar shows what a storage uses against its capacity, or against what it uses and has free, and the quota bars use against each bound; the numbers and the percentage stand beside every bar. A dot's color says how a thing stands (green fine, orange waiting, red failed, gray off) and the word beside it says the same without color.",
				"The panels stand two side by side on a terminal 78 columns wide or more, one under the other on a narrower one. The screen reads itself again every few seconds while it is in front.",
			},
			keys: []keyHelp{
				{"up/down", "move through the places under the panels, grouped by what you come to do; the one chosen is marked"},
				{"left/right", "jump to the next or previous group (Explore, Data in, Data out, Care, De-identify, Admin)"},
				{"enter", "opens the chosen place: catalog (patient, study, series and instance, with sizes), receivers, senders, quarantine (files held, to release or reject), webhooks, settings, grants and audit (admins), and the tenant's removal (installation admin)"},
				{"/", "the command bar: type the start of a place and enter goes straight there"},
			},
			cmds: []keyHelp{
				cmd("nopacs tenant show <tenant>", "the tenant's record"),
				cmd("nopacs tenant status <tenant>", "counts, receivers, storages, quota"),
			},
			more: "docs/concepts/archive.md",
		},
		topicStatus: {
			name: "status",
			what: []string{
				"Status is the tenant's health in one page of panels: Holds (counts and receptions in progress by step, as bars), Flow (files received and archived per second, and the incoming area against its limit), Space (each storage's use as a bar, its tier, encryption and how much the scrub has proven, then the quota), Nodes (each receiver and sender with its state), Replicas and retention (each replica as a bar of the series it holds in step) and Waiting (what needs a decision).",
				"It follows the tenant's event stream, so it updates as studies arrive; the top line says live, and ctrl+p pauses it.",
			},
			cmds: []keyHelp{cmd("nopacs tenant status <tenant>", "the same page once"), cmd("nopacs health", "whether the server itself is up")},
			more: "docs/operate/health.md",
		},
		topicKeys: {
			name: "keys",
			what: []string{
				"A key is what a person or a system presents to the API. It is shown once, when it is made, and stored only hashed. It has an id, a holder, an expiry and grants (a role on a tenant or on the installation).",
				"Status says active, revoked or expired. Renew makes a new key and ends the old one; revoke ends one now.",
			},
			keys: []keyHelp{
				{"a", "makes a key: its holder, its lifetime chosen as 30 days, 90 days, a year, a date or never (each shown as a date and how far off, none longer than the installation allows), whether it is masked, its role and where, the networks and a client certificate; a summary says \"key for X, operator on lab1, expires DATE\" and nothing is made until you choose Make the key; one request then makes the key with its roles and shows the secret once"},
				{"networks and certificate", "the networks a key's requests may come from and the client certificate they must come with; empty lifts the rule"},
				{"i", "the local operator only: reinstates the keys a restore suspended, this one or every one; asks you to type reinstate"},
				{"w", "makes a new key with the same holder and roles, shown once; the old key keeps working for the overlap you pick, then stops; asks first"},
				{"x", "moves the key's end later, in place: its secret, roles and rules stay, so its holder does nothing; asks how long"},
				{"r", "the key stops working at once; asks first"},
				{"g", "the roles this key holds"},
				{"p", "the pending key requests: people who hold no key ask for one, and an administrator whose key is not masked decides here"},
				{"y", "on a pending request: approves it with the code its asker read out; the role, the life and whether it is masked are chosen (the asker's choices preset), a summary says what will happen, and nothing is approved until you choose Approve the request; an unmasked key is warned about, since it sees original patient values"},
				{"f", "on a pending request: refuses it with a reason its asker is shown; a summary comes first"},
				{"F", "refuses every pending request, or those of one tenant, with a reason; the summary says how many"},
				{"b", "the addresses and keys blocked for failed calls: each refused at once until access.block-time passes"},
				{"l", "on a block: lifts it now and forgets its failed calls; a revoked or expired key stays so, and a masked key may not lift one"},
			},
			cmds: []keyHelp{
				cmd("nopacs key list", "the keys"),
				cmd("nopacs key requests [--tenant T]", "the pending key requests"),
				cmd("nopacs key blocks", "the addresses and keys blocked for failed calls"),
				cmd("nopacs key unblock <address | key-id>", "lift one block before its time"),
				cmd("nopacs key approve <id> --code CODE [--role ROLE] [--expires 30d] [--masked]", "approve one with the code its asker read out"),
				cmd("nopacs key refuse (<id> | --all-pending) --reason TEXT", "refuse one request, or every pending one"),
				cmd("nopacs key create --holder TEXT [--expires 90d | --no-expiry]", "make a key and show it once"),
				cmd("nopacs key revoke <id> [--with-successors]", "end a key now, and with the flag every key made from it by renewing"),
				cmd("nopacs key rotate <id> [--overlap 24h]", "renew: make a replacement, keep the old one for the overlap"),
				cmd("nopacs key extend <id> (--by 30d | --until DATE)", "move the key's end later, in place"),
				cmd("nopacs key set <id> --network CIDR --client-cert-sha256 HEX", "change where a key may come from"),
				cmd("nopacs key reinstate (--all | <id>...)", "let suspended keys work again (local operator)"),
			},
			more: "docs/concepts/security.md",
		},
		topicGrants: {
			name: "grants",
			what: []string{
				"A grant gives a key a role on one tenant or on the whole installation. Roles in order: reader (look), operator (change data and run jobs), admin (change who may do what). The server checks every call; this screen only keeps you from offering what would be refused.",
			},
			keys: []keyHelp{
				{"a", "adds a role: replaces the key's role on that scope; asks for the scope or the key and the role, then says what it does, and sets it only when you choose Set the role; the note ends with the command that puts it back"},
				{"m", "on a tenant's grants, for an admin on the installation: makes a key with a role on this tenant in one flow, then lands here with the new key selected"},
				{"d", "removes the grant; asks first"},
			},
			cmds: []keyHelp{
				cmd("nopacs grant list (--key-id ID | --tenant T | --installation)", "the grants of a key, or on a tenant or the installation"),
				cmd("nopacs grant set <key-id> --role ROLE --tenant T", "give or change a role (--installation for the whole installation)"),
				cmd("nopacs grant unset <key-id> --tenant T", "take it away"),
			},
			more: "docs/concepts/security.md",
		},
		topicSettings: {
			name: "settings",
			what: []string{
				"A setting is a named value that changes how the server behaves. The installation holds defaults; a tenant may override the ones marked so. Each line says which value applies: the tenant's own, the installation's, or the built-in default; the line under the cursor shows all three and the range the setting accepts.",
				"Enter changes the selected setting with a field fitted to it: true or false, one of its choices, or a value with its range shown. What each setting is comes from the server.",
			},
			keys: []keyHelp{
				{"enter", "changes the selected setting; the server checks the value and refuses a wrong one"},
				{"d", "removes the scope's own value so the value above applies again; asks you to type the name"},
				{"u", "undo: puts the last setting you changed back to the value it had, or removes the value it had none of; says what it does first. A secret's earlier value is never kept, so it is not put back"},
				{"a", "adds a value by name: picks the setting, fits the field, and says what changes before it is set"},
				{"l", "the plain list of settings, as the command lists them"},
			},
			cmds: []keyHelp{
				cmd("nopacs setting list --definitions [--tenant T]", "every setting with its form, default, range and meaning"),
				cmd("nopacs setting list [--tenant T]", "the values set"),
				cmd("nopacs setting set <name> <value>", "set one"),
				cmd("nopacs setting unset <name>", "remove one"),
			},
			more: "docs/operate/settings.md, and the full list in docs/reference/settings.md",
		},
		topicTenantSetting: {
			name: "tenant settings",
			what: []string{
				"The tenant's settings are grouped into areas you recognize: receiving, de-identification, storage and space, retention, sending, quotas, Query/Retrieve, search, access and other. Each line shows the value, whether it is the tenant's own or inherited from the installation, and what it means; the line under the cursor shows the tenant's own, the installation's and the built-in value, and the range.",
				"Press enter on a line to change it with a field fitted to it (true or false, a choice, or a value with its range shown); the server checks the value. A tenant's own value can be removed with d so the installation's applies again, and the last change put back with u.",
			},
			keys: []keyHelp{
				{"enter", "changes the selected setting on this tenant; asks for the new value"},
				{"d", "removes the tenant's own value so the installation's applies again; asks you to type the name first"},
				{"u", "undo: puts the last setting you changed on this tenant back, after saying what it does"},
				{"l", "the plain list of settings, as the command lists them"},
			},
			cmds: []keyHelp{
				cmd("nopacs setting list --tenant T", "the values the tenant sets"),
				cmd("nopacs setting set <name> <value> --tenant T", "set one for the tenant"),
			},
			more: "docs/operate/settings.md",
		},
		topicAudit: {
			name: "audit log",
			what: []string{
				"The audit log records every call made to the server and every step it takes on its own: which key or local user, what, when, from where, and whether it was done, refused or failed. A person reads it to find who changed something, or who was turned away.",
				"A change is a call that alters what the server keeps: a key made, a setting set, data deleted. A read only looks: a list, a status, a download. Reads are recorded too, so the list starts by showing the changes, and every entry that was refused or failed, and the server leaves the reads out; a change records what each field it changed was before and is after.",
				"Each page of the list is one call to the server, which answers only what the view shows; moving down reads on. tab on an entry, then this request's entries, lists the entries of its request, found by the request's id.",
				"The log is sealed: each entry is chained to the one before it by a hash, and checkpoints of the chain are signed by the installation's key, so an entry changed or taken out afterwards is found by a verification. An entry shows its place in the chain and whether a checkpoint covers it yet; verify the whole log by choosing verify seal.",
			},
			keys: []keyHelp{
				{"s", "on the list: shows the next view, changes and refusals, then everything, then refusals only; reads the log again, changes nothing"},
				{"f", "on the list: narrows the entries by outcome and by a key picked from the keys you may list, or every key; changes only what is shown"},
				{"v", "on the list: reads the log page by page and says whether the seal is intact; shows how far it has come, and esc stops it between pages, with no verdict on a partial check; changes nothing. On the verification, choosing checkpoints lists them: the digest of each can be kept outside to check the log later"},
				{"x", "on the list: writes the sealed entries and checkpoints to a file you name, as JSON lines, readable by you alone; a file already there is never replaced (an admin of the log)"},
				{"p", "on the list: the public keys that check the signatures, each with its PEM"},
				{"enter", "on the list: opens the entry, drawn as panels: what happened, who, where, the outcome with its reason, and every detail"},
				{"o", "on an entry: opens the key that made the request (an admin of the installation)"},
				{"t", "on an entry: opens the tenant it was about"},
				{"r", "on an entry: lists the entries of the same request, read from five minutes on either side of it"},
				{"e", "on an entry: lists every entry of the same key"},
			},
			cmds: []keyHelp{
				cmd("nopacs audit list [--tenant T] [--outcome refused] [--key-id ID] [--since 24h]", "the entries, newest first; every one, reads included"),
				cmd("nopacs audit verify [--tenant T]", "recompute the hash chain and check the signed checkpoints"),
				cmd("nopacs audit checkpoints [--tenant T]", "the signed checkpoints, newest first"),
				cmd("nopacs audit export [--tenant T] [--out FILE]", "write the sealed entries out as JSON lines for another system"),
				cmd("nopacs audit public-key", "the public key that checks the signatures, as PEM"),
			},
			more: "docs/concepts/security.md",
		},
		topicBackup: {
			name: "backup",
			what: []string{
				"A backup is a copy of what the archive cannot make again from its storages: the master database and each tenant's, without the catalog, which a restore rebuilds from the files. The server makes it while it goes on working and encrypts it with the installation key file before it leaves.",
				"The server can also make backups by itself, into a directory on its own disks (the setting backup.directory) or a bucket of an S3 store (the backup bucket screen); backup.interval schedules them. The backup runs screen lists them and makes one now; each is read back and proven whole, and the newest backup.keep of the schedule's are kept, and as many again of those you ask for. Keep the installation key file somewhere else than the backups. A restore turns the schedule off and removes the directory or bucket from the configuration.",
				"The program writes it to a new file you name, readable by you alone. It gives the file its name only when the server's summary has come and describes exactly the bytes written, so a backup cut short leaves nothing. A file already at the name is never replaced. Check a backup with nopacs-server backup verify, and restore it with nopacs-server backup restore, on the machine that holds the key file.",
			},
			keys: []keyHelp{
				{"enter", "on the form: writes the backup to the file named, and shows its size and SHA-256 when it is whole; esc stops it and leaves no file"},
				{"n", "on the backup runs: asks the server for a backup into its backup directory or bucket now"},
			},
			cmds: []keyHelp{
				cmd("nopacs backup create --out FILE", "the same backup"),
				cmd("nopacs backup runs", "the backups the server made itself"),
				cmd("nopacs backup run", "one of them now; --wait follows it"),
				cmd("nopacs backup bucket set", "the bucket they go to, in place of a directory"),
			},
			more: "docs/operate/backup.md",
		},
		topicContexts: {
			name: "contexts",
			what: []string{
				"A context is a saved way to reach one server: its address and the file that holds its key. This command line can know several, for example a test server and the real one.",
				"Switching changes which server every screen talks to; the screens opened over the old one are closed.",
				"A context whose key was asked for with nopacs key request and not yet approved shows the state waiting for approval. The program sends its key nowhere, since the server does not know it and each call with it counts as a failed call of this computer; enter and make default explain instead. Ask where the request stands with nopacs key request status --context NAME.",
				"With no server known at all the program opens on a screen that asks for one: an address and a key file (or this computer's local socket when the server is on this machine), checks the key with the server, saves the context and opens home.",
			},
			keys: []keyHelp{
				{"enter", "asks first, then switches every screen to that server after checking that it answers"},
				{"a", "adds a context: the server's address and the file that holds your key, checked with the server before anything is saved"},
				{"d", "removes the context under the cursor from the file after you type its name; its key file is never touched"},
				{"r", "renews the key this program uses: its successor is written to a file only you can read, the file of the context in use replaced once the new key is whole"},
				{"c", "dials each server to see which answer now; changes nothing"},
			},
			cmds: []keyHelp{
				cmd("nopacs context list", "the contexts"),
				cmd("nopacs context add <name> --server URL --key-file PATH", "save one"),
				cmd("nopacs context remove <name>", "remove one; the key file stays"),
				cmd("nopacs context use <name>", "make one the default"),
			},
			more: "docs/use/command-line.md",
		},
		topicClocks: {
			name: "retention clocks",
			what: []string{
				"Retention counts time from the server's clock. If the clock jumps (a bad time source, a restored machine), disposal could run early, so the server pauses every tenant's retention clock until a person confirms the time.",
				"This screen lists each tenant's clock: running, or paused with its reason. Nothing is disposed of while a clock is paused.",
			},
			keys: []keyHelp{{"c", "confirms the time for every paused tenant; asks first; retention resumes from the confirmed time"}},
			cmds: []keyHelp{cmd("nopacs retention clock <tenant>", "show one tenant's clock; --confirm TIME --reason TEXT confirms it")},
			more: "docs/use/retention.md",
		},
	}
}
