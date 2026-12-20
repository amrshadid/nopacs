// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/mcp"
)

// mcpConditions is the condition language as a search uses it, for an
// assistant about to write one. It is the reference of the documentation's
// "Searching a tenant", cut to what a condition can say; a tenant's own
// fields come from search_attributes, so nothing here goes stale with the
// registry.
const mcpConditions = "# The condition language of a nopacs search\n\n" +
	"A condition chooses rows by the values their archived (de-identified) files hold. Examples:\n\n" +
	"```\n" +
	"Modality == \"MR\" and SliceThickness < 1.5\n" +
	"Modality in (\"CT\", \"MR\") and SeriesDescription contains \"t1\"\n" +
	"has series (Modality == \"CT\")                       (at level study)\n" +
	"study.date last 30 days                             (at level study)\n" +
	"StudyTime between 09:00:00 and 10:00:00             (at level study)\n" +
	"```\n\n" +
	"## Comparisons\n\n" +
	"A leaf compares a field with a value:\n\n" +
	"- `=` text with case and accents folded; `==` exactly; `!=` differs\n" +
	"- `in (\"A\", \"B\")` one of a list; `nocase` folds the exact comparisons: `Modality nocase in (\"mr\", \"ct\")`\n" +
	"- `<`, `<=`, `>`, `>=`, `between A and B` (both ends included) for numbers, dates and times\n" +
	"- `prefix \"abc\"`; `like \"t1*\"` (`*` any run, `?` one character); `contains \"abc\"` and `words \"a b\"` for the free-text fields\n" +
	"- `present`, `absent`\n\n" +
	"A date is `2024-01-31`, a date and time `2024-01-31T10:30:00`, a time `10:30:00`, a recent span `last 30 days`. " +
	"Text is in double quotes. `and`, `or` and `not` join leaves; parentheses group them.\n\n" +
	"## Fields\n\n" +
	"A field is a DICOM keyword (`SeriesDescription`) or tag (`(0008,103E)`) the tenant indexes, or a catalog field: " +
	"`study.date`, `study.receiver`, `calling_ae`, `called_ae` (of the study) and `patient.label`. " +
	"Call search_attributes for the fields a tenant indexes, each with its kind and an example value; a field it does not list is refused.\n\n" +
	"A catalog field may also be named by the DICOM keyword or tag of its value: `StudyInstanceUID` is `study.study_uid`, " +
	"`SeriesInstanceUID` is `series.series_uid`, `StudyDate` is `study.date`; `ModalitiesInStudy == \"MR\"` at level study means " +
	"`has series (Modality == \"MR\")`. search_attributes lists each field's aliases. A UID is compared exactly, `=` as `==`, " +
	"and a value that is not a UID (digits and dots, at most 64 bytes) is refused.\n\n" +
	"An attribute a file does not hold makes a comparison false, never an error. A field with several values " +
	"(ImageType, PatientName, ...) matches when one of them does. PatientID and PatientName are the archived, de-identified values.\n\n" +
	"## Levels\n\n" +
	"A search lists series (the default), studies or patients. A series' attributes are compared at the series level; " +
	"from another level a condition reaches across with `has LEVEL (...)` (one row of that level that belongs with this one matches) " +
	"and `every LEVEL (...)` (at least one exists and all match). They reach down and up and nest:\n\n" +
	"```\n" +
	"has series (Modality == \"MR\" and SliceThickness < 1.5)              studies with a thin MR series\n" +
	"has study (has series (Modality == \"PT\"))                         patients with a PET series\n" +
	"every study (study.date >= 2023-01-01) and Modality == \"CT\"   CT series of patients seen only since 2023\n" +
	"```\n\n" +
	"## What is refused\n\n" +
	"A search no index serves is refused, naming the field, rather than run slowly:\n\n" +
	"- an `and` is served when one of its children is; an `or` only when every child is;\n" +
	"- `not` alone is never served: add a condition that is (`Modality == \"MR\" and not SliceThickness < 1.5`);\n" +
	"- `contains`, and a `like` that starts with `*`, need three literal characters in a row;\n" +
	"- `absent` of a field with several values, and `matches`, are not served;\n" +
	"- a condition that would compile past 64 KiB of SQL or 999 values is too complex: split it.\n\n" +
	"## Counts and facets\n\n" +
	"`count` counts the matches up to the tenant's setting search.facet-rows (1,000,000 by default); past it the count is a lower bound. " +
	"`facet` lists the values of one field among the matches with how many rows have each, the most frequent first, at most 1,000, " +
	"and is refused when more rows match than search.facet-rows: narrow the condition.\n\n" +
	"A masked key never sees a series archived as received (without de-identification), nor a study that has one: " +
	"they are left out of every search, count and facet.\n"

// resources lists the resources: the two guides, and the search fields of
// each tenant the key can list (its first page; a tenant past it is still
// read by its URI).
func (t *mcpTools) resources(ctx context.Context) ([]mcp.Resource, error) {
	out := []mcp.Resource{
		{URI: mcpGuideURI, Name: "agent-guide", Title: "nopacs agent guide", MIMEType: "text/plain",
			Description: "The tools that show a series' images, then every command of the nopacs command line with its flags, the shape of its JSON and its exit codes."},
		{URI: mcpConditionsURI, Name: "condition-language", Title: "The condition language", MIMEType: "text/markdown",
			Description: "How to write the condition of a search: comparisons, fields, levels, and what is refused."},
	}
	res, err := client.Call(ctx, t.c, "list tenants", func(ctx context.Context) (*v1.ListTenantsResponse, error) {
		return t.c.Tenants.ListTenants(ctx, &v1.ListTenantsRequest{PageSize: mcpMaxRows})
	})
	if err != nil {
		// The guides are still worth listing; the tenants' fields are read
		// by their URI or the tool once the server answers again.
		t.a.line("mcp: resources/list: the tenants were not listed: " + fault.Message(err))
		return out, nil
	}
	for _, tn := range res.GetTenants() {
		out = append(out, mcp.Resource{
			URI: mcpAttributesPrefix + tn.GetName() + mcpAttributesSuffix, Name: "search-attributes-" + tn.GetName(),
			Title: "Search fields of " + tn.GetName(), MIMEType: "application/json",
			Description: "Every field a search condition can name in tenant " + tn.GetName() + ".",
		})
	}
	return out, nil
}

// read returns a resource's contents.
func (t *mcpTools) read(ctx context.Context, uri string) (mcp.Contents, error) {
	switch uri {
	case mcpGuideURI:
		text, err := guideText(t.root)
		if err != nil {
			return mcp.Contents{}, fmt.Errorf("INTERNAL: the agent guide could not be written: %w", err)
		}
		return mcp.Contents{MIMEType: "text/plain", Text: flowsGuide() + t.imageToolsGuide() + "\n" + text + "\n" + mcpHandOverGuide(t.root)}, nil
	case mcpConditionsURI:
		return mcp.Contents{MIMEType: "text/markdown", Text: mcpConditions}, nil
	}
	tenant, ok := strings.CutPrefix(uri, mcpAttributesPrefix)
	if ok {
		tenant, ok = strings.CutSuffix(tenant, mcpAttributesSuffix)
	}
	if !ok || tenant == "" || len(tenant) > 128 || strings.ContainsAny(tenant, "/?#%") {
		return mcp.Contents{}, mcp.ErrUnknownResource
	}
	text, err := t.attributesOf(ctx, tenant)
	if err != nil {
		switch {
		case strings.HasPrefix(err.Error(), "NOT_FOUND: "):
			return mcp.Contents{}, fmt.Errorf("%w: %s", mcp.ErrUnknownResource, err.Error())
		case strings.HasPrefix(err.Error(), "UNAVAILABLE: "), strings.HasPrefix(err.Error(), "INTERNAL: "):
			return mcp.Contents{}, err
		}
		// The server refused the name or the key: the client asked for
		// something it may not have, which is not a failure to answer.
		return mcp.Contents{}, fmt.Errorf("%w: %s", mcp.ErrRefused, err.Error())
	}
	return mcp.Contents{MIMEType: "application/json", Text: text}, nil
}

// imageToolsGuide is the first section of the agent resource: the tools
// that show a series' images, which no command of the command line is,
// each with what it does and what it refuses, written from the tools
// themselves so the resource and the tools list never differ.
func (t *mcpTools) imageToolsGuide() string {
	var b strings.Builder
	b.WriteString("IMAGE TOOLS\n\nThese tools of this server show a series' images and describe them; they take the series by its three labels or its id.\n\n")
	for _, tool := range t.viewTools() {
		b.WriteString(tool.Name + ": " + tool.Title + ".\n  " + tool.Description + "\n\n")
	}
	return b.String()
}
