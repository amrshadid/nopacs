// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// keyNamePages is how many pages of keys the audit list reads for their
// holders' names; a key past them is shown by its id.
const keyNamePages = 5

// auditView is which entries an audit list shows of those it reads.
type auditView int

// The views of an audit list, in the order its key steps through them.
const (
	// viewChanges shows what changed something, and every entry that was
	// refused or failed: what a person looks for in a log flooded by reads.
	// The server leaves the reads out (exclude_reads), so a page is a page of
	// changes however many reads lie between them.
	viewChanges auditView = iota
	// viewEverything shows every entry, reads included.
	viewEverything
	// viewRefusals shows the refused entries alone, which the server is asked
	// for by their outcome.
	viewRefusals
)

// name words the view for the heading.
func (v auditView) name() string {
	switch v {
	case viewEverything:
		return "everything"
	case viewRefusals:
		return "refusals only"
	}
	return "changes and refusals"
}

// next is the view the key shows after this one.
func (v auditView) next() auditView { return (v + 1) % 3 }

// auditFilter is what an audit list asks for, and what it has learned while
// reading.
type auditFilter struct {
	scope   *v1.Scope
	outcome v1.AuditOutcome
	keyID   string
	view    auditView
	// requestID keeps the entries of one request, which the server finds by
	// its id.
	requestID string
	// object keeps the entries about one patient, study or series and what
	// is under it, by labels (PATIENT[/STUDY[/SERIES]]); method keeps one
	// method's entries. The server finds both.
	object, method string

	// names are the holders of the keys, by id, read once with the first
	// page; namesRead says they were asked for, found or not.
	names     map[string]string
	namesRead bool
	// read is how many entries the list has been answered since it started.
	read int
}

// request is the page request of the filter: every view asks the server for
// exactly what it shows, the changes view without the reads, the refusals
// view the refused entries alone unless an outcome is chosen already.
func (f auditFilter) request(token string) *v1.ListAuditEntriesRequest {
	outcome := f.outcome
	if f.view == viewRefusals && outcome == v1.AuditOutcome_AUDIT_OUTCOME_UNSPECIFIED {
		outcome = v1.AuditOutcome_AUDIT_OUTCOME_REFUSED
	}
	return &v1.ListAuditEntriesRequest{Scope: f.scope, KeyId: f.keyID, Outcome: outcome, RequestId: f.requestID,
		ObjectPrefix: f.object, Method: f.method, ExcludeReads: f.view == viewChanges, PageSize: pageSize, PageToken: token}
}

// auditPageMsg is the answer of one read of the audit list: its rows, how
// many entries they are, and the keys' names when they were read with it.
type auditPageMsg struct {
	page      pageMsg
	read      int
	names     map[string]string
	namesRead bool
}

// auditTime is an entry's time for a list's cell, in the person's zone, in the
// one format every time of the program has (output.TimeLayout).
func auditTime(ts *timestamppb.Timestamp, loc *time.Location) string {
	return output.Time(ts, loc)
}

// auditRow is an entry as the cells of a row: time, outcome, who, what it did,
// then the tenant when the list shows more than one, and the object.
func auditRow(e *v1.AuditEntry, f auditFilter, names map[string]string, loc *time.Location, now time.Time) row {
	cells := []string{auditTime(e.GetTime(), loc), output.Outcome(e.GetOutcome()), whoShort(e, names), methodOf(e.GetMethod()).words}
	if f.scope.GetTenant() == "" {
		cells = append(cells, output.Dash(e.GetTenant()))
	}
	return row{cells: append(cells, e.GetObject()), ref: e}
}

// auditPage reads one page of audit entries after token, newest first, as
// the server filters them for the view. With the first read it asks for the
// keys' holders, which the caller may list wherever it may read the log.
func auditPage(c *ctx, owner, gen int, token string, f auditFilter) tea.Cmd {
	cl, loc, now := c.client, c.loc, c.now()
	return c.call(owner, func(ctx context.Context) tea.Msg {
		out := auditPageMsg{names: f.names, namesRead: f.namesRead}
		if !f.namesRead {
			out.names, out.namesRead = keyNames(ctx, cl, f.scope.GetTenant()), true
		}
		req := f.request(token)
		res, err := client.Call(ctx, cl, "audit list", func(ctx context.Context) (*v1.ListAuditEntriesResponse, error) {
			return cl.Audit.ListAuditEntries(ctx, req)
		})
		if err != nil {
			return failMsg{err}
		}
		rows := make([]row, 0, len(res.GetEntries()))
		for _, e := range res.GetEntries() {
			rows = append(rows, auditRow(e, f, out.names, loc, now))
		}
		out.read = len(rows)
		out.page = pageMsg{gen: gen, rows: rows, next: res.GetNextPageToken()}
		return out
	})
}

// keyNames reads the holders of the keys the caller may list: every key for
// the installation's log, the keys with a grant on the tenant for a tenant's.
// A failure leaves the names out; the ids are shown instead.
func keyNames(ctx context.Context, cl *client.Client, tenant string) map[string]string {
	names := map[string]string{}
	token := ""
	for range keyNamePages {
		res, err := client.Call(ctx, cl, "key list", func(ctx context.Context) (*v1.ListKeysResponse, error) {
			return cl.Access.ListKeys(ctx, &v1.ListKeysRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		if err != nil {
			return names
		}
		for _, k := range res.GetKeys() {
			names[k.GetId()] = clean(k.GetHolder())
		}
		if token = res.GetNextPageToken(); token == "" {
			break
		}
	}
	return names
}
