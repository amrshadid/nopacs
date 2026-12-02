package cli

import (
	"encoding/json"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/mcp"
)

// mcpTools are the tools "nopacs mcp" offers, over one client.
type mcpTools struct {
	a    *app
	c    *client.Client
	root *cobra.Command
	// confirms issues and redeems the confirm tokens of changes, under a
	// key this process draws and never writes down.
	confirms *mcp.Confirmations
	// meta is what the tools that run commands need of each, read from the
	// tree once when the tools are built and only read after.
	meta map[string]*mcpCommandMeta
}

// Bounds of the tools' answers: a list's rows, an export's rows, the
// instances of one metadata answer, and the length of a text argument.
const (
	mcpDefaultRows   = 25
	mcpMaxRows       = 200
	mcpDefaultExport = 100
	mcpMaxExport     = 1000
	mcpMaxInstances  = 20
	mcpMaxText       = 4096
	mcpMaxAttributes = 100
)

// The JSON Schema pieces the tools share: written once so every tool
// describes a tenant, a page and a limit in the same words.
const (
	schemaTenant = `"tenant": {"type": "string", "description": "The tenant's name, as list_tenants answers it. Example: \"lab1\"."}`
	schemaLimit  = `"limit": {"type": "integer", "minimum": 1, "maximum": 200, "description": "How many rows to answer, 25 when not given."}`
	schemaPage   = `"page_token": {"type": "string", "description": "The nextPageToken of the previous answer, to read the next page. Leave it out for the first page."}`
	schemaLevel  = `"level": {"type": "string", "enum": ["scan", "session", "subject"], "description": "What each row is: scan (the default), session or subject."}`
	schemaCond   = `"condition": {"type": "string", "description": "A condition in the condition language (read the resource nopacs://guide/conditions). Leave it out for every row. Example: Modality == \"MR\" and SliceThickness < 1.5"}`
)

// schema makes an object schema of the properties given and the names
// required; no other argument is accepted.
func schema(required []string, props ...string) json.RawMessage {
	s := `{"type": "object", "additionalProperties": false, "properties": {`
	for i, p := range props {
		if i > 0 {
			s += ", "
		}
		s += p
	}
	s += "}"
	if len(required) > 0 {
		r, _ := json.Marshal(required)
		s += `, "required": ` + string(r)
	}
	return json.RawMessage(s + "}")
}

// list is every tool, in the order an assistant meets them: the read tools,
// then the tools that run the command line's commands.
func (t *mcpTools) list() []mcp.Tool {
	return append(t.readTools(), t.changeTools()...)
}

// readTools are the tools that read the archive.
func (t *mcpTools) readTools() []mcp.Tool {
	return []mcp.Tool{
		{
			Name: "list_tenants", Title: "List tenants",
			Description: "List the tenants this key can read, with their state. A tenant is one archive of its own (one lab, one study). Call this first; every other tool takes a tenant's name.",
			InputSchema: schema(nil, schemaLimit, schemaPage),
			Call:        t.listTenants,
		},
		{
			Name: "list_subjects", Title: "List subjects",
			Description: "List a tenant's subjects (the people imaged, by their de-identified label), with how many sessions, instances and bytes each holds.",
			InputSchema: schema([]string{"tenant"}, schemaTenant,
				`"label_prefix": {"type": "string", "description": "Only subjects whose label starts with this. Example: \"sub-0\"."}`,
				schemaLimit, schemaPage),
			Call: t.listSubjects,
		},
		{
			Name: "list_sessions", Title: "List sessions",
			Description: "List a tenant's sessions (studies), of one subject or of all, with their date, scans and size, newest first. label_prefix lists by label, the dates by study date; give label_prefix, the dates or modality, not two of them.",
			InputSchema: schema([]string{"tenant"}, schemaTenant,
				`"subject": {"type": "string", "description": "Only this subject's sessions, by its label. Example: \"sub-01\"."}`,
				`"subject_id": {"type": "string", "description": "Only this subject's sessions, by its id instead of its label (the id every row answers, kept through relabels and merges). Example: \"sub_7k2qx4m9a3hd5w6e\"."}`,
				`"label_prefix": {"type": "string", "description": "Only sessions whose label starts with this."}`,
				`"modality": {"type": "string", "description": "Only sessions with a scan of this modality. Example: \"MR\"."}`,
				`"date_from": {"type": "string", "description": "Only sessions whose study date is on or after this day, YYYYMMDD. Example: \"20240101\"."}`,
				`"date_to": {"type": "string", "description": "Only sessions whose study date is on or before this day, YYYYMMDD."}`,
				schemaLimit, schemaPage),
			Call: t.listSessions,
		},
		{
			Name: "list_scans", Title: "List scans",
			Description: "List a tenant's scans (series), of one session, one subject or all, with modality, series number and description, instances and size, newest first.",
			InputSchema: schema([]string{"tenant"}, schemaTenant,
				`"subject": {"type": "string", "description": "Only this subject's scans, by its label."}`,
				`"session": {"type": "string", "description": "Only this session's scans, by its label; needs subject."}`,
				`"subject_id": {"type": "string", "description": "Only this subject's scans, by its id instead of labels."}`,
				`"session_id": {"type": "string", "description": "Only this session's scans, by its id instead of labels."}`,
				`"modality": {"type": "string", "description": "Only scans of this modality. Example: \"CT\"."}`,
				`"description_prefix": {"type": "string", "description": "Only scans whose series description starts with this."}`,
				schemaLimit, schemaPage),
			Call: t.listScans,
		},
		{
			Name: "search", Title: "Search the archive",
			Description: "Find scans, sessions or subjects by the values their files hold, with a condition in the condition language. Optionally count the matches or list the values of one field with how many rows have each (a facet). A condition no index serves is refused, naming the field.",
			InputSchema: schema([]string{"tenant"}, schemaTenant, schemaCond, schemaLevel,
				`"count": {"type": "boolean", "description": "Also count every row that matches."}`,
				`"facet": {"type": "string", "description": "List the values of this field among the matches, with how many rows have each. Example: \"Modality\"."}`,
				schemaLimit, schemaPage),
			Call: t.search,
		},
		{
			Name: "search_attributes", Title: "Search fields",
			Description: "List every field a search condition can name in a tenant: the DICOM attributes it indexes and the catalog fields, each with its kind, an example value and whether it is ready.",
			InputSchema: schema([]string{"tenant"}, schemaTenant),
			Call:        t.searchAttributes,
		},
		{
			Name: "scan_metadata", Title: "A scan's metadata",
			Description: "Read the DICOM header of a scan's instances as archived (de-identified), in the DICOM JSON model keyed by tag. Name the attributes you need to keep the answer short; bulk data such as pixels is never included.",
			InputSchema: schema([]string{"tenant"}, schemaTenant,
				`"subject": {"type": "string", "description": "The subject's label. Example: \"sub-01\". Give the three labels or id."}`,
				`"session": {"type": "string", "description": "The session's label. Example: \"ses-01\"."}`,
				`"scan": {"type": "string", "description": "The scan's label, as list_scans answers it. Example: \"3\"."}`,
				`"id": {"type": "string", "description": "The scan's id instead of the three labels, as list_scans answers it. Example: \"scn_4fh2k7x9q3m5w8ze\"."}`,
				`"attributes": {"type": "array", "items": {"type": "string"}, "maxItems": 100, "description": "Only these attributes, each a keyword or a tag. Example: [\"SeriesDescription\", \"SliceThickness\", \"00180050\"]. Leave it out for the whole header."}`,
				`"limit": {"type": "integer", "minimum": 1, "maximum": 20, "description": "How many instances to answer, 1 when not given."}`,
				schemaPage),
			Call: t.scanMetadata,
		},
		{
			Name: "session_completion", Title: "A session's arrivals",
			Description: "Say whether a session's study has settled (no file arrived for the receiver's quiet period) and list each arrival: its step, its counts, the scans it archived into and the files it quarantined by reason. Settled means quiet, not complete.",
			InputSchema: schema([]string{"tenant"}, schemaTenant,
				`"subject": {"type": "string", "description": "The subject's label. Give the two labels or id."}`,
				`"session": {"type": "string", "description": "The session's label."}`,
				`"id": {"type": "string", "description": "The session's id instead of the two labels, as list_sessions answers it."}`),
			Call: t.sessionCompletion,
		},
		{
			Name: "list_jobs", Title: "List jobs",
			Description: "List a tenant's jobs (sends, imports, retrieves, scrubs, backfills, ...), the newest first, with state and counts.",
			InputSchema: schema([]string{"tenant"}, schemaTenant,
				`"in_progress": {"type": "boolean", "description": "Only jobs not yet finished."}`,
				schemaLimit, schemaPage),
			Call: t.listJobs,
		},
		{
			Name: "get_job", Title: "A job",
			Description: "Read one job: its kind, state, counts, times and why it failed if it did.",
			InputSchema: schema([]string{"tenant", "id"}, schemaTenant,
				`"id": {"type": "string", "description": "The job's id, as list_jobs answers it."}`),
			Call: t.getJob,
		},
		{
			Name: "job_report", Title: "A job's report",
			Description: "Read a job's report, page by page: for a retrieve, what each study brought.",
			InputSchema: schema([]string{"tenant", "id"}, schemaTenant,
				`"id": {"type": "string", "description": "The job's id."}`,
				schemaLimit, schemaPage),
			Call: t.jobReport,
		},
		{
			Name: "export_search", Title: "Rows of a search",
			Description: "Answer the rows of a search as a table: one object per scan, session or subject, with the labels that place it, its counts and the fields asked. Answers at most limit rows (100 when not given, 1000 at most) and says whether more exist; it writes no file.",
			InputSchema: schema([]string{"tenant"}, schemaTenant, schemaCond, schemaLevel,
				`"fields": {"type": "array", "items": {"type": "string"}, "maxItems": 100, "description": "The search fields each row holds. Example: [\"Modality\", \"session.date\"]. Leave it out for every indexed field of the level and above."}`,
				`"limit": {"type": "integer", "minimum": 1, "maximum": 1000, "description": "How many rows to answer, 100 when not given."}`),
			Call: t.exportSearch,
		},
		{
			Name: "agent_guide", Title: "Agent guide",
			Description: "The NoPACs agent guide: every command of the nopacs command line with its flags, the shape of its JSON, the exit codes and what a masked key is refused. Useful to suggest a command a person can run.",
			InputSchema: schema(nil),
			Call:        t.agentGuide,
		},
	}
}
