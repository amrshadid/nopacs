// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/amrshadid/nopacs/internal/mcp"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tools that change things, one per kind of thing the archive is
// configured with: an assistant picks the tool by what it wants to change,
// then the command by the action, which is the command line's own name for
// it. One tool a command would list well over a hundred tools, more than an
// assistant reads well; one tool for everything would hide what each may
// do. Each tool's description names its commands and what the server
// refuses a masked key among them.
const (
	toolSettings    = "manage_settings"
	toolTenants     = "manage_tenants"
	toolKeys        = "manage_keys"
	toolGrants      = "manage_grants"
	toolStorages    = "manage_storages"
	toolReceivers   = "manage_receivers"
	toolPeers       = "manage_peers"
	toolProfiles    = "manage_profiles"
	toolRoutes      = "manage_routes"
	toolRetention   = "manage_retention"
	toolQuarantine  = "manage_quarantine"
	toolCorrections = "manage_corrections"
	toolJobs        = "manage_jobs"
	toolPackages    = "manage_packages"
	toolStudyLinks  = "manage_study_links"
	// toolPrepared prepares patients and studies before their files arrive.
	toolPrepared = "manage_prepared"
	// toolDatasets makes, reads, resolves and deletes dataset snapshots.
	toolDatasets = "manage_datasets"
	toolAudit    = "verify_audit"
	// toolSavedSearches runs the commands that keep, list and remove a
	// tenant's saved searches; a saved search is run with search's saved_search.
	toolSavedSearches = "saved_searches"
	// toolAddTopics and toolRemoveTopics each run one command: put topics on a
	// row, take them off. read_topics reads them.
	toolAddTopics    = "add_topics"
	toolRemoveTopics = "remove_topics"
	// toolChangeTopicsBySearch changes the topics of every row a search finds.
	toolChangeTopicsBySearch = "change_topics_by_search"
)

// mcpChangeTool is one tool that runs commands of the command line.
type mcpChangeTool struct {
	name, title, intro string
	// nouns are the command line's nouns whose commands the tool leaves to a
	// person, listed in its description with the reason.
	nouns []string
	// destructive and idempotent are the tool's hints.
	destructive, idempotent bool
}

// mcpChangeTools are the tools that run commands, in the order listed.
var mcpChangeTools = []mcpChangeTool{
	{toolSettings, "Settings", "Read and change the installation's and a tenant's settings. setting list --definitions answers every setting with what it means, its default and its bounds; read it before a change.",
		[]string{"setting"}, true, true},
	{toolTenants, "Tenants", "Create tenants (needs a masked key that is admin on the installation). Deleting one is left to a person.",
		[]string{"tenant"}, false, false},
	{toolKeys, "Keys", "Extend, revoke and set the network rules of other masked keys (needs admin on the installation); a masked key may also revoke itself. A person's key is refused, and a new or rotated key is never made here: its secret would be answered into this conversation.",
		[]string{"key"}, true, false},
	{toolGrants, "Grants", "Set and unset another masked key's role on a tenant or on the installation, within what this key may hand out, never admin. A person's key and this key's own grants are refused.",
		[]string{"grant"}, true, true},
	{toolStorages, "Storages and replicas", "Test and delete storages, detach and verify replicas, repair from a replica, switch a primary, recall from an archive tier. Creating or updating a storage, and attaching or filling a replica, choose where the archive's bytes go and are left to a person.",
		[]string{"storage", "replica"}, true, false},
	{toolReceivers, "Receivers", "Create, update and delete a tenant's receivers (DIMSE, STOW-RS, import), their callers, naming, quiet period, limits and TLS.",
		[]string{"receiver"}, true, false},
	{toolPeers, "Senders and nodes", "Test the connection to a sender or a node, and delete a sender. Creating or updating a sender or a node names where data goes and is left to a person.",
		[]string{"sender", "node", "webhook"}, true, false},
	{toolProfiles, "De-identification profiles", "Store a profile version from a document, check a document, describe a profile, compare two versions.",
		[]string{"profile", "deid"}, false, true},
	{toolRoutes, "Routing rule sets", "Store a receiver's routing rule set from a document, dry-run it over archived studies, explain how an archived instance is routed. Activating a version is left to a person, as it may start forwards.",
		[]string{"route"}, false, false},
	{toolRetention, "Retention and holds", "Create, update and delete retention rules (--test-only first shows what the change would make due, by month, saving nothing); confirm the clock after a jump; place and release holds.",
		[]string{"retention", "hold"}, true, false},
	{toolQuarantine, "Quarantine and receptions", "Release or reject a held file, one at a time; retry or discard a failed reception.",
		[]string{"quarantine", "reception"}, true, false},
	{toolCorrections, "Corrections", "Delete one target (with the server's preview), relabel, replace from a held file, undo, purge, allow arrivals again.",
		[]string{"correction"}, true, false},
	{toolJobs, "Jobs", "Cancel, pause, resume and retry jobs; start a scrub, a rebuild, an import, a de-identification check or dry run, a search backfill.",
		[]string{"job", "transfer"}, true, false},
	{toolSavedSearches, "Saved searches", "Keep a search by name in a tenant, list the saved searches this key may see (or show one), and remove one. A saved search is a name, a level, a condition, an order and a description; it is private to the key that made it unless shared, and every run is under the caller's own key, with its grants and mask. A key that may not see original values is not shown the condition or description of a search no masked key wrote: queryWithheld and descriptionWithheld are true and the text is empty. To run one, call search with saved_search set to its name.",
		nil, true, false},
	{toolAddTopics, "Add topics to a row", "Add topics to a patient, a study or a series by its labels: short names (1 to 64 of a-z, 0-9, \".\", \"_\" and \"-\", at most 32 on a row) that mark a record so it can be found again. Give the tenant, the row as patient, patient/study or patient/study/series, then each topic, as args: [\"lab1\", \"pat-01/stu-01\", \"to-check\"] (at most " + strconv.Itoa(tenant.MaxTopicsPerChange) + " topics a call, as many as a row holds). A topic grants nothing and changes no file, route, retention or hold; a name the row has already is left as it is. Use read_topics (view names) to reuse a name in use and read_topics (view row) to see a row's.",
		nil, false, true},
	{toolRemoveTopics, "Remove topics from a row", "Remove topics from a patient, a study or a series by its labels. Give the tenant, the row as patient, patient/study or patient/study/series, then each topic, as args: [\"lab1\", \"pat-01/stu-01\", \"to-check\"] (at most " + strconv.Itoa(tenant.MaxTopicsPerChange) + " topics a call, as many as a row holds). Only the names on the row change; a name the row does not hold is left out. Nothing archived is touched.",
		nil, true, true},
	{toolChangeTopicsBySearch, "Change topics by search", "Add or remove topics on every patient, study or series a search finds, as a job. Give action \"topic change\", args [tenant], and flags: level (patient, study or series), query (the search, as the search tool reads it; empty for every row of the level), add and remove (topic names, 1 to 64 of a-z, 0-9, \".\", \"_\" and \"-\"). The first call answers a preview: how many rows the search finds (at most 100000) and the first 20 by their labels, with a confirm token; show it to the person, and only if they approve call again with the token. The job then changes each row as add_topics and remove_topics do: a name a row holds already is left, a row that would hold more than 32 is left as it is. One runs at a time in a tenant; follow it with the jobs tool. A masked key changes only the rows it may see. A topic grants nothing and changes no file, route, retention or hold.",
		nil, true, true},
	{toolPackages, "Download packages", "Make, show, list and revoke download packages: a set (references, an exclusion, a search) frozen as one tar or ZIP behind one link that needs no key and resumes by range, for a platform to hand its user. Making one first answers the server's plan (files, bytes, each archive's exact length, what is left out) with a confirm token; show it to the person, and only if they approve call again with the token. The link is a secret that fetches the archive until the package ends or is revoked, so it is never answered here: the confirmed call writes it to a new private file on the computer that runs this server and answers that file's path, the package's id and what to do next; tell the person where the file is, and never ask for its content. A masked key makes a package of the instances archived de-identified only, and a path template naming anything but the archive's labels and technical attributes is refused. The local operator makes none.",
		[]string{"dataset"}, true, false},
	{toolStudyLinks, "Study links", "Make, show, list and revoke study links: a link opens one study, read-only, in a DICOMweb viewer outside the archive, until it expires or is revoked. Making one first answers what it would open with a confirm token; show it to the person, and only if they approve call again with the token. The link is a secret that reads the study without a key, so it is never answered here: the confirmed call writes it to a new private file on the computer that runs this server and answers that file's path, the link's id and what to do next; tell the person where the file is, and never ask for its content. A masked key's link shows only what that key may see, and a study archived as received is answered as not found. Links are off until an admin of the tenant sets study-link.enabled to true; a masked key may not set it, so when a link is refused for it, tell the person to ask that admin. The local operator makes none.",
		nil, true, false},
	{toolPrepared, "Prepared patients and studies", "Prepare patients and studies before their files arrive: a label and a stable id set aside; then list them, see where each stands (waiting, filled, expired), change a waiting one's label or expiry and remove it. A prepared study is found by its Study Instance UID: making one answers a UID the server made, which the person writes into the files; tell the person it is answered only now. A key that may not see original values gives no UID of its own, reads, changes and removes only what it made, and is not told the id of a study's patient (it is told the ids of the patients it prepared). Files arrive under the prepared labels only at a receiver that accepts given labels, which a person turns on. A prepared record is in no catalog, DICOMweb or C-FIND until its first file is archived, and a series cannot be prepared. Never put a patient's name, identifier or birth date in a label.",
		nil, true, false},
	{toolDatasets, "Dataset snapshots", "Make, show, list, resolve and delete dataset snapshots, and list one's instances. A snapshot is a list that never changes: the instances a search or a list of UIDs named at one moment, each with its SHA-256, size, revision and profile, and one digest for the whole set. Make one when a person wants to know later exactly which images a model was trained on or a study used; \"dataset snapshot resolve\" says what became of each instance since (current, superseded, withdrawn or offline). It copies no file and keeps none from being deleted: to keep the files, export it with manage_packages (\"dataset package create\" with the flag snapshot). Making and deleting answer a preview with a confirm token first; show it to the person, and only if they approve call again with the token. A delete cannot be undone.",
		nil, true, false},
	{toolAudit, "Verify the audit log", "Check the audit log's hash chain and seals, from the installation's or a tenant's log.",
		[]string{"audit"}, false, true},
}

// mcpGlobalFlags are the flags every command shares: how to reach the
// server and how to print. The tools use the key "nopacs mcp" was started
// with and answer JSON, so none is taken.
var mcpGlobalFlags = map[string]bool{
	"context": true, "data-dir": true, "server": true, "key-file": true, "ca-file": true,
	"tls-client-cert": true, "tls-client-key": true, "timeout": true, "json": true, "help": true,
}

// mcpDeniedFlags are the flags no tool takes, with why. A flag that reads or
// writes a file of this computer, or reads its environment or standard
// input, would let the assistant reach what the person never gave it; the
// tools take documents as an argument instead.
var mcpDeniedFlags = map[string]string{ //nolint:gosec // G101: flag names and why they are refused, not credentials.
	"yes":              "the confirm token is the confirmation",
	"wait":             "a call answers at once; follow the job with get_job, and a key request with key_request_status",
	"file":             "it reads a file of this computer",
	"map-csv":          "it reads a file of this computer",
	"uids-file":        "it reads a file of this computer; give the UIDs as args",
	"client-cert":      "it reads a file of this computer; give --client-cert-sha256",
	"credential-file":  "it reads a file of this computer",
	"credential-env":   "it reads this computer's environment",
	"credential-stdin": "it reads standard input",
	"db-env":           "it reads this computer's environment, where a database's address and password are",
	"db-file":          "it reads a file of this computer, where a database's address and password are",
	"out":              "it writes a file of this computer",
	"key-out":          "it writes a file of this computer",
	"link-file":        "the tools choose where a package's or a study's link is written, and never answer it",
	"local":            "it reads files of this computer",
	"document":         `give the document in the "document" argument`,
}

// mcpPreviewFlags are the flags that make a command say what it would do
// and change nothing; a call with one runs at once, without a token.
var mcpPreviewFlags = []string{"dry-run", "preview", "validate"}

// flagRefusal returns why a tool does not take flag f of a command, or ""
// when it does. A file this computer writes is always --out, and --to
// always names where data goes in the archive (a tenant, a patient), so each
// is judged by its name alone.
func flagRefusal(c mcpCover, f *pflag.Flag) string {
	name := f.Name
	switch {
	case mcpGlobalFlags[name]:
		return "a flag of the connection or the output: the tools use the key this server was started with and answer JSON"
	case name == "from" && c.document != "":
		return `give the document in the "document" argument`
	}
	if why, ok := c.refuse[name]; ok {
		return why
	}
	return mcpDeniedFlags[name]
}

// clip cuts a text an assistant sent to n bytes for an error.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// commandAt finds the command at a path of the tree.
func commandAt(root *cobra.Command, path string) *cobra.Command {
	cmd, rest, err := root.Find(strings.Fields(path))
	if err != nil || len(rest) > 0 || cmd == root {
		return nil
	}
	return cmd
}

// mcpUsage is a command's usage line without the program's name and the
// flags placeholder.
func mcpUsage(cmd *cobra.Command) string {
	return strings.TrimSuffix(strings.TrimPrefix(cmd.UseLine(), "nopacs "), " [flags]")
}

// mcpStepsText tells the assistant how a changing tool's two calls go.
const mcpStepsText = `A change takes two calls: the first answers a preview (the exact command line run, what is there now, fields before and after, the server's own preview where there is one) and a confirmToken; show it to the person, and only once they approve call again with the same arguments and confirm_token (single-use, 5 minutes). "Reads only" commands, and calls with --dry-run, --preview, --validate or --test-only (an add or a change checked and tested by the server, nothing saved), run at once. The server decides what this masked key may do; a refusal starts with its reason in capitals. Flags and their meanings: command_help.`

// mcpFlagMeta is what a tool needs of one flag of a command.
type mcpFlagMeta struct {
	// typ is the flag's type as pflag names it ("bool", "stringArray", ...).
	typ string
	// hidden marks a flag no person types, which the tools never take from
	// the assistant (a preview's token given back).
	hidden bool
	// refusal says why the tools do not take it, "" when they do.
	refusal string
}

// mcpCommandMeta is what the tools need of one command, read from the tree
// once, when the server starts, and only read after: calls run at once, and
// cobra builds a command's flag sets lazily, so reading the tree from two
// calls at a time would race.
type mcpCommandMeta struct {
	usage, short, help string
	flags              map[string]mcpFlagMeta
	// hasYes, preview and confirm: whether the command takes --yes, the
	// first of mcpPreviewFlags it takes, and whether it takes --confirm.
	hasYes  bool
	preview string
	confirm bool
}

// mcpHandOver is what is said of a command no tool runs, and of one a masked
// key is refused: the command line for the person to run, and why.
func mcpHandOver(path string, c mcpCover, usage string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "No tool runs this command for an assistant (%s", c.why)
	if c.note != "" {
		b.WriteString(": " + c.note)
	}
	b.WriteString("). The person runs it themselves: nopacs " + usage + "; nopacs " + path + " --help shows its flags.")
	return b.String()
}

// readMeta reads what the tools need of each command: of one a tool runs, its
// flags and help; of one no tool runs, the help that says so and gives the
// person's command line.
func readMeta(root *cobra.Command) map[string]*mcpCommandMeta {
	out := map[string]*mcpCommandMeta{}
	for path, c := range mcpCommands {
		cmd := commandAt(root, path)
		if cmd == nil {
			continue
		}
		m := &mcpCommandMeta{usage: mcpUsage(cmd), short: strings.TrimSuffix(cmd.Short, "."), flags: map[string]mcpFlagMeta{}}
		if c.tool == "" {
			m.help = fmt.Sprintf("%s\n\n%s\n\n%s\n", m.usage, strings.TrimSpace(cmd.Long), mcpHandOver(path, c, m.usage))
			out[path] = m
			continue
		}
		var help strings.Builder
		fmt.Fprintf(&help, "%s (tool %s)\n\n%s\n", m.usage, c.tool, strings.TrimSpace(cmd.Long))
		if cmd.Example != "" {
			fmt.Fprintf(&help, "\nExamples:\n%s\n", cmd.Example)
		}
		help.WriteString("\nFlags (in \"flags\", by name without dashes):\n")
		cmd.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
			fm := mcpFlagMeta{typ: f.Value.Type(), hidden: f.Hidden, refusal: flagRefusal(c, f)}
			m.flags[f.Name] = fm
			if f.Hidden {
				return
			}
			fmt.Fprintf(&help, "  %s (%s): %s", f.Name, fm.typ, f.Usage)
			if fm.refusal != "" {
				fmt.Fprintf(&help, " [not taken by the tools: %s]", fm.refusal)
			}
			help.WriteString("\n")
		})
		if c.note != "" {
			fmt.Fprintf(&help, "\nNote: %s.\n", c.note)
		}
		m.help = help.String()
		_, m.hasYes = m.flags["yes"]
		_, m.confirm = m.flags["confirm"]
		for _, p := range mcpPreviewFlags {
			if _, ok := m.flags[p]; ok {
				m.preview = p
				break
			}
		}
		out[path] = m
	}
	return out
}

// mcpSpecs is every tool that runs commands: the read tools, the tools of this
// computer's own files, and the tools that change the archive, in the order
// they are listed.
func mcpSpecs() []mcpChangeTool {
	return slices.Concat(mcpReadTools, mcpLocalTools, mcpChangeTools)
}

// mcpSelector is the argument that picks the command a tool runs: the view of
// a read tool, the action of any other.
func mcpSelector(tool string) string {
	if slices.ContainsFunc(mcpReadTools, func(s mcpChangeTool) bool { return s.name == tool }) {
		return "view"
	}
	return "action"
}

// specTools builds the tools of specs.
func (t *mcpTools) specTools(specs []mcpChangeTool) []mcp.Tool {
	out := make([]mcp.Tool, 0, len(specs))
	for _, spec := range specs {
		out = append(out, t.changeTool(spec))
	}
	return out
}

// readCommandTools are the read tools that run the command line's read
// commands.
func (t *mcpTools) readCommandTools() []mcp.Tool { return t.specTools(mcpReadTools) }

// localTools are the tools that work on this computer's own files.
func (t *mcpTools) localTools() []mcp.Tool { return t.specTools(mcpLocalTools) }

// changeTools builds the tools that change things by running commands, and
// the help of every command they and the read tools run.
func (t *mcpTools) changeTools() []mcp.Tool {
	out := t.specTools(mcpChangeTools)
	out = append(out, mcp.Tool{
		Name: "command_help", Title: "A command's help",
		Description: "The full help of a command a tool of this server runs: its usage, what it does, its examples and every flag with what it means, and the flags the tools do not take. For a command no tool runs, it answers the exact command line for the person to run themselves and why the assistant does not. Read it before a first call of a command.",
		InputSchema: schema([]string{"command"},
			`"command": {"type": "string", "description": "The command, as an action or a view of a tool names it, or a command the tools leave to a person. Example: \"receiver update\"."}`),
		Static: true,
		Call:   t.commandHelp,
	})
	return out
}

// mcpOwnMembers are the members of a change's answer that are this program's
// own words (the command line, the token, the next step, the document's
// size): the person approves what they show, so they are never cut. The
// members that hold what the archive or a command answered (current, answer,
// serverPreview, notes) keep the cut.
var mcpOwnMembers = []string{"commandLine", "next", "document", "confirmToken", "expiresAt", "action", "preview"}

// changeTool builds one tool from its spec and the commands it runs.
func (t *mcpTools) changeTool(spec mcpChangeTool) mcp.Tool {
	actions := mcpActions(spec.name)
	selector := mcpSelector(spec.name)
	changes, document, tracked := false, false, false
	var b strings.Builder
	b.WriteString(spec.intro)
	b.WriteString("\n\n" + strings.ToUpper(selector[:1]) + selector[1:] + "s (args in the order of the usage; flags by name without dashes):\n")
	for _, path := range actions {
		c := mcpCommands[path]
		changes = changes || !c.reads
		tracked = tracked || c.tracked
		document = document || c.document != ""
		m := t.meta[path]
		if m == nil {
			continue
		}
		fmt.Fprintf(&b, "- %s: %s.", m.usage, m.short)
		if c.reads {
			b.WriteString(" Reads only.")
		}
		if c.document != "" {
			b.WriteString(` Its document is the "document" argument.`)
		}
		if c.note != "" {
			b.WriteString(" Note: " + c.note + ".")
		}
		b.WriteString("\n")
	}
	if changes {
		b.WriteString("\n" + mcpStepsText)
	}
	if refused := mcpRefusedList(spec.nouns...); refused != "" {
		b.WriteString("\n\nLeft to a person, refused to this masked key or not offered: " + refused + ".")
	}
	enum, _ := json.Marshal(actions)
	props := []string{
		`"` + selector + `": {"type": "string", "enum": ` + string(enum) + `, "description": "The command to run, as the command line names it after \"nopacs\"."}`,
		`"args": {"type": "array", "items": {"type": "string"}, "maxItems": ` + strconv.Itoa(mcpArgsBound(spec.name)) + `, "description": "The command's arguments, in the order of its usage. Example: [\"lab1\", \"scanner1\"]."}`,
		`"flags": {"type": "object", "maxProperties": 64, "additionalProperties": {"type": ["string", "number", "boolean", "array"]}, "description": "The command's flags by name without dashes: a string, a number, true or false, or an array of strings for a flag that repeats. Example: {\"tenant\": \"lab1\", \"quiet-period\": \"2m\"}."}`,
	}
	if document {
		props = append(props, `"document": {"type": "string", "description": "The document a command reads (a profile document, a routing rule set), as its JSON text."}`)
	}
	if changes {
		props = append(props, `"confirm_token": {"type": "string", "description": "The confirm_token of this change's preview, given only after the person approved it. Leave it out to get the preview."}`)
	}
	// A tool whose commands only read still carries a changing tool's hints
	// when one of them writes on this computer, so a host asks before it.
	hinted := changes || tracked
	return mcp.Tool{
		Name: spec.name, Title: spec.title, Description: b.String(),
		InputSchema: schema([]string{selector}, props...),
		OwnMembers:  mcpOwnMembers,
		Changes:     hinted, Destructive: hinted && spec.destructive, Idempotent: !hinted || spec.idempotent,
		Call: func(ctx context.Context, args mcp.Args) (string, error) {
			return t.callChange(ctx, spec.name, args)
		},
	}
}

// commandHelp answers command_help, from what was read at the start.
func (t *mcpTools) commandHelp(_ context.Context, args mcp.Args) (string, error) {
	path, err := mcpText(args, "command")
	if err != nil {
		return "", err
	}
	path = strings.Join(strings.Fields(strings.TrimPrefix(strings.TrimSpace(path), "nopacs ")), " ")
	m, ok := t.meta[path]
	if !ok {
		return "", mcpInvalid("%q is not a command of the command line; agent_guide lists them all", clip(path, 64))
	}
	return m.help, nil
}
