// SPDX-License-Identifier: Apache-2.0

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

// This file is the archive browser: a tenant's patients, then a patient's
// studies, a study's series and a series' instances. Each level is a list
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

// patientOrders and studyOrders are the orders the s key steps through on a
// list of patients and of studies, the ones the server answers for each.
var (
	patientOrders = []v1.CatalogOrder{v1.CatalogOrder_CATALOG_ORDER_NEWEST, v1.CatalogOrder_CATALOG_ORDER_LABEL}
	studyOrders   = []v1.CatalogOrder{v1.CatalogOrder_CATALOG_ORDER_NEWEST, v1.CatalogOrder_CATALOG_ORDER_LABEL, v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE, v1.CatalogOrder_CATALOG_ORDER_VISIT}
)

// studyColumns are the columns of a patient's studies; with visits, the
// study's place in the visit order and the visit number its label was given
// follow its label, as the command line shows them when the server answers.
func studyColumns(visits bool) []column {
	cols := []column{{"STUDY", 7, 40}}
	if visits {
		cols = append(cols, column{"VISIT", 5, 6}, column{"VISIT NO", 8, 8})
	}
	return append(cols, column{"STUDY DATE", 10, 10}, column{"MODALITIES", 10, 20}, column{"SERIES", 5, 6}, column{"INSTANCES", 9, 10}, column{"SIZE", 8, 10}, column{"ARCHIVED", 8, 19})
}

// seriesColumns are the columns of a study's series; with runs, the run
// number the series' label was given follows its label. What defacing did
// comes last on every page, a dash for no record: with a dash a series that
// was never judged is told from one that was.
func seriesColumns(runs bool) []column {
	cols := []column{{"SERIES", 6, 40}}
	if runs {
		cols = append(cols, column{"RUN", 4, 5})
	}
	return append(cols, column{"MODALITY", 8, 8}, column{"NUMBER", 6, 6}, column{"DESCRIPTION", 11, 40}, column{"INSTANCES", 9, 10}, column{"SIZE", 8, 10}, column{"ARCHIVED", 8, 19}, column{"DEFACED", 7, 26})
}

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
	case v1.CatalogOrder_CATALOG_ORDER_VISIT:
		return " --order visit"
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
	case v1.CatalogOrder_CATALOG_ORDER_VISIT:
		return "in visit order, the earliest study first"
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

// withTopics puts a line of a row's topics, in order of name, before its last
// line (what to do next), when the row has any: the names a person put on it
// to find it again, which the list's answer carries for the page.
func withTopics(topics []string, ps []pair) []pair {
	if len(topics) == 0 {
		return ps
	}
	last := len(ps) - 1
	out := append([]pair{}, ps[:last]...)
	out = append(out, pair{"Topics", clean(strings.Join(topics, ", "))})
	return append(out, ps[last])
}

// newPatientList makes the list of a tenant's patients; a patient opens on its
// studies.
func newPatientList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicCatalog, "Patients of "+clean(tenant), []column{{"PATIENT", 8, 40}, {"STUDIES", 8, 8}, {"INSTANCES", 9, 10}, {"SIZE", 8, 10}, {"FIRST ARCHIVED", 14, 19}, {"LAST ARCHIVED", 13, 19}},
		"no patient yet: nothing has been archived. Send a study to one of this tenant's receivers (esc, then choose receivers, lists them with their ports)")
	l.crumbText = "catalog"
	l.params = v1.CatalogOrder_CATALOG_ORDER_NEWEST
	l.cmdOf = func(l listScreen) string {
		return "nopacs catalog patients " + clean(tenant) + orderFlag(l) + "     (tab, then sort, changes the order)"
	}
	l.onMsg = sortOnMsg(patientOrders)
	l.openWhat = "studies"
	l.paneRows, l.pane = paneLines, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		s, _ := sel.ref.(*v1.Patient)
		return paneCard(c, l.paneRoom(c), s.GetLabel(), withTopics(s.GetTopics(), []pair{
			{"ID", s.GetId()},
			{"Holds", heldText(s.GetCountsWithheld(), num(s.GetStudyCount())+" "+unitFor(s.GetStudyCount(), "studies")+", "+num(s.GetInstanceCount())+" "+unitFor(s.GetInstanceCount(), "instances")+", "+output.Human(s.GetSizeBytes()))},
			{"Archived", "first " + listTime(s.GetArchiveTime(), c.loc) + ", last " + listTime(s.GetUpdateTime(), c.loc)},
			{"Next", "enter lists its studies; tab, then download, takes everything it holds; space marks it"},
		}))
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return patientsPage(c, l.id, l.gen, token, tenant, orderOf(l))
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		s, _ := r.ref.(*v1.Patient)
		ns, cmd := newStudyList(c, tenant, s.GetLabel())
		return push(ns, cmd)
	}
	patient := func(r any) []string { s, _ := r.(*v1.Patient); return []string{s.GetLabel()} }
	l.mark = markOf(tenant, patient)
	l.actions = append([]action{downloadAction(tenant, patient), markAction(tenant, patient), selectionAction(tenant), sortAction(), topicAction(tenant, patient)}, changeActions(c, tenant, patient,
		action{key: "g", help: "merge", needsRow: true, plain: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
			return push(newMergeForm(c, tenant, patient(r)[0]), nil)
		}}, transferAction(tenant, patient))...)
	l.actions = append(l.actions, sendActions(c, tenant, patient)...)
	nl, cmd := l.start(c)
	return nl, cmd
}

// newStudyList makes the list of a patient's studies; a study opens on its
// series.
func newStudyList(c *ctx, tenant, patient string) (screen, tea.Cmd) {
	l := newList(c, topicCatalog, "Studies of "+clean(patient), studyColumns(false),
		"this patient has no study")
	l.crumbText = clean(patient)
	l.params = v1.CatalogOrder_CATALOG_ORDER_NEWEST
	l.cmdOf = func(l listScreen) string {
		return "nopacs catalog studies " + clean(tenant) + " " + clean(patient) + orderFlag(l) + "     (tab, then sort, changes the order)"
	}
	l.onMsg = sortOnMsg(studyOrders)
	l.openWhat = "series"
	l.paneRows, l.pane = paneLines, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		s, _ := sel.ref.(*v1.Study)
		w := s.GetValuesWithheld()
		return paneCard(c, l.paneRoom(c), s.GetLabel(), withTopics(s.GetTopics(), []pair{
			{"ID", s.GetId()},
			{"Study", "date " + output.Value(w, s.GetStudyDate()) + ", modalities " + output.Value(w, strings.Join(s.GetModalities(), ", "))},
			{"Holds", heldText(s.GetCountsWithheld(), num(s.GetSeriesCount())+" series, "+num(s.GetInstanceCount())+" instance(s), "+output.Human(s.GetSizeBytes()))},
			{"Kept on", "storage " + output.Dash(s.GetStorage()) + ", received by " + output.Dash(s.GetReceiver())},
			{"Archived", listTime(s.GetArchiveTime(), c.loc) + "; last file " + listTime(s.GetUpdateTime(), c.loc)},
		}))
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return studiesPage(c, l.id, l.gen, token, tenant, patient, orderOf(l))
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		s, _ := r.ref.(*v1.Study)
		ns, cmd := newSeriesList(c, tenant, patient, s.GetLabel())
		return push(ns, cmd)
	}
	study := func(r any) []string { s, _ := r.(*v1.Study); return []string{patient, s.GetLabel()} }
	l.mark = markOf(tenant, study)
	l.actions = append([]action{downloadAction(tenant, study, seriesWithheld), markAction(tenant, study), selectionAction(tenant), sortAction(), topicAction(tenant, study)}, changeActions(c, tenant, study,
		action{key: "o", help: "move", needsRow: true, plain: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
			return push(newMoveForm(c, tenant, strings.Join(study(r), "/")), nil)
		}}, transferAction(tenant, study))...)
	l.actions = append(l.actions, sendActions(c, tenant, study)...)
	l.actions = append(l.actions, action{key: "i", help: "how it arrived", needsRow: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
		s, _ := r.(*v1.Study)
		ns, cmd := newStudyIngest(c, tenant, patient, s.GetLabel())
		return push(ns, cmd)
	}})
	nl, cmd := l.start(c)
	return nl, cmd
}

// newSeriesList makes the list of a study's series, in series order; enter opens
// the series' instances, and i the series' whole record.
func newSeriesList(c *ctx, tenant, patient, study string) (screen, tea.Cmd) {
	l := newList(c, topicCatalog, "Series of "+clean(patient)+"/"+clean(study), seriesColumns(false),
		"this study has no series")
	l.crumbText = clean(study)
	l.cmd = "nopacs catalog series " + clean(tenant) + " " + clean(patient) + " " + clean(study) + "     (series order)"
	l.openWhat = "instances"
	l.paneRows, l.pane = paneLines, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		s, _ := sel.ref.(*v1.Series)
		w := s.GetValuesWithheld()
		next := "enter lists its instances, tab then record shows its record and checksum, space marks it"
		if maskedAsReceived(c, s) {
			next = "archived as received, so a masked key is shown its row and size but no instances or files; tab then record shows its record"
		}
		return paneCard(c, l.paneRoom(c), s.GetLabel(), withTopics(s.GetTopics(), []pair{
			{"Series", output.Value(w, s.GetModality()) + " series " + seriesText(s) + ", " + quoted(w, s.GetSeriesDescription())},
			{"Holds", heldText(s.GetCountsWithheld(), num(s.GetInstanceCount())+" "+unitFor(s.GetInstanceCount(), "instances")+", "+output.Human(s.GetSizeBytes()))},
			{"Kept on", "storage " + output.Dash(s.GetStorage()) + ", received by " + output.Dash(s.GetReceiver())},
			{"Archived", listTime(s.GetArchiveTime(), c.loc) + "; " + next},
		}))
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return seriesPage(c, l.id, l.gen, token, tenant, patient, study)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		s, _ := r.ref.(*v1.Series)
		if maskedAsReceived(c, s) {
			return say(maskedInstancesWhy)
		}
		ns, cmd := newHeaderList(c, tenant, s)
		return push(ns, cmd)
	}
	series := func(r any) []string { s, _ := r.(*v1.Series); return []string{patient, study, s.GetLabel()} }
	l.actions = append([]action{
		{key: "i", help: "record", needsRow: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
			s, _ := r.(*v1.Series)
			return push(newSeriesDetail(c, tenant, s), nil)
		}},
		downloadAction(tenant, series, seriesWithheld),
		markAction(tenant, series),
		selectionAction(tenant),
		topicAction(tenant, series),
	}, changeActions(c, tenant, series)...)
	l.mark = markOf(tenant, series)
	l.actions = append(l.actions, sendActions(c, tenant, series)...)
	if linksOffered(c) {
		l.actions = append(l.actions, linkAction(tenant, func(r any) (*v1.Series, string) { s, _ := r.(*v1.Series); return s, "" })...)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newHeaderList makes the list of a series' instances, a page at a time, in
// instance number order; an instance opens on its DICOM header.
func newHeaderList(c *ctx, tenant string, s *v1.Series) (screen, tea.Cmd) {
	l := newList(c, topicCatalog, "Instances of "+clean(s.GetLabel()), []column{{"NUMBER", 6, 8}, {"SOP CLASS", 9, 44}, {"TRANSFER SYNTAX", 25, 40}, {"HEADER", 6, 12}, {"SIZE", 6, 10}, {"INSTANCE", 5, 64}},
		"this series has no instance")
	l.crumbText = clean(s.GetLabel())
	l.cmd = "nopacs series show " + clean(tenant) + " " + clean(s.GetPatientLabel()) + "/" + clean(s.GetStudyLabel()) + "/" + clean(s.GetLabel()) + " --metadata"
	l.openWhat = "header"
	l.paneRows, l.pane = paneLines, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		in, _ := sel.ref.(*v1.InstanceMetadata)
		return paneCard(c, l.paneRoom(c), "instance "+in.GetInstanceId(), []pair{
			{"Revision", itoa(int64(in.GetRevision()))},
			{"SOP instance UID", output.Dash(in.GetSopInstanceUid())},
			{"Header", headerState(in) + "; enter shows every attribute; tab, then download, takes this instance; space marks it"},
		})
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return metadataPage(c, l.id, l.gen, token, tenant, s)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		in, _ := r.ref.(*v1.InstanceMetadata)
		ns, cmd := newInstanceHeader(c, tenant, s, in.GetInstanceId())
		return push(ns, cmd)
	}
	instance := func(r any) []string {
		in, _ := r.(*v1.InstanceMetadata)
		return []string{s.GetPatientLabel(), s.GetStudyLabel(), s.GetLabel(), in.GetInstanceId()}
	}
	l.mark = markOf(tenant, instance)
	l.actions = []action{downloadAction(tenant, instance), markAction(tenant, instance), selectionAction(tenant)}
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		l.actions = append(l.actions, action{key: "e", help: "edit headers", needsRow: true, plain: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
			in, _ := r.(*v1.InstanceMetadata)
			return push(newEditForm(c, tenant, s.GetPatientLabel()+"/"+s.GetStudyLabel()+"/"+s.GetLabel(), in.GetInstanceId()), nil)
		}})
	}
	if linksOffered(c) && (!c.acc.maskedKey() || !s.GetValuesWithheld()) {
		l.actions = append(l.actions, linkAction(tenant, func(r any) (*v1.Series, string) {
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

// sortSeries puts a whole list of series in series order, those with no series
// number last.
func sortSeries(rows []row) {
	key := func(r row) int {
		s, _ := r.ref.(*v1.Series)
		if s.SeriesNumber == nil {
			return int(^uint(0) >> 1)
		}
		return int(s.GetSeriesNumber())
	}
	sort.SliceStable(rows, func(i, j int) bool { return key(rows[i]) < key(rows[j]) })
}

// seriesPanels are the panels of a series: the series it is, its size, where it
// is kept and when, and its identifiers, which take the whole width.
func seriesPanels(c *ctx, s *v1.Series) []panelSpec {
	w := s.GetValuesWithheld()
	// The stable id first: what a platform keeps, since a label may change;
	// a masked key is shown it too, as it is never a value of the data.
	ids := rowsPanel(c, "Identifiers", []pair{{"ID", s.GetId()}, {"Series UID", output.Value(w, s.GetSeriesInstanceUid())},
		{"Manifest", s.GetManifestSha256()}})
	ids.wide = true
	return []panelSpec{
		rowsPanel(c, "Series", []pair{{"Description", output.Value(w, s.GetSeriesDescription())}, {"Modality", output.Value(w, s.GetModality())},
			{"Number", seriesText(s)}}),
		rowsPanel(c, "Size", []pair{{"Instances", heldCount(s.GetInstanceCount(), s.GetCountsWithheld())}, {"Size", heldSize(s.GetSizeBytes(), s.GetCountsWithheld())}}),
		rowsPanel(c, "Kept", []pair{{"Storage", s.GetStorage()}, {"Receiver", s.GetReceiver()}}),
		rowsPanel(c, "Dates", madePairsAs(c, "Archived", s.GetArchiveTime(), s.GetUpdateTime())),
		rowsPanel(c, "Defacing", defacingPairs(s.GetDefacing())),
		ids,
	}
}
