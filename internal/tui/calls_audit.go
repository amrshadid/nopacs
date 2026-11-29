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

// auditReadPages is how many pages of entries one read of the audit list
// follows, looking for rows its view shows, before it stops and says so. A
// log of reads only would otherwise be read to its first entry, each page a
// call the server audits in turn.
const auditReadPages = 10

// keyNamePages is how many pages of keys the audit list reads for their
// holders' names; a key past them is shown by its id.
const keyNamePages = 5

// auditView is which entries an audit list shows of those it reads.
type auditView int

// The views of an audit list, in the order its key steps through them.
const (
	// viewChanges shows what changed something, and every entry that was
	// refused or failed: what a person looks for in a log flooded by reads.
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
	// requestID keeps the entries of one request; the server has no filter
	// for it, so the list asks for the time around it and keeps the matches.
	requestID  string
	start, end *timestamppb.Timestamp

	// names are the holders of the keys, by id, read once with the first
	// page; namesRead says they were asked for, found or not.
	names     map[string]string
	namesRead bool
	// read is how many entries the list has read since it started, and
	// bounded says the last read stopped at auditReadPages with the server
	// holding more.
	read    int
	bounded bool
}

// shows says whether the list's view keeps an entry. A method the table does
// not know counts as a change, so it is never hidden from the default view.
func (f auditFilter) shows(e *v1.AuditEntry) bool {
	if f.requestID != "" && e.GetRequestId() != f.requestID {
		return false
	}
	switch f.view {
	case viewEverything:
		return true
	case viewRefusals:
		return e.GetOutcome() == v1.AuditOutcome_AUDIT_OUTCOME_REFUSED
	}
	return e.GetOutcome() != v1.AuditOutcome_AUDIT_OUTCOME_DONE || !methodOf(e.GetMethod()).read
}

// request is the page request of the filter: the refusals view asks the
// server for refused entries alone, unless an outcome is chosen already.
func (f auditFilter) request(token string) *v1.ListAuditEntriesRequest {
	outcome := f.outcome
	if f.view == viewRefusals && outcome == v1.AuditOutcome_AUDIT_OUTCOME_UNSPECIFIED {
		outcome = v1.AuditOutcome_AUDIT_OUTCOME_REFUSED
	}
	return &v1.ListAuditEntriesRequest{Scope: f.scope, KeyId: f.keyID, Outcome: outcome, StartTime: f.start, EndTime: f.end,
		PageSize: pageSize, PageToken: token}
}

// auditPageMsg is the answer of one read of the audit list: the rows its view
// keeps, how many entries were read for them, whether the read stopped at its
// bound, and the keys' names when they were read with it.
type auditPageMsg struct {
	page      pageMsg
	read      int
	bounded   bool
	names     map[string]string
	namesRead bool
}

// auditTime is an entry's time for a list's cell, in the person's zone: the
// month, day and second when it is of this year, else the date and minute. The
// detail screen shows it whole.
func auditTime(ts *timestamppb.Timestamp, loc *time.Location, now time.Time) string {
	if ts == nil {
		return "-"
	}
	t := ts.AsTime().In(loc)
	if t.Year() == now.In(loc).Year() {
		return t.Format("Jan _2 15:04:05")
	}
	return t.Format("2006-01-02 15:04")
}

// auditRow is an entry as the cells of a row: time, outcome, who, what it did,
// then the tenant when the list shows more than one, and the object.
func auditRow(e *v1.AuditEntry, f auditFilter, names map[string]string, loc *time.Location, now time.Time) row {
	cells := []string{auditTime(e.GetTime(), loc, now), output.Outcome(e.GetOutcome()), whoShort(e, names), methodOf(e.GetMethod()).words}
	if f.scope.GetTenant() == "" {
		cells = append(cells, output.Dash(e.GetTenant()))
	}
	return row{cells: append(cells, e.GetObject()), ref: e}
}

// auditPage reads audit entries after token, newest first, page after page
// until want rows of the view are found, the log ends, or auditReadPages
// pages are read. With the first read it asks for the keys' holders, which
// the caller may list wherever it may read the log.
func auditPage(c *ctx, owner, gen int, token string, f auditFilter, want int) tea.Cmd {
	cl, loc, now := c.client, c.loc, c.now()
	return c.call(owner, func(ctx context.Context) tea.Msg {
		out := auditPageMsg{names: f.names, namesRead: f.namesRead}
		if !f.namesRead {
			out.names, out.namesRead = keyNames(ctx, cl, f.scope.GetTenant()), true
		}
		var rows []row
		next := token
		for pages := 0; ; pages++ {
			if pages == auditReadPages {
				out.bounded = len(rows) < want
				break
			}
			req := f.request(next)
			res, err := client.Call(ctx, cl, "audit list", func(ctx context.Context) (*v1.ListAuditEntriesResponse, error) {
				return cl.Audit.ListAuditEntries(ctx, req)
			})
			if err != nil {
				if pages == 0 {
					return failMsg{err}
				}
				// What was read is kept; the next move asks again from where
				// the failure stopped.
				break
			}
			out.read += len(res.GetEntries())
			for _, e := range res.GetEntries() {
				if f.shows(e) {
					rows = append(rows, auditRow(e, f, out.names, loc, now))
				}
			}
			next = res.GetNextPageToken()
			if next == "" || len(rows) >= want {
				break
			}
		}
		out.page = pageMsg{gen: gen, rows: rows, next: next}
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
