package tui

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/uid"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file is the archive browser: a tenant's subjects, then a subject's
// sessions, a session's scans and a scan's instances. Each level is a list
// with the columns a person needs; enter goes one level down, esc one up; the
// lines under the table say what the selected row holds, where it came from
// and what its state is; and the line above the keys says the command that
// lists the same rows.

// paneLines is how many lines under a level's table say what the selected row
// holds, when the terminal is tall enough.
const paneLines = 7

// paneOf cuts each line of a pane to the width of the screen and leaves the
// lines faint, because they are about the row and not rows themselves.
func paneOf(c *ctx, lines ...string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = c.st.faint(trunc(clean(l), c.w))
	}
	return out
}

// quoted words a value for a sentence, or the withheld word as it is.
func quoted(withheld bool, s string) string {
	if withheld || s == "" {
		return output.Value(withheld, s)
	}
	return "\"" + s + "\""
}

// subjectOrders and sessionOrders are the orders the s key steps through on a
// list of subjects and of sessions, the ones the server answers for each.
var (
	subjectOrders = []v1.CatalogOrder{v1.CatalogOrder_CATALOG_ORDER_NEWEST, v1.CatalogOrder_CATALOG_ORDER_LABEL}
	sessionOrders = []v1.CatalogOrder{v1.CatalogOrder_CATALOG_ORDER_NEWEST, v1.CatalogOrder_CATALOG_ORDER_LABEL, v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE}
)

// sortMsg tells a catalog list to take the next order.
type sortMsg struct{}

// orderOf is the order a list asks the server for.
func orderOf(l listScreen) v1.CatalogOrder {
	o, _ := l.params.(v1.CatalogOrder)
	return o
}

// orderFlag is the --order flag of the command that lists the same rows.
func orderFlag(l listScreen) string {
	switch orderOf(l) {
	case v1.CatalogOrder_CATALOG_ORDER_LABEL:
		return " --order label"
	case v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE:
		return " --order study-date"
	}
	return ""
}

// orderWord names an order for the person.
func orderWord(o v1.CatalogOrder) string {
	switch o {
	case v1.CatalogOrder_CATALOG_ORDER_LABEL:
		return "by name"
	case v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE:
		return "by study date, latest first"
	}
	return "newest first"
}

// sortAction is the s key of the catalog lists: the next order, asked of the
// server again from the first row.
func sortAction() action {
	return action{key: "s", help: "sort", do: func(_ *ctx, self screen, _ any) tea.Cmd {
		id := self.sid()
		return func() tea.Msg { return deliverMsg{to: id, msg: sortMsg{}} }
	}}
}

// sortOnMsg makes the handler that takes the next of the orders when a list is
// told to, and says which in a note.
func sortOnMsg(orders []v1.CatalogOrder) func(*ctx, listScreen, tea.Msg) (listScreen, tea.Cmd, bool) {
	return func(c *ctx, l listScreen, msg tea.Msg) (listScreen, tea.Cmd, bool) {
		if _, ok := msg.(sortMsg); !ok {
			return l, nil, false
		}
		next := orders[0]
		for i, o := range orders {
			if o == orderOf(l) {
				next = orders[(i+1)%len(orders)]
			}
		}
		l.params = next
		nl, cmd := l.start(c)
		return nl, tea.Batch(cmd, say("sorted "+orderWord(next))), true
	}
}

// newSubjectList makes the list of a tenant's subjects; a subject opens on its
// sessions.
func newSubjectList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicCatalog, "Subjects of "+clean(tenant), []column{{"SUBJECT", 8, 40}, {"SESSIONS", 8, 8}, {"INSTANCES", 9, 10}, {"SIZE", 8, 10}, {"FIRST ARCHIVED", 14, 19}, {"LAST ARCHIVED", 13, 19}},
		"no subject yet: nothing has been archived. Send a study to one of this tenant's receivers (esc, then r, lists them with their ports)")
	l.crumbText = "catalog"
	l.params = v1.CatalogOrder_CATALOG_ORDER_NEWEST
	l.cmdOf = func(l listScreen) string {
		return "nopacs catalog subjects " + clean(tenant) + orderFlag(l) + "     (s changes the order)"
	}
	l.onMsg = sortOnMsg(subjectOrders)
	l.openWhat = "sessions"
	l.paneRows, l.pane = paneLines, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		s, _ := sel.ref.(*v1.Subject)
		return paneCard(c, l.paneRoom(c), s.GetLabel(), []pair{
			{"ID", s.GetId()},
			{"Holds", num(s.GetSessionCount()) + " session(s), " + num(s.GetInstanceCount()) + " instance(s), " + output.Human(s.GetSizeBytes())},
			{"Archived", "first " + listTime(s.GetArchiveTime(), c.loc) + ", last " + listTime(s.GetUpdateTime(), c.loc)},
			{"Next", "enter lists its sessions; d downloads everything it holds"},
		})
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return subjectsPage(c, l.id, l.gen, token, tenant, orderOf(l))
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		s, _ := r.ref.(*v1.Subject)
		ns, cmd := newSessionList(c, tenant, s.GetLabel())
		return push(ns, cmd)
	}
	subject := func(r any) []string { s, _ := r.(*v1.Subject); return []string{s.GetLabel()} }
	l.actions = append([]action{downloadAction(tenant, subject), markAction(tenant, subject), sortAction()}, changeActions(c, tenant, subject,
		action{key: "g", help: "merge", needsRow: true, plain: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
			return push(newMergeForm(c, tenant, subject(r)[0]), nil)
		}}, transferAction(tenant, subject))...)
	l.actions = append(l.actions, sendActions(c, tenant, subject)...)
	nl, cmd := l.start(c)
	return nl, cmd
}

// newSessionList makes the list of a subject's sessions; a session opens on its
// scans.
func newSessionList(c *ctx, tenant, subject string) (screen, tea.Cmd) {
	l := newList(c, topicCatalog, "Sessions of "+clean(subject), []column{{"SESSION", 7, 40}, {"STUDY DATE", 10, 10}, {"MODALITIES", 10, 20}, {"SCANS", 5, 6}, {"INSTANCES", 9, 10}, {"SIZE", 8, 10}, {"ARCHIVED", 8, 19}},
		"this subject has no session")
	l.crumbText = clean(subject)
	l.params = v1.CatalogOrder_CATALOG_ORDER_NEWEST
	l.cmdOf = func(l listScreen) string {
		return "nopacs catalog sessions " + clean(tenant) + " " + clean(subject) + orderFlag(l) + "     (s changes the order)"
	}
	l.onMsg = sortOnMsg(sessionOrders)
	l.openWhat = "scans"
	l.paneRows, l.pane = paneLines, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		s, _ := sel.ref.(*v1.Session)
		w := s.GetValuesWithheld()
		return paneCard(c, l.paneRoom(c), s.GetLabel(), []pair{
			{"ID", s.GetId()},
			{"Study", "date " + output.Value(w, s.GetStudyDate()) + ", modalities " + output.Value(w, strings.Join(s.GetModalities(), ", "))},
			{"Holds", num(s.GetScanCount()) + " scan(s), " + num(s.GetInstanceCount()) + " instance(s), " + output.Human(s.GetSizeBytes())},
			{"Kept on", "storage " + output.Dash(s.GetStorage()) + ", received by " + output.Dash(s.GetReceiver())},
			{"Archived", listTime(s.GetArchiveTime(), c.loc) + "; last file " + listTime(s.GetUpdateTime(), c.loc)},
		})
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return sessionsPage(c, l.id, l.gen, token, tenant, subject, orderOf(l))
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		s, _ := r.ref.(*v1.Session)
		ns, cmd := newScanList(c, tenant, subject, s.GetLabel())
		return push(ns, cmd)
	}
	session := func(r any) []string { s, _ := r.(*v1.Session); return []string{subject, s.GetLabel()} }
	l.actions = append([]action{downloadAction(tenant, session), markAction(tenant, session), sortAction()}, changeActions(c, tenant, session,
		action{key: "o", help: "move", needsRow: true, plain: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
			return push(newMoveForm(c, tenant, strings.Join(session(r), "/")), nil)
		}}, transferAction(tenant, session))...)
	l.actions = append(l.actions, sendActions(c, tenant, session)...)
	l.actions = append(l.actions, action{key: "i", help: "how it arrived", needsRow: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
		s, _ := r.(*v1.Session)
		ns, cmd := newSessionIngest(c, tenant, subject, s.GetLabel())
		return push(ns, cmd)
	}})
	nl, cmd := l.start(c)
	return nl, cmd
}

// newScanList makes the list of a session's scans, in series order; enter opens
// the scan's instances, and i the scan's whole record.
func newScanList(c *ctx, tenant, subject, session string) (screen, tea.Cmd) {
	l := newList(c, topicCatalog, "Scans of "+clean(subject)+"/"+clean(session), []column{{"SCAN", 6, 40}, {"MODALITY", 8, 8}, {"SERIES", 6, 6}, {"DESCRIPTION", 11, 40}, {"INSTANCES", 9, 10}, {"SIZE", 8, 10}, {"ARCHIVED", 8, 19}},
		"this session has no scan")
	l.crumbText = clean(session)
	l.cmd = "nopacs catalog scans " + clean(tenant) + " " + clean(subject) + " " + clean(session) + "     (series order)"
	l.openWhat = "instances"
	l.paneRows, l.pane = paneLines, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		s, _ := sel.ref.(*v1.Scan)
		w := s.GetValuesWithheld()
		return paneCard(c, l.paneRoom(c), s.GetLabel(), []pair{
			{"Series", output.Value(w, s.GetModality()) + " series " + seriesText(s) + ", " + quoted(w, s.GetSeriesDescription())},
			{"Holds", num(s.GetInstanceCount()) + " instance(s), " + output.Human(s.GetSizeBytes())},
			{"Kept on", "storage " + output.Dash(s.GetStorage()) + ", received by " + output.Dash(s.GetReceiver())},
			{"Archived", listTime(s.GetArchiveTime(), c.loc) + "; enter lists its instances, i shows its record and checksum"},
		})
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return scansPage(c, l.id, l.gen, token, tenant, subject, session)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		s, _ := r.ref.(*v1.Scan)
		ns, cmd := newHeaderList(c, tenant, s)
		return push(ns, cmd)
	}
	scan := func(r any) []string { s, _ := r.(*v1.Scan); return []string{subject, session, s.GetLabel()} }
	l.actions = append([]action{
		{key: "i", help: "record", needsRow: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
			s, _ := r.(*v1.Scan)
			return push(newScanDetail(c, tenant, s), nil)
		}},
		downloadAction(tenant, scan),
		markAction(tenant, scan),
	}, changeActions(c, tenant, scan)...)
	l.actions = append(l.actions, sendActions(c, tenant, scan)...)
	if linksOffered(c) {
		l.actions = append(l.actions, linkAction(tenant, func(r any) (*v1.Scan, string) { s, _ := r.(*v1.Scan); return s, "" })...)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newHeaderList makes the list of a scan's instances, a page at a time, in
// instance number order; an instance opens on its DICOM header.
func newHeaderList(c *ctx, tenant string, s *v1.Scan) (screen, tea.Cmd) {
	l := newList(c, topicCatalog, "Instances of "+clean(s.GetLabel()), []column{{"NUMBER", 6, 8}, {"SOP CLASS", 9, 44}, {"TRANSFER SYNTAX", 25, 40}, {"HEADER", 6, 12}, {"SIZE", 6, 10}, {"INSTANCE", 5, 64}},
		"this scan has no instance")
	l.crumbText = clean(s.GetLabel())
	l.cmd = "nopacs scan show " + clean(tenant) + " " + clean(s.GetSubjectLabel()) + "/" + clean(s.GetSessionLabel()) + "/" + clean(s.GetLabel()) + " --metadata"
	l.openWhat = "header"
	l.paneRows, l.pane = paneLines, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		in, _ := sel.ref.(*v1.InstanceMetadata)
		return paneCard(c, l.paneRoom(c), "instance "+in.GetInstanceId(), []pair{
			{"Revision", itoa(int64(in.GetRevision()))},
			{"SOP instance UID", output.Dash(in.GetSopInstanceUid())},
			{"Header", headerState(in) + "; enter shows every attribute; d downloads the scan"},
		})
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return metadataPage(c, l.id, l.gen, token, tenant, s)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		in, _ := r.ref.(*v1.InstanceMetadata)
		return push(newInstanceHeader(c, in), nil)
	}
	scan := func(any) []string { return []string{s.GetSubjectLabel(), s.GetSessionLabel(), s.GetLabel()} }
	l.actions = []action{downloadAction(tenant, scan)}
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		l.actions = append(l.actions, action{key: "e", help: "edit headers", needsRow: true, plain: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
			in, _ := r.(*v1.InstanceMetadata)
			return push(newEditForm(c, tenant, s.GetSubjectLabel()+"/"+s.GetSessionLabel()+"/"+s.GetLabel(), in.GetInstanceId()), nil)
		}})
	}
	if linksOffered(c) && (!c.acc.maskedKey() || !s.GetValuesWithheld()) {
		l.actions = append(l.actions, linkAction(tenant, func(r any) (*v1.Scan, string) {
			in, _ := r.(*v1.InstanceMetadata)
			return s, in.GetInstanceId()
		})...)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// firstValue is the first value of an attribute of an instance's DICOM JSON
// (PS3.18 F.2), as text: a string as it is, a number as written. The tag is
// eight hexadecimal digits. It answers "" when the header holds none.
func firstValue(tags map[string]json.RawMessage, tag string) string {
	raw, ok := tags[tag]
	if !ok {
		return ""
	}
	var a struct {
		Value []json.RawMessage `json:"Value"`
	}
	if json.Unmarshal(raw, &a) != nil || len(a.Value) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(a.Value[0], &s) == nil {
		return s
	}
	return strings.Trim(string(a.Value[0]), `"`)
}

// instanceFacts reads what a list of instances shows from a header: the
// Instance Number (0020,0013) and the name of the SOP Class (0008,0016), the
// UID itself when the standard has no name for it.
func instanceFacts(in *v1.InstanceMetadata) (number, sopClass string) {
	var tags map[string]json.RawMessage
	if in.GetDicomJson() == "" || json.Unmarshal([]byte(in.GetDicomJson()), &tags) != nil {
		return "-", "-"
	}
	number = firstValue(tags, "00200013")
	if number == "" {
		number = "-"
	}
	return number, uidName(firstValue(tags, "00080016"))
}

// uidName is the name the standard gives a UID, or the UID when it has none,
// or a dash for none.
func uidName(u string) string {
	if u == "" {
		return "-"
	}
	if info := uid.GetUIDInfo(u); info != nil && info.Name != "" {
		return info.Name
	}
	return u
}

// sortInstances puts a whole list of instances in the order of their Instance
// Number, those with none last; a list the server pages is left in its order,
// because a sort of one page would be wrong across pages.
func sortInstances(rows []row) {
	key := func(r row) int {
		n, err := strconv.Atoi(r.cells[0])
		if err != nil {
			return int(^uint(0) >> 1)
		}
		return n
	}
	sort.SliceStable(rows, func(i, j int) bool { return key(rows[i]) < key(rows[j]) })
}

// sortScans puts a whole list of scans in series order, those with no series
// number last.
func sortScans(rows []row) {
	key := func(r row) int {
		s, _ := r.ref.(*v1.Scan)
		if s.SeriesNumber == nil {
			return int(^uint(0) >> 1)
		}
		return int(s.GetSeriesNumber())
	}
	sort.SliceStable(rows, func(i, j int) bool { return key(rows[i]) < key(rows[j]) })
}
