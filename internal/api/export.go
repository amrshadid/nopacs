// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bufio"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/exportrows"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ExportPattern is the route of a tenant's bulk export of catalog and search
// values, as an http.ServeMux pattern: one row for each patient, study,
// series or instance a condition finds, written as CSV (RFC 4180) or JSON Lines as it is
// read, a page at a time. It is also what the audit entry and the log line
// name as the method.
const ExportPattern = "GET /tenants/{tenant}/export"

// The export's content types and its trailers. The trailers prove the end:
// a stream that stops anywhere else, as a server killed mid-answer leaves it,
// carries neither.
const (
	exportCSVType   = "text/csv; charset=utf-8; header=present"
	exportJSONLType = "application/jsonl"
	// ExportRowsTrailer is the trailer that counts the rows written.
	ExportRowsTrailer = "Nopacs-Rows"
	// ExportCompleteTrailer is the trailer that says the export reached its
	// last row: "true", sent after the last byte of the body.
	ExportCompleteTrailer = "Nopacs-Complete"
	// ExportMoreTrailer says whether rows that match were left out because
	// the request's limit was reached: "true" or "false".
	ExportMoreTrailer = "Nopacs-More"
	// ExportMaskHeader is the header of an export a masked key makes of a
	// tenant whose mask is on: what the mask changed in the rows, in one
	// line.
	ExportMaskHeader = "Nopacs-Mask-Notice"
)

// exportPage is how many rows one page of an export reads: one search page,
// the most a page may hold.
const exportPage = master.MaxPageLimit

// maxExportFields bounds the fields one export names.
const maxExportFields = 64

// The details of an export's audit entry, besides the search's own (its level
// and the fields its condition compares).
const (
	detailFormat = "format"
	// detailColumns are the fields the export was asked to write, by name.
	detailColumns = "columns"
	detailSafe    = "spreadsheet_safe"
)

// exportParams are the query parameters of an export, as the route reads
// them; a parameter named twice or not named here is refused.
var exportParams = map[string]bool{"q": true, "level": true, "format": true, "fields": true, "spreadsheet_safe": true, "limit": true, "order": true}

// maxExportLimit bounds the limit parameter; an export without one has no
// bound but the rows that match.
const maxExportLimit = 1_000_000_000

// exportRequest is a checked request to ExportPattern.
type exportRequest struct {
	node  query.Node
	level query.Level
	// order sorts the rows (query.ParseOrder of the order parameter,
	// resolved at level); empty for the order of their ids.
	order []query.OrderField
	csv   bool
	// safe says a CSV cell that starts like a formula is written with a
	// leading apostrophe.
	safe bool
	// columns are the fields written after the fixed columns of the level.
	columns []exportField
	// limit is the most rows written; zero for every row that matches.
	limit int
}

// exportField is one search field of an export's rows.
type exportField struct {
	// name is the field as a condition writes it, and the column's name.
	name string
	// number says the field holds numbers, written as such in JSON Lines.
	number bool
	// multi says the field may hold several values, written as an array in
	// JSON Lines and joined by a backslash in CSV.
	multi bool
}

// studyExportFields are the search fields held at the study level, in
// the order an export writes them.
var studyExportFields = []string{"study.date", "study.receiver", "calling_ae", "called_ae"}

// defaultExportFields returns the fields an export of a level writes when
// none is named: every indexed attribute of the level and of the levels
// above it, but the patient's label, which is the "patient" column.
func defaultExportFields(level query.Level) []string {
	switch level {
	case query.LevelPatient:
		return nil
	case query.LevelStudy:
		return append([]string(nil), studyExportFields...)
	}
	out := append([]string(nil), studyExportFields...)
	for _, a := range search.Attributes() {
		out = append(out, a.Keyword)
	}
	if level == query.LevelInstance {
		// An attribute the series' row holds too (Image Type) is then the
		// instance's own, written once; the SOP Class UID and the Instance
		// Number are columns of the level's own.
		for _, a := range search.InstanceAttributes() {
			if a.Keyword != "SOPClassUID" && a.Keyword != "InstanceNumber" && !slices.Contains(out, a.Keyword) {
				out = append(out, a.Keyword)
			}
		}
	}
	return out
}

// exportLevel returns the level a request names: the series when it names none.
func exportLevel(text string) (query.Level, error) {
	switch text {
	case "", "series":
		return query.LevelSeries, nil
	case "study":
		return query.LevelStudy, nil
	case "patient":
		return query.LevelPatient, nil
	case "instance":
		return query.LevelInstance, nil
	}
	return "", invalid("level", "is patient, study, series or instance")
}

// splitFields splits the fields parameter at the commas outside of
// parentheses, so a tag written "(0018,0050)" stays whole.
func splitFields(text string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '(':
			depth++
		case ')':
			depth = max(depth-1, 0)
		case ',':
			if depth == 0 {
				out = append(out, text[start:i])
				start = i + 1
			}
		}
	}
	return append(out, text[start:])
}

// parseExport reads and checks the parameters of a request to ExportPattern.
func parseExport(r *http.Request) (exportRequest, error) {
	var x exportRequest
	if r.Method != http.MethodGet {
		return x, fault.New(fault.Invalid, "an export is read with GET")
	}
	vals, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return x, fault.New(fault.Invalid, "the query string is not valid")
	}
	for k, v := range vals {
		if !exportParams[k] {
			return x, invalid(k, "is not a parameter of an export: q, level, order, format, fields, spreadsheet_safe, limit")
		}
		if len(v) > 1 {
			return x, invalid(k, "is given once")
		}
	}
	if x.node, err = searchCondition(&v1.SearchRequest{Query: vals.Get("q")}); err != nil {
		return x, err
	}
	if x.level, err = exportLevel(vals.Get("level")); err != nil {
		return x, err
	}
	if x.node, err = resolveCondition(x.node, x.level); err != nil {
		return x, err
	}
	order, err := exportOrder(vals.Get("order"))
	if err != nil {
		return x, err
	}
	if x.order, err = resolveOrder(order, x.level); err != nil {
		return x, err
	}
	switch vals.Get("format") {
	case "", "csv":
		x.csv = true
	case "jsonl":
	default:
		return x, invalid("format", "is csv or jsonl")
	}
	switch vals.Get("spreadsheet_safe") {
	case "", "false":
	case "true":
		if !x.csv {
			return x, invalid("spreadsheet_safe", "applies to csv, which a spreadsheet opens")
		}
		x.safe = true
	default:
		return x, invalid("spreadsheet_safe", "is true or false")
	}
	if text := vals.Get("limit"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 || n > maxExportLimit {
			return x, invalid("limit", "is a whole number from 1 to "+strconv.Itoa(maxExportLimit))
		}
		x.limit = n
	}
	names := defaultExportFields(x.level)
	if text := vals.Get("fields"); text != "" {
		if len(text) > maxSearchQuery {
			return x, invalid("fields", "is at most 4096 bytes")
		}
		names = splitFields(text)
		if len(names) > maxExportFields {
			return x, invalid("fields", "names at most "+strconv.Itoa(maxExportFields)+" fields")
		}
	}
	seen := map[string]bool{}
	for _, n := range names {
		f, err := exportFieldOf(strings.TrimSpace(n))
		if err != nil {
			return x, err
		}
		col, ok := search.Registry().ColumnNear(f, x.level)
		if !ok {
			return x, invalid("fields", query.FieldString(f)+" is not a search field")
		}
		name := query.FieldString(f)
		if seen[name] {
			continue
		}
		seen[name] = true
		x.columns = append(x.columns, exportField{name: name, number: col.Type == query.TypeNumber, multi: col.Values != ""})
	}
	return x, nil
}

// exportOrder reads an export's order parameter, written as the command
// line's --order is ("study.date desc, Modality"): Invalid, naming the
// parameter, for one that does not parse, recorded without the caller's
// text (exportOrderError).
func exportOrder(text string) ([]query.OrderField, error) {
	o, err := query.ParseOrder(text)
	if err != nil {
		return nil, exportOrderError(err)
	}
	return o, nil
}

// exportFieldOf reads one name of an export's fields parameter: a field, or
// an alias of one, which becomes the field it names, so the column is
// headed and filled as the field (StudyDate is the column study.date). An
// alias kept to one level (ModalitiesInStudy) is a condition on a study's
// series, not a value of its row: it is refused, naming the field to write.
func exportFieldOf(name string) (query.Field, error) {
	f, err := query.ParseField(name)
	if err != nil {
		return query.Field{}, fault.Wrap(fault.Invalid, err, "fields: "+err.Error())
	}
	a, ok := search.Registry().Alias(f)
	if !ok {
		return f, nil
	}
	if a.At != "" {
		return query.Field{}, invalid("fields", query.FieldString(f)+" names a study by the values of its series; write "+a.Target+" in an export of series")
	}
	return query.ParseField(a.Target)
}

// exportNames returns the names of the fields an export reads.
func (x exportRequest) exportNames() []string {
	out := make([]string, len(x.columns))
	for i, c := range x.columns {
		out[i] = c.name
	}
	return out
}

// ExportNeed is the requirement and the audit facts of a request to
// ExportPattern, read from the path values the server sets before the check:
// reader on the tenant the path names (on the installation for a malformed
// name), with the level, the format, the fields the condition compares, the
// order's fields and directions and the fields written in the details, never
// a value. It reads the query only
// for those names, so a refusal says nothing of what the tenant holds.
func ExportNeed(r *http.Request) (access.Requirement, access.Request) {
	details := map[string]string{}
	vals, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		details["query"] = "invalid"
		return onTenantNamed(r.PathValue("tenant"), master.RoleReader), access.Request{Details: details}
	}
	lv, lerr := exportLevel(vals.Get("level"))
	if lerr == nil {
		details["level"] = string(lv)
	} else {
		details["level"], lv = invalidValue, query.LevelSeries
	}
	switch f := vals.Get("format"); f {
	case "", "csv":
		details[detailFormat] = "csv"
	case "jsonl":
		details[detailFormat] = "jsonl"
	default:
		details[detailFormat] = invalidValue
	}
	details[detailSafe] = strconv.FormatBool(vals.Get("spreadsheet_safe") == "true")
	if text := vals.Get("limit"); text != "" {
		if n, err := strconv.Atoi(text); err == nil && n >= 1 && n <= maxExportLimit {
			details["limit"] = strconv.Itoa(n)
		} else {
			details["limit"] = invalidValue
		}
	}
	conditionDetails(details, vals.Get("q"), lv)
	order, oerr := exportOrder(vals.Get("order"))
	orderDetails(details, order, oerr, lv)
	if text := vals.Get("fields"); text != "" {
		details[detailColumns] = clip(text, 512)
	}
	return onTenantNamed(r.PathValue("tenant"), master.RoleReader), access.Request{Details: details}
}

// Export serves ExportPattern once the server's check has allowed the
// request: the rows a search of the level finds, written as they are read in
// pages of 1,000 (each page its own read, nothing kept whole), as CSV or JSON
// Lines. The body ends with the trailers Nopacs-Rows and Nopacs-Complete
// (and, in JSON Lines, a last line {"_end": true, "rows": N}); an answer
// that was cut carries none. A key that may not see original values is
// answered what it would be searching: no row archived as received, and
// nothing that says how many there are. Its errors before the answer starts
// are returned for the server to write, as for every route.
func (h Handlers) Export(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	return h.c.export(ctx, w, r)
}

// export is Export.
func (c *core) export(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	d, err := c.decision(ctx, ExportPattern)
	if err != nil {
		return err
	}
	_, facts := ExportNeed(r)
	details := facts.Details
	// An export only reads, so a moved or fenced tenant serves it.
	p, st, err := c.inTenant(readingOnly(ctx), d, r.PathValue("tenant"), details)
	if err != nil {
		return err
	}
	req, err := parseExport(r)
	if err != nil {
		return c.failIn(d, st, err)
	}
	// One read slot for the whole stream, as a download holds one.
	release, err := c.reads.Take(ownerOf(d))
	if err != nil {
		return c.failIn(d, st, err)
	}
	defer release()
	ctx, stop := c.watchKey(ctx, d)
	defer stop()

	q := tenant.SearchQuery{
		Level: req.level, Condition: req.node, Order: req.order, Fields: req.exportNames(), Hide: originalsFor(d) == tenant.OriginalsHidden,
		Page: master.Page{Limit: exportPage}, Now: c.now(),
	}
	m, err := c.maskFor(ctx, d, st, r.PathValue("tenant"))
	if err != nil {
		return c.failIn(d, st, err)
	}
	// An exact lookup is answered labels only, as a search answers it.
	exact := false
	if m != nil {
		// An export is a search written out: the mask checks it as one.
		// Its columns are not checked: a column the mask withholds is
		// answered empty, as the notice in ExportMaskHeader says.
		command := "nopacs search " + r.PathValue("tenant") + " '<the same condition>' --level " + string(q.Level) + " --all"
		more, ok, merr := c.maskSearch(d, m, &q, command)
		exact = ok
		details = withDetails(details, more)
		if merr != nil {
			return c.failWith(d, st, access.Facts{Details: details}, merr)
		}
	}
	received := &asReceived{p: p}
	if err := c.sortRows(ctx, st, &q); err != nil {
		return c.failIn(d, st, err)
	}
	if c.seams.exportPage > 0 {
		q.Page.Limit = c.seams.exportPage
	}
	pageLimit := q.Page.Limit
	// With a limit, a page asks for one row past what is still wanted, so
	// whether rows are left is known, not guessed from a full page.
	sized := func(rows int) {
		if req.limit > 0 {
			q.Page.Limit = min(pageLimit, req.limit-rows+1)
		}
	}
	sized(0)
	// The first page is read before the answer begins, so a condition that
	// is refused, or an attribute still being filled, is answered with its
	// error and not with a stream that stops.
	page, err := p.Search(ctx, q)
	if refusal, refused := refusedWhileOpen(ctx); refused {
		// Confirm recorded the refusal.
		return c.toAPI(d, refusal)
	}
	if err != nil {
		return c.failIn(d, st, listError(err, q.Page.Cursor))
	}
	if m != nil {
		if err := m.page(ctx, received, &page, exact); err != nil {
			return c.failIn(d, st, err)
		}
	}

	h := w.Header()
	if m != nil {
		h.Set(ExportMaskHeader, m.noticeText())
	}
	h.Set("Content-Type", exportCSVType)
	if !req.csv {
		h.Set("Content-Type", exportJSONLType)
	}
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Set("Trailer", ExportRowsTrailer+", "+ExportCompleteTrailer+", "+ExportMoreTrailer)
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	bw := bufio.NewWriterSize(w, 64<<10)
	out := newExportWriter(bw, req)
	flush := func() error {
		_ = rc.SetWriteDeadline(time.Now().Add(StallTimeout))
		if err := bw.Flush(); err != nil {
			return err
		}
		return rc.Flush()
	}
	rows := 0
	cut := func(err error) error {
		reason := "the export ended before its last row: the client went away or stalled, or the server stopped"
		if isFault(err) {
			reason = fault.Message(err)
		}
		if refusal, refused := refusedWhileOpen(ctx); refused {
			// Confirm recorded the refusal.
			err, reason = refusal, fault.Message(refusal)
		} else {
			c.record(d, st, master.OutcomeFailed, reason, access.Facts{Details: withDetails(details, map[string]string{detailResults: strconv.Itoa(rows)})})
		}
		abortAnswer(r, err, reason)
		return nil
	}
	if err := out.Begin(); err != nil {
		return cut(err)
	}
	more := false
	for {
		most := -1
		if req.limit > 0 {
			most = req.limit - rows
		}
		n, err := out.Page(page, req.level, most)
		rows += n
		if err == nil {
			err = flush()
		}
		if err != nil {
			return cut(err)
		}
		if req.limit > 0 && rows >= req.limit {
			// The page held the extra row asked for, or a cursor past it.
			more = exportrows.Rows(req.level, page) > n || page.Next != ""
			break
		}
		if page.Next == "" {
			break
		}
		if err := ctx.Err(); err != nil {
			return cut(context.Cause(ctx))
		}
		q.Page.Cursor = page.Next
		sized(rows)
		if page, err = p.Search(ctx, q); err != nil {
			return cut(listError(err, q.Page.Cursor))
		}
		if m != nil {
			if err := m.page(ctx, received, &page, exact); err != nil {
				return cut(err)
			}
		}
	}
	if err := out.End(rows, more); err != nil {
		return cut(err)
	}
	if err := flush(); err != nil {
		return cut(err)
	}
	h.Set(ExportRowsTrailer, strconv.Itoa(rows))
	h.Set(ExportCompleteTrailer, "true")
	h.Set(ExportMoreTrailer, strconv.FormatBool(more))
	c.record(d, st, master.OutcomeDone, "", access.Facts{Details: withDetails(details, map[string]string{detailResults: strconv.Itoa(rows)})})
	return nil
}
