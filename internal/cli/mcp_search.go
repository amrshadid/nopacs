// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/tag"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/mcp"
)

// mcpLevel reads the level argument of search and export_search.
func mcpLevel(args mcp.Args) (v1.SearchLevel, string, error) {
	s, err := mcpText(args, "level")
	if err != nil {
		return 0, "", err
	}
	if s == "" {
		return v1.SearchLevel_SEARCH_LEVEL_SERIES, "series", nil
	}
	lv, ok := searchLevels[s]
	if !ok {
		return 0, "", mcpInvalid(`"level" is series, study, patient or instance`)
	}
	return lv, s, nil
}

// mcpOrder reads the order argument of search and export_search as the
// command's --order reads it, so one text means the same on both; the
// server checks each field against the level and names the one it refuses.
func mcpOrder(args mcp.Args) ([]*v1.SearchOrder, error) {
	text, err := mcpText(args, "order")
	if err != nil {
		return nil, err
	}
	o, err := readOrder(text, `"order"`)
	if err != nil {
		return nil, mcpInvalid("%s", fault.Message(err))
	}
	return o, nil
}

// search answers search.
func (t *mcpTools) search(ctx context.Context, args mcp.Args) (string, error) {
	tenant, cond, err := tenantAnd(args, "condition")
	if err != nil {
		return "", err
	}
	lv, level, err := mcpLevel(args)
	if err != nil {
		return "", err
	}
	count, err := args.Bool("count")
	if err != nil {
		return "", mcpInvalid("%s", err.Error())
	}
	facet, err := mcpText(args, "facet")
	if err != nil {
		return "", err
	}
	order, err := mcpOrder(args)
	if err != nil {
		return "", err
	}
	saved, err := mcpText(args, "saved_search")
	if err != nil {
		return "", err
	}
	if saved != "" && (cond != "" || len(order) > 0 || args.Has("level")) {
		return "", mcpInvalid(`"saved_search" runs the search as it was saved: give no condition, level or order beside it`)
	}
	if saved != "" {
		// The saved search holds the level; the server refuses one beside it.
		lv = v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED
	}
	size, token, err := mcpPage(args, mcpDefaultRows, mcpMaxRows)
	if err != nil {
		return "", err
	}
	res, err := mcpCall(ctx, t, "search", func(ctx context.Context) (*v1.SearchResponse, error) {
		return t.c.Search.Search(ctx, &v1.SearchRequest{Tenant: tenant, Level: lv, Query: cond, PageSize: size, PageToken: token, Count: count, Facet: facet, Order: order, SavedSearch: saved})
	})
	if err != nil {
		return "", err
	}
	// One of the four is filled, the level's.
	rows, err := rowsOf(res.GetPatients())
	if err != nil {
		return "", err
	}
	studies, err := rowsOf(res.GetStudies())
	if err != nil {
		return "", err
	}
	seriesList, err := rowsOf(res.GetSeries())
	if err != nil {
		return "", err
	}
	instances, err := rowsOf(res.GetInstances())
	if err != nil {
		return "", err
	}
	rows = append(append(append(rows, studies...), seriesList...), instances...)
	extra := map[string]any{}
	if res.TotalCount != nil {
		extra["totalCount"] = res.GetTotalCount()
		extra["totalIsLowerBound"] = res.GetTotalIsLowerBound()
	}
	if res.GetOriginalsMayBeOmitted() {
		// Said in the answer itself, so an assistant does not report an
		// answer with no row as the tenant holding none.
		extra["originalsMayBeOmitted"] = true
		extra["note"] = omittedNote
	}
	if facet != "" {
		f, err := rowsOf(res.GetFacet())
		if err != nil {
			return "", err
		}
		extra["facet"] = f
	}
	if saved != "" {
		// The level is the saved search's, not the argument's: the rows' own
		// kind says which.
		_, level = savedRunLevel(searchRowsOf(res))
	}
	return rowsAnswer(map[string]string{"series": "series", "study": "studies", "patient": "patients", "instance": "instances"}[level], rows, res.GetNextPageToken(), extra)
}

// searchRowsOf lists the rows of a search's answer, whichever level they are.
func searchRowsOf(res *v1.SearchResponse) []proto.Message {
	var out []proto.Message
	for _, s := range res.GetPatients() {
		out = append(out, s)
	}
	for _, s := range res.GetStudies() {
		out = append(out, s)
	}
	for _, s := range res.GetSeries() {
		out = append(out, s)
	}
	for _, s := range res.GetInstances() {
		out = append(out, s)
	}
	return out
}

// searchAttributes answers search_attributes.
func (t *mcpTools) searchAttributes(ctx context.Context, args mcp.Args) (string, error) {
	tenant, _, err := tenantAnd(args, "tenant")
	if err != nil {
		return "", err
	}
	return t.attributesOf(ctx, tenant)
}

// attributesOf is a tenant's search fields as JSON, for the tool and the
// resource.
func (t *mcpTools) attributesOf(ctx context.Context, tenant string) (string, error) {
	res, err := mcpCall(ctx, t, "search attributes", func(ctx context.Context) (*v1.ListSearchAttributesResponse, error) {
		return t.c.Search.ListSearchAttributes(ctx, &v1.ListSearchAttributesRequest{Tenant: tenant})
	})
	if err != nil {
		return "", err
	}
	return messageAnswer(res)
}

// seriesMetadata answers series_metadata: each instance's row without its DICOM
// JSON text, and the data set itself as an object, cut to the attributes
// asked. An instance whose data set alone would not fit in an answer has it
// left out, with the reason.
func (t *mcpTools) seriesMetadata(ctx context.Context, args mcp.Args) (string, error) {
	tenant, _, err := tenantAnd(args, "tenant")
	if err != nil {
		return "", err
	}
	var ref [3]string
	for i, name := range []string{"patient", "study", "series"} {
		if ref[i], err = mcpLabel(args, name); err != nil {
			return "", err
		}
	}
	id, err := mcpID(args, "id", "series")
	if err != nil {
		return "", err
	}
	names, err := args.Strings("attributes", mcpMaxAttributes, 64)
	if err != nil {
		return "", mcpInvalid("%s", err.Error())
	}
	keep, err := attributeTags(names)
	if err != nil {
		return "", err
	}
	size, token, err := mcpPage(args, 1, mcpMaxInstances)
	if err != nil {
		return "", err
	}
	res, err := mcpCall(ctx, t, "series metadata", func(ctx context.Context) (*v1.GetSeriesMetadataResponse, error) {
		return t.c.Metadata.GetSeriesMetadata(ctx, &v1.GetSeriesMetadataRequest{Tenant: tenant, PatientLabel: ref[0], StudyLabel: ref[1], SeriesLabel: ref[2], Id: id, PageSize: size, PageToken: token})
	})
	if err != nil {
		return "", err
	}
	rows := make([]json.RawMessage, 0, len(res.GetInstances()))
	for _, in := range res.GetInstances() {
		row, err := instanceRow(in, keep)
		if err != nil {
			return "", err
		}
		rows = append(rows, row)
	}
	return rowsAnswer("instances", rows, res.GetNextPageToken(), nil)
}

// attributeTags turns keywords and tags into the eight hexadecimal digits the
// DICOM JSON model keys by (PS3.18 F.2.1), nil for every attribute.
func attributeTags(names []string) (map[string]bool, error) {
	if len(names) == 0 {
		return nil, nil
	}
	keep := map[string]bool{}
	for _, n := range names {
		tg := tag.GlobalDictionary().GetByKeyword(n)
		if tg == 0 {
			var err error
			if tg, err = tag.ParseTag(n); err != nil || tg == 0 {
				return nil, mcpInvalid("%q is neither a DICOM keyword nor a tag; write SeriesDescription, 0008103E or (0008,103E)", n)
			}
		}
		keep[fmt.Sprintf("%08X", uint32(tg))] = true
	}
	return keep, nil
}

// instanceRow is one instance of series_metadata.
func instanceRow(in *v1.InstanceMetadata, keep map[string]bool) (json.RawMessage, error) {
	text := in.GetDicomJson()
	in, _ = proto.Clone(in).(*v1.InstanceMetadata)
	in.DicomJson = ""
	row, err := protoRow(in)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(row, &doc); err != nil {
		return nil, errors.New("INTERNAL: an answer could not be written as JSON")
	}
	if text != "" {
		var ds map[string]json.RawMessage
		if err := json.Unmarshal([]byte(text), &ds); err != nil {
			return nil, errors.New("INTERNAL: the server's DICOM JSON could not be read")
		}
		if keep != nil {
			for k := range ds {
				if !keep[strings.ToUpper(k)] {
					delete(ds, k)
				}
			}
		}
		if b, _ := json.Marshal(ds); len(b) > mcpMaxResult/2 {
			doc["datasetOmitted"] = fmt.Sprintf("the data set is %d bytes, too long for one answer; name the attributes you need", len(b))
		} else {
			doc["dataset"] = ds
		}
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, errors.New("INTERNAL: an answer could not be written as JSON")
	}
	return b, nil
}

// listJobs answers list_jobs.
func (t *mcpTools) listJobs(ctx context.Context, args mcp.Args) (string, error) {
	tenant, _, err := tenantAnd(args, "tenant")
	if err != nil {
		return "", err
	}
	inProgress, err := args.Bool("in_progress")
	if err != nil {
		return "", mcpInvalid("%s", err.Error())
	}
	size, token, err := mcpPage(args, mcpDefaultRows, mcpMaxRows)
	if err != nil {
		return "", err
	}
	res, err := mcpCall(ctx, t, "list jobs", func(ctx context.Context) (*v1.ListJobsResponse, error) {
		return t.c.Jobs.ListJobs(ctx, &v1.ListJobsRequest{Tenant: tenant, InProgress: inProgress, PageSize: size, PageToken: token})
	})
	if err != nil {
		return "", err
	}
	rows, err := rowsOf(res.GetJobs())
	if err != nil {
		return "", err
	}
	return rowsAnswer("jobs", rows, res.GetNextPageToken(), nil)
}

// getJob answers get_job.
func (t *mcpTools) getJob(ctx context.Context, args mcp.Args) (string, error) {
	tenant, id, err := tenantAnd(args, "id")
	if err != nil {
		return "", err
	}
	res, err := mcpCall(ctx, t, "get job", func(ctx context.Context) (*v1.GetJobResponse, error) {
		return t.c.Jobs.GetJob(ctx, &v1.GetJobRequest{Tenant: tenant, Id: id})
	})
	if err != nil {
		return "", err
	}
	return messageAnswer(res)
}

// jobReport answers job_report.
func (t *mcpTools) jobReport(ctx context.Context, args mcp.Args) (string, error) {
	tenant, id, err := tenantAnd(args, "id")
	if err != nil {
		return "", err
	}
	size, token, err := mcpPage(args, mcpDefaultRows, mcpMaxRows)
	if err != nil {
		return "", err
	}
	res, err := mcpCall(ctx, t, "job report", func(ctx context.Context) (*v1.GetJobReportResponse, error) {
		return t.c.Jobs.GetJobReport(ctx, &v1.GetJobReportRequest{Tenant: tenant, Id: id, PageSize: size, PageToken: token})
	})
	if err != nil {
		return "", err
	}
	// The studies are the rows, cut to fit one answer like any page; the
	// job rides along.
	job, err := protoRow(res.GetJob())
	if err != nil {
		return "", err
	}
	studyUIDs, err := rowsOf(res.GetRetrieve().GetStudies())
	if err != nil {
		return "", err
	}
	return rowsAnswer("studies", studyUIDs, res.GetNextPageToken(), map[string]any{"job": job})
}

// mcpMaxExportLine bounds one row of an export as read: a row holds the
// indexed fields of one series, far below this.
const mcpMaxExportLine = 1 << 20

// exportSearch answers export_search: the export's JSON Lines read up to the
// limit, the stream then closed. It writes no file: what an assistant gets
// is what it reads.
func (t *mcpTools) exportSearch(ctx context.Context, args mcp.Args) (string, error) {
	tenant, cond, err := tenantAnd(args, "condition")
	if err != nil {
		return "", err
	}
	_, level, err := mcpLevel(args)
	if err != nil {
		return "", err
	}
	fields, err := args.Strings("fields", mcpMaxAttributes, 128)
	if err != nil {
		return "", mcpInvalid("%s", err.Error())
	}
	for _, f := range fields {
		if f == "" || strings.ContainsAny(f, ", ") {
			return "", mcpInvalid("a field is one name without a comma or a space, not %q", f)
		}
	}
	limit, err := args.Int("limit", mcpDefaultExport, 1, mcpMaxExport)
	if err != nil {
		return "", mcpInvalid("%s", err.Error())
	}
	order, err := mcpOrder(args)
	if err != nil {
		return "", err
	}
	// The server stops at the limit itself, so the export is read to its
	// proven end and recorded as done, never cut by this side.
	params := url.Values{"format": {"jsonl"}, "level": {level}, "limit": {strconv.Itoa(limit)}}
	if cond != "" {
		params.Set("q", cond)
	}
	if len(fields) > 0 {
		params.Set("fields", strings.Join(fields, ","))
	}
	if len(order) > 0 {
		params.Set("order", orderText(order))
	}
	res, err := t.c.OpenExport(ctx, tenant, params)
	if err != nil {
		return "", t.fail(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return "", t.fail(client.ExportFailure(res))
	}
	got, err := exportRows(res.Body, limit, mcpMaxResult-1024)
	if err != nil {
		return "", err
	}
	extra := map[string]any{"more": got.more || got.dropped > 0}
	if got.dropped > 0 {
		extra["truncated"] = fmt.Sprintf("only %d of the %d rows read fit in one answer; ask again with a smaller limit or fewer fields", len(got.rows), len(got.rows)+got.dropped)
	}
	return rowsAnswer("rows", got.rows, "", extra)
}

// exported is what exportRows read: the rows kept, how many more were read
// but left out to keep the answer within its bound, and whether the server
// said rows past its limit were left.
type exported struct {
	rows    []json.RawMessage
	dropped int
	more    bool
}

// exportRows reads an export's JSON Lines to the server's end line, keeping
// rows while they hold fewer than maxBytes in all and counting the rest. It
// reads on to the end rather than closing early, so the server records the
// export as done; the server's own limit bounds what is read. A row past
// the limit, or a stream without its end line, is an error.
func exportRows(body io.Reader, limit, maxBytes int) (exported, error) {
	var out exported
	size, read := 0, 0
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64<<10), mcpMaxExportLine)
	for sc.Scan() {
		line := sc.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var end struct {
			End  bool `json:"_end"`
			More bool `json:"more"`
		}
		if json.Unmarshal(line, &end) == nil && end.End {
			out.more = end.More
			return out, nil
		}
		if read == limit {
			return exported{}, errors.New("UNAVAILABLE: export: the server sent more rows than the limit")
		}
		read++
		if !json.Valid(line) {
			return exported{}, errors.New("UNAVAILABLE: export: the server sent a row that is not JSON")
		}
		if out.dropped > 0 || size+len(line) > maxBytes {
			out.dropped++
			continue
		}
		size += len(line)
		out.rows = append(out.rows, append(json.RawMessage(nil), line...))
	}
	if err := sc.Err(); err != nil {
		return exported{}, fmt.Errorf("UNAVAILABLE: export: the stream broke: %s", err.Error())
	}
	return exported{}, errors.New("UNAVAILABLE: export: the stream ended before the server proved it reached the last row; ask again")
}
