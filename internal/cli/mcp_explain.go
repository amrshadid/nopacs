// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"strings"

	"github.com/amrshadid/nopacs/internal/mcp"
)

// toolNote is what a tool's description says besides what its author wrote:
// when to use it, the tool to call before, the tools to call after, and the
// command of the command line it matches. A model reads every description on
// every turn, so each part is a few words.
type toolNote struct {
	// when is the situation that calls for the tool, in a clause.
	when string
	// command is the command of the command line the tool matches, without
	// the program's name; none says why it has none.
	command, none string
	// first is the tool to call before, empty when it can be the first call.
	first string
	// next are the tools to call after.
	next []string
}

// mcpToolNotes is the table of every tool's note. TestMCPToolsExplainThemselves
// fails for a tool whose finished description names no command and no later
// tool, and for a name that is no tool, so a renamed tool is never left in a
// description or a flow.
var mcpToolNotes = map[string]toolNote{
	"list_tenants":           {when: "to see which archives this key may read", command: "tenant list", next: []string{"list_patients", "search_attributes"}},
	"list_patients":          {when: "to see who a tenant holds", command: "catalog patients", first: "list_tenants", next: []string{"list_studies", "search"}},
	"list_studies":           {when: "to see a patient's studies, or the newest of a tenant", command: "catalog studies", first: "list_patients", next: []string{"list_series", "study_completion"}},
	"list_series":            {when: "to see a study's series with modality, size and description", command: "catalog series", first: "list_studies", next: []string{"series_metadata", "view_images", "download_data"}},
	"search":                 {when: "to find rows by what their files hold", command: "search", first: "search_attributes", next: []string{"series_metadata", "export_search", "download_data"}},
	"search_attributes":      {when: "before writing a condition, to learn which fields a tenant can search", command: "search attributes", first: "list_tenants", next: []string{"search"}},
	"series_metadata":        {when: "to read the header values of one series' instances", command: "series show --metadata", first: "list_series", next: []string{"view_images", "download_data"}},
	"study_completion":       {when: "to know whether a study's arrival has settled, after files were sent or uploaded", command: "study ingest", first: "list_studies", next: []string{"list_series"}},
	"list_jobs":              {when: "to see what ran or is running in a tenant", command: "job list", first: "list_tenants", next: []string{"get_job"}},
	"get_job":                {when: "to follow one job", command: "job show", first: "list_jobs", next: []string{"job_report", "manage_jobs"}},
	"job_report":             {when: "to read what a finished job did, row by row", command: "job report", first: "get_job", next: []string{"get_job"}},
	"export_search":          {when: "to get a search's rows as a table of the fields asked", command: "search export", first: "search", next: []string{"download_data"}},
	"agent_guide":            {when: "to learn every command of the command line, to tell a person what to run themselves", command: "agent-guide", next: []string{"command_help"}},
	toolShowRecord:           {when: "to read one patient, study or series row with its counts and state", command: "patient show, study show and series show", first: "list_series", next: []string{"series_metadata", "view_images", "read_topics"}},
	toolJobDetails:           {when: "to see why a job failed or what a scrub found, beyond its report", command: "job failures, files, units, finding and findings", first: "get_job", next: []string{"job_report", "manage_jobs"}},
	toolReadStorage:          {when: "to see where a tenant's bytes are kept, how full they are and which replicas copy them", command: "storage list, show, status and replica list", first: "list_tenants", next: []string{"manage_storages", "list_jobs"}},
	toolReadEndpoints:        {when: "to see what receives files, what they are sent to, and the transfers and worklist steps", command: "receiver, sender, node, webhook, transfer and worklist list and show, and transfer provenance", first: "list_tenants", next: []string{"manage_receivers", "manage_peers", "study_completion"}},
	toolReadProfiles:         {when: "to read a de-identification profile, its versions, the codes, the pixel templates or the coverage", command: "profile list, show, versions, bases, export and lookup list; deid template list and coverage", first: "list_tenants", next: []string{"manage_profiles"}},
	toolReadRoutes:           {when: "to read how a receiver routes what it receives", command: "route get, hits, list and export", first: "read_endpoints", next: []string{"manage_routes"}},
	toolReadAccess:           {when: "to see who may do what: the keys, the grants, and who this key is", command: "key list and show, grant list and whoami", next: []string{"manage_keys", "manage_grants"}},
	toolReadAudit:            {when: "to read what was done and by which key", command: "audit list, checkpoints and public-key", first: "list_tenants", next: []string{"verify_audit"}},
	toolReadRetention:        {when: "to see retention rules, what comes due and the holds on data", command: "retention rule list and show, retention due, hold list and show", first: "list_tenants", next: []string{"manage_retention"}},
	toolReadHeld:             {when: "to see what is quarantined, failed, corrected or rejected", command: "quarantine, reception, correction and rejection list and show; correction batch-targets", first: "list_tenants", next: []string{"manage_quarantine", "manage_corrections", "study_completion"}},
	toolReadTenant:           {when: "to read a tenant's state and counts, or the server's health and version", command: "tenant show and status, health and version", first: "list_tenants", next: []string{"list_jobs", "read_storage"}},
	toolReadTopics:           {when: "to read the topics on a patient, study or series, or the topic names in use", command: "topic show and topic list", first: "list_series", next: []string{"add_topics", "remove_topics"}},
	toolViewImages:           {when: "to look at a series' images: a sheet of many, a page of every image, one image, or every attribute of one", none: "no command of the command line shows images; a person uses the program or a viewer, and series show --metadata reads the header", first: "list_series", next: []string{"series_metadata", "download_data"}},
	toolContexts:             {when: "to see the servers and keys saved on this computer, check which are up, or make one the person's current context", command: "context list, show and use", next: []string{"key_request_status", "list_tenants"}},
	toolKeyRequestStatus:     {when: "to ask where a key request made on this computer stands", command: "key request status", first: "contexts", next: []string{"contexts"}},
	"verify_audit":           {when: "to check the audit log has not been altered", command: "audit verify", first: "command_help", next: []string{"list_tenants"}},
	"command_help":           {when: "before the first call of a command a manage_ tool runs", command: "COMMAND --help", first: "agent_guide", next: []string{"manage_settings", "manage_jobs"}},
	toolSettings:             {when: "to read or change a setting", command: "setting ...", first: "command_help", next: []string{"manage_settings", "list_tenants"}},
	toolTenants:              {when: "to create a tenant", command: "tenant create", first: "command_help", next: []string{"list_tenants"}},
	toolKeys:                 {when: "to extend, revoke or set network rules of another masked key", command: "key ...", first: "command_help", next: []string{"manage_grants"}},
	toolGrants:               {when: "to give or take another masked key's role", command: "grant ...", first: "command_help", next: []string{"manage_keys"}},
	toolStorages:             {when: "to test a storage or manage a replica", command: "storage ... and replica ...", first: "command_help", next: []string{"list_jobs"}},
	toolReceivers:            {when: "to create or change what receives files", command: "receiver ...", first: "command_help", next: []string{"study_completion"}},
	toolPeers:                {when: "to test a connection to a sender or a node", command: "sender ... and node ...", first: "command_help", next: []string{"list_jobs"}},
	toolProfiles:             {when: "to store or check a de-identification profile", command: "profile ...", first: "command_help", next: []string{"manage_receivers"}},
	toolRoutes:               {when: "to store or dry-run a routing rule set", command: "route ...", first: "command_help", next: []string{"manage_receivers"}},
	toolRetention:            {when: "to set retention rules or place and release holds", command: "retention ... and hold ...", first: "command_help", next: []string{"list_jobs"}},
	toolQuarantine:           {when: "to release or reject a file held in quarantine", command: "quarantine ... and reception ...", first: "command_help", next: []string{"study_completion"}},
	toolCorrections:          {when: "to relabel, replace, delete or undo a correction", command: "correction ...", first: "command_help", next: []string{"list_jobs", "list_patients"}},
	toolJobs:                 {when: "to start, pause, resume, retry or cancel a job", command: "job ... and search backfill", first: "command_help", next: []string{"list_jobs", "get_job"}},
	toolSendData:             {when: "to send archived data to one of the senders the tenant lists for masked keys (mask.send-to)", command: "job create TENANT --sender NAME (PATIENT[/STUDY[/SERIES]] or --from-search CONDITION)", first: "list_series", next: []string{"get_job", "list_jobs"}},
	toolPackages:             {when: "to make a download package, a link a platform fetches instead of a copy here", command: "dataset package ...", first: "list_series", next: []string{"download_data"}},
	toolDatasets:             {when: "to write down exactly which instances a set is, and to see later what became of each", command: "dataset snapshot ...", first: "search", next: []string{toolPackages}},
	toolStudyLinks:           {when: "to open one study in a viewer outside the archive", command: "study link ...", first: "list_studies", next: []string{"study_completion"}},
	toolPrepared:             {when: "to set a label and an id aside for a patient or a study whose files have not arrived", command: "prepared patient and prepared study ...", first: "list_tenants", next: []string{"study_completion"}},
	toolSavedSearches:        {when: "to keep, list or remove a named search", command: "search save, search saved, search unsave", first: "search", next: []string{"search"}},
	toolAddTopics:            {when: "to mark a row with topics so it can be found again", command: "topic add", first: "read_topics", next: []string{"read_topics"}},
	toolRemoveTopics:         {when: "to take topics off a row", command: "topic remove", first: "read_topics", next: []string{"read_topics"}},
	toolChangeTopicsBySearch: {when: "to add or remove topics on every row a search finds", command: "topic change", first: "search", next: []string{"list_jobs", "read_topics"}},
}

// explained returns the tools with each description finished by its note:
// when to use it, what it needs first, what comes next and the command it
// matches. A tool whose description already says all four (the two that read
// and upload a disc, the download) is left as written; the test checks the
// result of both.
func explained(tools []mcp.Tool) []mcp.Tool {
	out := make([]mcp.Tool, len(tools))
	for i, tool := range tools {
		out[i] = tool
		n, ok := mcpToolNotes[tool.Name]
		if !ok {
			continue
		}
		var b strings.Builder
		b.WriteString(tool.Description)
		b.WriteString("\n\nUse it " + n.when + ".")
		if n.first != "" {
			b.WriteString(" Needs first: " + n.first + ".")
		}
		if len(n.next) > 0 {
			b.WriteString(" Next: " + strings.Join(n.next, ", ") + ".")
		}
		if n.command != "" {
			b.WriteString(" Command line: nopacs " + n.command + ".")
		} else {
			b.WriteString(" Command line: none (" + n.none + ").")
		}
		out[i].Description = b.String()
	}
	return out
}

// outputSchema is the JSON Schema of a tool's answer: an object whose members
// are the ones given. Only members the answer always has the type of are
// listed, and none is required, since an answer leaves out what is empty.
func outputSchema(members ...string) json.RawMessage {
	return json.RawMessage(`{"type": "object", "properties": {` + strings.Join(members, ", ") + `}}`)
}

// textMember, boolMember, arrayMember and objectMember write one member of an
// output schema.
func textMember(name string) string   { return `"` + name + `": {"type": "string"}` }
func boolMember(name string) string   { return `"` + name + `": {"type": "boolean"}` }
func arrayMember(name string) string  { return `"` + name + `": {"type": "array"}` }
func objectMember(name string) string { return `"` + name + `": {"type": "object"}` }
func numberMember(name string) string { return `"` + name + `": {"type": "integer"}` }

// mcpOutputs are the members of each tool's answer that is a JSON object,
// from the code that writes it. A list answers its rows under one name with
// the next page's token; a change answers its preview or its result. A tool
// whose answer is text (agent_guide, command_help) or pictures has none.
var mcpOutputs = map[string][]string{
	"list_tenants":      {arrayMember("tenants"), textMember("nextPageToken"), textMember("truncated")},
	"list_patients":     {arrayMember("patients"), textMember("nextPageToken"), textMember("truncated")},
	"list_studies":      {arrayMember("studies"), textMember("nextPageToken"), textMember("truncated")},
	"list_series":       {arrayMember("series"), textMember("nextPageToken"), textMember("truncated")},
	"search":            {arrayMember("patients"), arrayMember("studies"), arrayMember("series"), arrayMember("instances"), numberMember("totalCount"), boolMember("totalIsLowerBound"), boolMember("originalsMayBeOmitted"), textMember("note"), arrayMember("facet"), textMember("nextPageToken"), textMember("truncated")},
	"search_attributes": nil,
	"series_metadata":   {arrayMember("instances"), textMember("nextPageToken"), textMember("truncated")},
	"study_completion":  {arrayMember("arrivals"), boolMember("settled"), boolMember("arrivalsTruncated"), textMember("truncated")},
	"list_jobs":         {arrayMember("jobs"), textMember("nextPageToken"), textMember("truncated")},
	"get_job":           nil,
	"job_report":        {arrayMember("studies"), textMember("nextPageToken"), textMember("truncated")},
	"export_search":     {arrayMember("rows"), boolMember("more"), textMember("truncated")},
	toolReadTopics:      {arrayMember("names"), textMember("nextPageToken"), textMember("truncated")},
	toolDicomdirTree:    {objectMember("tree"), textMember("next")},
	toolUploadSelection: {boolMember("preview"), boolMember("uploaded"), textMember("tenant"), textMember("confirmToken"), textMember("expiresAt"), numberMember("files"), numberMember("stored"), arrayMember("receptions"), textMember("next")},
}

// mcpChangeOutput is the answer of every tool that runs commands, the read
// tools included: a preview with its token, or what the command answered.
var mcpChangeOutput = []string{boolMember("preview"), boolMember("done"), textMember("action"), textMember("commandLine"), textMember("confirmToken"), textMember("expiresAt"), textMember("next"), textMember("truncated")}

// withOutputs declares each tool's output schema from the table above; the
// tools that run commands share one.
func withOutputs(tools []mcp.Tool) []mcp.Tool {
	changing := map[string]bool{}
	for _, s := range mcpSpecs() {
		changing[s.name] = true
	}
	for i := range tools {
		if len(tools[i].OutputSchema) > 0 {
			continue
		}
		switch members, ok := mcpOutputs[tools[i].Name]; {
		case ok:
			tools[i].OutputSchema = outputSchema(members...)
		case changing[tools[i].Name]:
			tools[i].OutputSchema = outputSchema(mcpChangeOutput...)
		}
	}
	return tools
}
