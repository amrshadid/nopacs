// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"slices"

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
	schemaOrder  = `"order": {"type": "string", "description": "Sort the rows by up to three fields, each FIELD [asc|desc], comma separated, written as a condition names a field. Only fields marked sortable at the level asked sort; call search_attributes and read each field's sortable and level (a series attribute sorts series; study.date sorts studies; patient.label sorts patients). Rows without a value come last. A field that cannot sort, or more than three, is refused, naming the field. Leave it out for the order the rows were archived. Example: \"study.date desc, calling_ae\"."}`
	schemaLevel  = `"level": {"type": "string", "enum": ["series", "study", "patient", "instance"], "description": "What each row is: series (the default), study, patient or instance (one file; build its rows first, search_attributes says whether they are ready)."}`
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

// list is every tool, in the order an assistant meets them: the tools that
// read the archive, the one that shows images, the tools of this computer's
// own files, the disc and download tools, then the tools that change things
// by running the command line's commands. The order is fixed, so two lists
// are byte for byte the same.
func (t *mcpTools) list() []mcp.Tool {
	t.meta = readMeta(t.root)
	all := slices.Concat(t.readTools(), t.readCommandTools(), t.topicTools(), t.viewTools(), t.localTools(),
		t.discTools(), t.uploadFilesTools(), t.downloadTools(), t.sendTools(), t.changeTools())
	return withOutputs(explained(all))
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
			Name: "list_patients", Title: "List patients",
			Description: "List a tenant's patients (the people imaged, by their de-identified label), with how many studies, instances and bytes each holds.",
			InputSchema: schema([]string{"tenant"}, schemaTenant,
				`"label_prefix": {"type": "string", "description": "Only patients whose label starts with this. Example: \"pat-0\"."}`,
				schemaLimit, schemaPage),
			Call: t.listPatients,
		},
		{
			Name: "list_studies", Title: "List studies",
			Description: "List a tenant's studies, of one patient or of all, with their date, series and size, newest first. label_prefix lists by label, the dates by study date; give label_prefix, the dates or modality, not two of them.",
			InputSchema: schema([]string{"tenant"}, schemaTenant,
				`"patient": {"type": "string", "description": "Only this patient's studies, by its label. Example: \"pat-01\"."}`,
				`"patient_id": {"type": "string", "description": "Only this patient's studies, by its id instead of its label (the id every row answers, kept through relabels and merges). Example: \"pat_7k2qx4m9a3hd5w6e\"."}`,
				`"label_prefix": {"type": "string", "description": "Only studies whose label starts with this."}`,
				`"modality": {"type": "string", "description": "Only studies with a series of this modality. Example: \"MR\"."}`,
				`"date_from": {"type": "string", "description": "Only studies whose study date is on or after this day, YYYYMMDD. Example: \"20240101\"."}`,
				`"date_to": {"type": "string", "description": "Only studies whose study date is on or before this day, YYYYMMDD."}`,
				schemaLimit, schemaPage),
			Call: t.listStudies,
		},
		{
			Name: "list_series", Title: "List series",
			Description: "List a tenant's series, of one study, one patient or all, with modality, series number and description, instances and size, newest first.",
			InputSchema: schema([]string{"tenant"}, schemaTenant,
				`"patient": {"type": "string", "description": "Only this patient's series, by its label."}`,
				`"study": {"type": "string", "description": "Only this study's series, by its label; needs patient."}`,
				`"patient_id": {"type": "string", "description": "Only this patient's series, by its id instead of labels."}`,
				`"study_id": {"type": "string", "description": "Only this study's series, by its id instead of labels."}`,
				`"modality": {"type": "string", "description": "Only series of this modality. Example: \"CT\"."}`,
				`"description_prefix": {"type": "string", "description": "Only series whose series description starts with this."}`,
				`"without_defacing_record": {"type": "boolean", "description": "Only CT and MR series no record says were judged for removing the face: archived where defacing was off, left alone unsaid by an earlier version, or holding objects other than CT and MR images, such as secondary captures. The server reads part of the list at a time, so an answer may hold few series or none and still give a nextPageToken: go on until there is none."}`,
				schemaLimit, schemaPage),
			Call: t.listSeries,
		},
		{
			Name: "search", Title: "Search the archive",
			Description: "Find series, studies, patients or instances by the values their files hold, with a condition in the condition language. Optionally count the matches or list the values of one field with how many rows have each (a facet). A condition no index serves is refused, naming the field.",
			InputSchema: schema([]string{"tenant"}, schemaTenant, schemaCond, schemaLevel, schemaOrder,
				`"saved_search": {"type": "string", "description": "Run the saved search of this name (saved_searches lists them) in place of condition, level and order, which are then refused. It runs under this key, with its grants and mask. Example: \"thin-mr\"."}`,
				`"count": {"type": "boolean", "description": "Also count every row that matches."}`,
				`"facet": {"type": "string", "description": "List the values of this field among the matches, with how many rows have each. Example: \"Modality\"."}`,
				schemaLimit, schemaPage),
			Call: t.search,
		},
		{
			Name: "search_attributes", Title: "Search fields",
			Description: "List every field a search condition can name in a tenant: the DICOM attributes it indexes (and, as instanceAttributes, those of an instance row, for level instance, with whether the instance rows are ready) and the catalog fields, each with its kind, an example value, whether it is ready, whether it can sort a search (sortable, for the order argument of search and export_search), and the other names (DICOM keywords and tags, such as StudyInstanceUID for study.study_uid) a condition may give it. seriesOwing, when present, is how many series a search may miss for now: a storage did not answer as their values were read, and the server reads them again by itself (countsWithheld says the number is left out of this answer).",
			InputSchema: schema([]string{"tenant"}, schemaTenant),
			Call:        t.searchAttributes,
		},
		{
			Name: "series_metadata", Title: "A series' metadata",
			Description: "Read the DICOM header of a series' instances as archived (de-identified), in the DICOM JSON model keyed by tag. Name the attributes you need to keep the answer short; bulk data such as pixels is never included.",
			InputSchema: schema([]string{"tenant"}, schemaTenant,
				`"patient": {"type": "string", "description": "The patient's label. Example: \"pat-01\". Give the three labels or id."}`,
				`"study": {"type": "string", "description": "The study's label. Example: \"stu-01\"."}`,
				`"series": {"type": "string", "description": "The series' label, as list_series answers it. Example: \"3\"."}`,
				`"id": {"type": "string", "description": "The series' id instead of the three labels, as list_series answers it. Example: \"ser_4fh2k7x9q3m5w8ze\"."}`,
				`"attributes": {"type": "array", "items": {"type": "string"}, "maxItems": 100, "description": "Only these attributes, each a keyword or a tag. Example: [\"SeriesDescription\", \"SliceThickness\", \"00180050\"]. Leave it out for the whole header."}`,
				`"limit": {"type": "integer", "minimum": 1, "maximum": 20, "description": "How many instances to answer, 1 when not given."}`,
				schemaPage),
			Call: t.seriesMetadata,
		},
		{
			Name: "study_completion", Title: "A study's arrivals",
			Description: "Say whether a study's Study Instance UID has settled (every arrival has ended: no file came for the receiver's quiet period, then each file was archived, quarantined or ignored as a duplicate) and list each arrival: its step, its counts, the series it archived into and the files it quarantined by reason. Settled means quiet, not complete: a file of the study after that starts a new arrival, and the study reads not settled until that arrival ends.",
			InputSchema: schema([]string{"tenant"}, schemaTenant,
				`"patient": {"type": "string", "description": "The patient's label. Give the two labels or id."}`,
				`"study": {"type": "string", "description": "The study's label."}`,
				`"id": {"type": "string", "description": "The study's id instead of the two labels, as list_studies answers it."}`),
			Call: t.studyCompletion,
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
			Description: "Answer the rows of a search as a table: one object per series, study, patient or instance, with the labels that place it, its counts and the fields asked. Answers at most limit rows (100 when not given, 1000 at most) and says whether more exist; it writes no file.",
			InputSchema: schema([]string{"tenant"}, schemaTenant, schemaCond, schemaLevel, schemaOrder,
				`"fields": {"type": "array", "items": {"type": "string"}, "maxItems": 100, "description": "The search fields each row holds. Example: [\"Modality\", \"study.date\"]. Leave it out for every indexed field of the level and above."}`,
				`"limit": {"type": "integer", "minimum": 1, "maximum": 1000, "description": "How many rows to answer, 100 when not given."}`),
			Call: t.exportSearch,
		},
		{
			Name: "agent_guide", Title: "Agent guide",
			Description: "The nopacs agent guide: every command of the nopacs command line with its flags, the shape of its JSON, the exit codes and what a masked key is refused. Useful to suggest a command a person can run.",
			InputSchema: schema(nil),
			Static:      true,
			Call:        t.agentGuide,
		},
	}
}
