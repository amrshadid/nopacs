// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/mcp"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// mcpCall runs one API call for a tool, its error worded for the assistant.
func mcpCall[T any](ctx context.Context, t *mcpTools, what string, fn func(context.Context) (*T, error)) (*T, error) {
	res, err := client.Call(ctx, t.c, what, fn)
	if err != nil {
		return nil, t.fail(err)
	}
	return res, nil
}

// fail words an error for the assistant: the reason in capitals (the
// server's own case, such as HELD or NOT_ONLINE, or its code's general
// reason), the message the command line would print, how long to wait when
// waiting helps, and the request id a person can look up in the audit log.
// The message is the server's or this program's, never a stack; the server
// words every message a masked key reads without an original value.
//
// A call that got no answer at all (a refused connection, a certificate, a
// deadline) is told only that: its text names the server's address or the
// local socket's path, which the assistant has no use for and should not
// carry into a conversation. The whole text goes to standard error, where
// the person who runs the host can read it.
func (t *mcpTools) fail(err error) error {
	var ce *client.CallError
	isCall := errors.As(err, &ce)
	// The server sends its request id with every answer to a call, refusals
	// included; a stream's refusal carries none, and is told by the error
	// the server sent. Anything else never reached it.
	if !client.Answered(err) && (!isCall || ce.RequestID == "") {
		what := "the call"
		if isCall {
			what = ce.What
		}
		t.a.line("mcp: " + what + ": " + fault.Message(err))
		return errors.New("UNAVAILABLE: " + what + ": the archive did not answer; try again")
	}
	return mcpRefusal(err)
}

// mcpRefusal words an answer the server sent, as fail describes.
func mcpRefusal(err error) error {
	var ce *client.CallError
	isCall := errors.As(err, &ce)
	code := codes.Code(fault.KindOf(err))
	reason := ""
	var retry float64
	if d, ok := client.DetailOf(err); ok {
		code, reason = d.Code, d.Reason
		retry = math.Ceil(d.Retry.Seconds())
	}
	if reason == "" {
		reason = codes.General(code)
	}
	msg := strings.TrimPrefix(fault.Message(err), reason+": ")
	if isCall {
		msg = ce.What + ": " + strings.TrimPrefix(fault.Message(ce.Unwrap()), reason+": ")
		if ce.RequestID != "" {
			msg += " (request id " + ce.RequestID + ")"
		}
	}
	if retry > 0 {
		msg += fmt.Sprintf("; try again in %.0f seconds", retry)
	}
	return errors.New(reason + ": " + msg)
}

// mcpInvalid is an argument the tool refuses before calling the server.
func mcpInvalid(format string, args ...any) error {
	return errors.New("INVALID_ARGUMENT: " + fmt.Sprintf(format, args...))
}

// mcpLabel reads a label argument and checks it as the catalog does, so a
// path-like or overlong value never reaches the server.
func mcpLabel(args mcp.Args, name string) (string, error) {
	s, err := args.String(name, mcpMaxText)
	if err != nil {
		return "", mcpInvalid("%s", err.Error())
	}
	if s == "" {
		return "", nil
	}
	if err := label.Check(s); err != nil {
		return "", mcpInvalid("%q is not a label: %s", name, err.Error())
	}
	return s, nil
}

// mcpID reads an argument that names a row by its stable id (as every row
// a tool answers carries it: id, patient_id, study_id), of one of levels;
// "" when it is not given.
func mcpID(args mcp.Args, name string, levels ...string) (string, error) {
	s, err := args.String(name, mcpMaxText)
	if err != nil {
		return "", mcpInvalid("%s", err.Error())
	}
	if s == "" {
		return "", nil
	}
	if level, ok := tenant.CatalogIDLevel(s); !ok || !slices.Contains(levels, level) {
		return "", mcpInvalid("%q is not a %s's id: an id is %s_ and 16 of a-z and 2-7, as the rows answer it", name, levels[0],
			map[string]string{"patient": "pat", "study": "stu", "series": "ser"}[levels[0]])
	}
	return s, nil
}

// mcpText reads a text argument, refusing a wrong type or one too long.
func mcpText(args mcp.Args, name string) (string, error) {
	s, err := args.String(name, mcpMaxText)
	if err != nil {
		return "", mcpInvalid("%s", err.Error())
	}
	return s, nil
}

// mcpPage reads the limit and the page token every list takes.
func mcpPage(args mcp.Args, def, maxRows int) (int32, string, error) {
	n, err := args.Int("limit", def, 1, maxRows)
	if err != nil {
		return 0, "", mcpInvalid("%s", err.Error())
	}
	token, err := mcpText(args, "page_token")
	if err != nil {
		return 0, "", err
	}
	return int32(n), token, nil // #nosec G115 -- n is at most maxRows, far below 2^31
}

// protoRow is a message as the contract's JSON, compact, with empty fields
// left out so a row holds only what it says.
func protoRow(m proto.Message) (json.RawMessage, error) {
	raw, err := protojson.Marshal(m)
	if err != nil {
		return nil, errors.New("INTERNAL: an answer could not be written as JSON")
	}
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return nil, errors.New("INTERNAL: an answer could not be written as JSON")
	}
	return b.Bytes(), nil
}

// rowsAnswer writes a page of rows under field, with the token of the next
// page when there is one and the extra members given. When the text would be
// longer than one answer may be, rows are left out from the end, the token is
// dropped (a token resumes after the whole page, so it would skip what was
// left out), and "truncated" says to ask again for fewer.
func rowsAnswer(field string, rows []json.RawMessage, next string, extra map[string]any) (string, error) {
	doc := map[string]any{}
	for k, v := range extra {
		doc[k] = v
	}
	if next != "" {
		doc["nextPageToken"] = next
	}
	kept := rows
	for {
		doc[field] = kept
		if kept == nil {
			doc[field] = []json.RawMessage{}
		}
		b, err := json.Marshal(doc)
		if err != nil {
			return "", errors.New("INTERNAL: an answer could not be written as JSON")
		}
		if len(b) <= mcpMaxResult-1024 || len(kept) == 0 {
			return string(b), nil
		}
		kept = kept[:len(kept)*3/4]
		delete(doc, "nextPageToken")
		doc["truncated"] = fmt.Sprintf("only %d of the page's %d rows fit in one answer; ask again with a smaller limit", len(kept), len(rows))
	}
}

// rowsOf turns messages into rows.
func rowsOf[T proto.Message](items []T) ([]json.RawMessage, error) {
	out := make([]json.RawMessage, 0, len(items))
	for _, it := range items {
		r, err := protoRow(it)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// messageAnswer writes one message as the answer.
func messageAnswer(m proto.Message) (string, error) {
	r, err := protoRow(m)
	if err != nil {
		return "", err
	}
	return string(r), nil
}

// listTenants answers list_tenants.
func (t *mcpTools) listTenants(ctx context.Context, args mcp.Args) (string, error) {
	size, token, err := mcpPage(args, mcpDefaultRows, mcpMaxRows)
	if err != nil {
		return "", err
	}
	res, err := mcpCall(ctx, t, "list tenants", func(ctx context.Context) (*v1.ListTenantsResponse, error) {
		return t.c.Tenants.ListTenants(ctx, &v1.ListTenantsRequest{PageSize: size, PageToken: token})
	})
	if err != nil {
		return "", err
	}
	rows, err := rowsOf(res.GetTenants())
	if err != nil {
		return "", err
	}
	return rowsAnswer("tenants", rows, res.GetNextPageToken(), nil)
}

// listPatients answers list_patients.
func (t *mcpTools) listPatients(ctx context.Context, args mcp.Args) (string, error) {
	tenant, prefix, err := tenantAnd(args, "label_prefix")
	if err != nil {
		return "", err
	}
	size, token, err := mcpPage(args, mcpDefaultRows, mcpMaxRows)
	if err != nil {
		return "", err
	}
	order := v1.CatalogOrder_CATALOG_ORDER_NEWEST
	if prefix != "" {
		order = v1.CatalogOrder_CATALOG_ORDER_LABEL
	}
	res, err := mcpCall(ctx, t, "list patients", func(ctx context.Context) (*v1.ListPatientsResponse, error) {
		return t.c.Catalog.ListPatients(ctx, &v1.ListPatientsRequest{Tenant: tenant, LabelPrefix: prefix, Order: order, PageSize: size, PageToken: token})
	})
	if err != nil {
		return "", err
	}
	rows, err := rowsOf(res.GetPatients())
	if err != nil {
		return "", err
	}
	return rowsAnswer("patients", rows, res.GetNextPageToken(), nil)
}

// tenantAnd reads the tenant and one more text argument.
func tenantAnd(args mcp.Args, other string) (string, string, error) {
	tenant, err := mcpText(args, "tenant")
	if err != nil {
		return "", "", err
	}
	if tenant == "" {
		return "", "", mcpInvalid(`"tenant" must name a tenant`)
	}
	o, err := mcpText(args, other)
	return tenant, o, err
}

// listStudies answers list_studies.
func (t *mcpTools) listStudies(ctx context.Context, args mcp.Args) (string, error) {
	tenant, prefix, err := tenantAnd(args, "label_prefix")
	if err != nil {
		return "", err
	}
	patient, err := mcpLabel(args, "patient")
	if err != nil {
		return "", err
	}
	patientID, err := mcpID(args, "patient_id", "patient")
	if err != nil {
		return "", err
	}
	var modality, from, to string
	for name, dst := range map[string]*string{"modality": &modality, "date_from": &from, "date_to": &to} {
		if *dst, err = mcpText(args, name); err != nil {
			return "", err
		}
	}
	size, token, err := mcpPage(args, mcpDefaultRows, mcpMaxRows)
	if err != nil {
		return "", err
	}
	order := v1.CatalogOrder_CATALOG_ORDER_NEWEST
	switch {
	case prefix != "":
		order = v1.CatalogOrder_CATALOG_ORDER_LABEL
	case from != "" || to != "":
		order = v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE
	}
	res, err := mcpCall(ctx, t, "list studies", func(ctx context.Context) (*v1.ListStudiesResponse, error) {
		return t.c.Catalog.ListStudies(ctx, &v1.ListStudiesRequest{Tenant: tenant, PatientLabel: patient, PatientId: patientID, LabelPrefix: prefix,
			StudyDateStart: from, StudyDateEnd: to, Modality: modality, Order: order, PageSize: size, PageToken: token})
	})
	if err != nil {
		return "", err
	}
	rows, err := rowsOf(res.GetStudies())
	if err != nil {
		return "", err
	}
	return rowsAnswer("studies", rows, res.GetNextPageToken(), nil)
}

// listSeries answers list_series.
func (t *mcpTools) listSeries(ctx context.Context, args mcp.Args) (string, error) {
	tenant, modality, err := tenantAnd(args, "modality")
	if err != nil {
		return "", err
	}
	patient, err := mcpLabel(args, "patient")
	if err != nil {
		return "", err
	}
	study, err := mcpLabel(args, "study")
	if err != nil {
		return "", err
	}
	if study != "" && patient == "" {
		return "", mcpInvalid(`"study" needs "patient": a study's label is unique only within its patient`)
	}
	patientID, err := mcpID(args, "patient_id", "patient")
	if err != nil {
		return "", err
	}
	studyID, err := mcpID(args, "study_id", "study")
	if err != nil {
		return "", err
	}
	description, err := mcpText(args, "description_prefix")
	if err != nil {
		return "", err
	}
	unrecorded, err := args.Bool("without_defacing_record")
	if err != nil {
		return "", mcpInvalid("%s", err.Error())
	}
	size, token, err := mcpPage(args, mcpDefaultRows, mcpMaxRows)
	if err != nil {
		return "", err
	}
	res, err := mcpCall(ctx, t, "list series", func(ctx context.Context) (*v1.ListSeriesResponse, error) {
		return t.c.Catalog.ListSeries(ctx, &v1.ListSeriesRequest{Tenant: tenant, PatientLabel: patient, StudyLabel: study, PatientId: patientID, StudyId: studyID,
			Modality: modality, SeriesDescriptionPrefix: description, WithoutDefacingRecord: unrecorded, PageSize: size, PageToken: token})
	})
	if err != nil {
		return "", err
	}
	rows, err := rowsOf(res.GetSeries())
	if err != nil {
		return "", err
	}
	return rowsAnswer("series", rows, res.GetNextPageToken(), nil)
}

// studyCompletion answers study_completion.
func (t *mcpTools) studyCompletion(ctx context.Context, args mcp.Args) (string, error) {
	tenant, _, err := tenantAnd(args, "tenant")
	if err != nil {
		return "", err
	}
	patient, err := mcpLabel(args, "patient")
	if err != nil {
		return "", err
	}
	study, err := mcpLabel(args, "study")
	if err != nil {
		return "", err
	}
	id, err := mcpID(args, "id", "study")
	if err != nil {
		return "", err
	}
	res, err := mcpCall(ctx, t, "study ingest", func(ctx context.Context) (*v1.GetStudyIngestResponse, error) {
		return t.c.Receptions.GetStudyIngest(ctx, &v1.GetStudyIngestRequest{Tenant: tenant, PatientLabel: patient, StudyLabel: study, Id: id})
	})
	if err != nil {
		return "", err
	}
	rows, err := rowsOf(res.GetArrivals())
	if err != nil {
		return "", err
	}
	return rowsAnswer("arrivals", rows, "", map[string]any{"settled": res.GetSettled(), "arrivalsTruncated": res.GetArrivalsTruncated()})
}

// agentGuide answers agent_guide: the text that tells a program how to use the
// command line, then each command no tool of this server runs, with its reason,
// for the person to run.
func (t *mcpTools) agentGuide(context.Context, mcp.Args) (string, error) {
	text, err := guideText(t.root)
	if err != nil {
		return "", err
	}
	return text + "\n" + mcpHandOverGuide(t.root), nil
}

// mcpHandOverGuide lists every command no tool runs, with the command line for
// the person to run themselves and the reason, so an assistant that meets a
// refusal or a request outside its tools has the answer to give.
func mcpHandOverGuide(root *cobra.Command) string {
	paths := make([]string, 0, len(mcpCommands))
	for path, c := range mcpCommands {
		if c.tool == "" {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	var b strings.Builder
	b.WriteString("COMMANDS NO TOOL OF THIS SERVER RUNS\n\nGive the person the command line and the reason; they run it themselves with their own key.\n")
	for _, path := range paths {
		cmd := commandAt(root, path)
		if cmd == nil {
			continue
		}
		c := mcpCommands[path]
		fmt.Fprintf(&b, "- nopacs %s: %s", mcpUsage(cmd), c.why)
		if c.note != "" {
			b.WriteString(": " + c.note)
		}
		b.WriteString("\n")
	}
	return b.String()
}
