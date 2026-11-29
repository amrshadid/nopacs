package tui

import (
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// requestWindow is how far before and after an entry the list of its
// request's entries looks: the entries of one request are written while it
// runs, and the server has no filter by request id.
const requestWindow = 5 * time.Minute

// scopeDetail is the detail key the server writes the scope of a request
// under; the screen shows it with the tenant and object rather than among the
// other details.
const scopeDetail = "scope"

// auditWho words who made a request in a sentence: the key's holder and id,
// the local operator, or the server itself.
func auditWho(e *v1.AuditEntry, names map[string]string) string {
	switch {
	case e.GetKeyId() != "":
		if n := strings.TrimSpace(names[e.GetKeyId()]); n != "" {
			return n + " (key " + e.GetKeyId() + ")"
		}
		return "key " + e.GetKeyId()
	case e.GetLocalUserId() == serverUser:
		return "the server, on its own"
	case e.GetLocalUserId() != "":
		return "local operator, user " + e.GetLocalUserId()
	}
	return "no caller recorded"
}

// newAuditDetail makes the screen of one entry, drawn as panels: what
// happened, who asked, where, the outcome with its reason whole, and every
// detail. names are the keys' holders the list read; scope is the log the
// entry was read from, which the keys that list related entries keep.
func newAuditDetail(c *ctx, e *v1.AuditEntry, scope *v1.Scope, names map[string]string) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Audit entry " + clean(e.GetId()), ref: e}
	d.crumbText = "entry"
	d.topic = topicAudit
	// The command lists the entries around this one, as r does; the line is
	// left without the list's note, which a terminal of 80 columns cannot hold.
	d.cmd = strings.TrimSuffix(auditCommand(auditFilter{scope: scope, keyID: e.GetKeyId(), view: viewEverything}.around(e)), auditCommandNote)
	d.body = func(c *ctx, ref any) []string {
		e, _ := ref.(*v1.AuditEntry)
		return panelGrid(c, auditPanels(c, e, names), c.w)
	}
	var acts []action
	if id := e.GetKeyId(); id != "" {
		acts = append(acts, action{key: "o", help: "open the key", installation: true, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newKeyDetail(c, &v1.Key{Id: id}, true)
			return push(s, cmd)
		}})
	}
	if t := e.GetTenant(); t != "" {
		acts = append(acts, action{key: "t", help: "open the tenant", need: v1.Role_ROLE_READER, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newTenantDetail(c, &v1.Tenant{Name: t}, true)
			return push(s, cmd)
		}})
	}
	if e.GetRequestId() != "" && e.GetTime() != nil {
		acts = append(acts, action{key: "r", help: "this request's entries", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			f := auditFilter{scope: scope, keyID: e.GetKeyId(), requestID: e.GetRequestId(), view: viewEverything}.around(e)
			s, cmd := newAuditListOf(c, f)
			return push(s, cmd)
		}})
	}
	if id := e.GetKeyId(); id != "" {
		acts = append(acts, action{key: "e", help: "this key's entries", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			s, cmd := newAuditListOf(c, auditFilter{scope: scope, keyID: id, view: viewEverything})
			return push(s, cmd)
		}})
	}
	d.actions = allowed(c, e.GetTenant(), acts)
	return d, nil
}

// around narrows a filter to the time around an entry, requestWindow on each
// side, so the request's other entries are found without reading the log.
func (f auditFilter) around(e *v1.AuditEntry) auditFilter {
	if e.GetTime() == nil {
		return f
	}
	at := e.GetTime().AsTime()
	f.start, f.end = timestamppb.New(at.Add(-requestWindow)), timestamppb.New(at.Add(requestWindow))
	return f
}

// auditPanels are the panels of an entry, each left out when it would be
// empty: what happened, who, where, the outcome, and the details.
func auditPanels(c *ctx, e *v1.AuditEntry, names map[string]string) []panelSpec {
	m := methodOf(e.GetMethod())
	rows := func(title string, ps []pair) panelSpec {
		return panelSpec{title: title, lines: func(inner int) []string { return labeledLines(c, ps, inner, false) }}
	}
	what := present([]pair{
		{"Did", m.words},
		{"Kind", auditKind(e)},
		{"Method", output.Method(e.GetMethod())},
		{"Time", output.Time(e.GetTime(), c.loc)},
		{"Request", e.GetRequestId()},
	})
	if m.words == output.Method(e.GetMethod()) {
		// The table does not know the method: its raw name is said once.
		what = present([]pair{{"Method", m.words}, {"Kind", auditKind(e)}, {"Time", output.Time(e.GetTime(), c.loc)}, {"Request", e.GetRequestId()}})
	}
	who := whoPairs(e, names)
	where := present([]pair{
		{"Scope", e.GetDetails()[scopeDetail]},
		{"Tenant", e.GetTenant()},
		{"Object", e.GetObject()},
	})
	outcome := present([]pair{
		{"Outcome", output.Outcome(e.GetOutcome())},
		{"Means", outcomeMeaning(e.GetOutcome())},
		{"Reason", e.GetReason()},
	})
	// What happened stands beside its outcome, and who beside where: panels
	// of like height side by side, so the entry fits a short terminal whole.
	panels := []panelSpec{rows("What happened", what), rows("Outcome", outcome), rows("Who", who)}
	if len(where) > 0 {
		panels = append(panels, rows("Where", where))
	}
	if details := detailPairs(e); len(details) > 0 {
		panels = append(panels, rows("Details", details))
	}
	return panels
}

// whoPairs are the rows of the Who panel: the key's holder and id, or the
// local user, and the address the request came from.
func whoPairs(e *v1.AuditEntry, names map[string]string) []pair {
	var ps []pair
	switch {
	case e.GetKeyId() != "":
		ps = append(ps, pair{"Holder", strings.TrimSpace(names[e.GetKeyId()])}, pair{"Key", e.GetKeyId()})
	case e.GetLocalUserId() == serverUser:
		ps = append(ps, pair{"Caller", "the server, a step it took on its own"})
	case e.GetLocalUserId() != "":
		ps = append(ps, pair{"Caller", "local operator on the server's machine"}, pair{"User", e.GetLocalUserId()})
	default:
		ps = append(ps, pair{"Caller", "not recorded: the request carried no key"})
	}
	ps = append(ps, pair{"From", e.GetClientAddress()})
	return present(ps)
}

// detailPairs are an entry's details, one row each, sorted by name, the scope
// left out: the Where panel shows it.
func detailPairs(e *v1.AuditEntry) []pair {
	names := make([]string, 0, len(e.GetDetails()))
	for k := range e.GetDetails() {
		if k != scopeDetail {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	ps := make([]pair, 0, len(names))
	for _, k := range names {
		ps = append(ps, pair{k, e.GetDetails()[k]})
	}
	return present(ps)
}

// present leaves out the pairs whose value is empty: an entry says what it
// holds, never a row of dashes.
func present(ps []pair) []pair {
	out := ps[:0:0]
	for _, p := range ps {
		if strings.TrimSpace(p.value) != "" {
			out = append(out, p)
		}
	}
	return out
}
