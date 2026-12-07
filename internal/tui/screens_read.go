// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/cli/tagname"
	"github.com/amrshadid/nopacs/internal/fault"
)

// downloadAction is the key that downloads what a list row or a series stands
// for: ref says the patient, then the study and series when they apply.
//
// withheld, when given, says whether what a row stands for was archived as
// received: a masked key is refused its files, so the key says why and opens
// no form that could only fail.
func downloadAction(tenant string, ref func(any) []string, withheld ...func(any) bool) action {
	return action{key: "D", help: "download", needsRow: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
		for _, w := range withheld {
			if c.acc.maskedKey() && w(r) {
				return say(maskedDownloadWhy)
			}
		}
		return push(newDownloadForm(c, tenant, ref(r)), nil)
	}}
}

// maskedAsReceived says a masked key holder is refused the files of a series:
// it was archived as received, so its files hold original values, which the
// server never answers to a masked key.
func maskedAsReceived(c *ctx, s *v1.Series) bool {
	return c.acc.maskedKey() && s.GetValuesWithheld()
}

// The sentences said where a masked key holder asks for what the server
// refuses: they give the server's reason and what is still shown.
const (
	maskedInstancesWhy = "no instances list: a masked key is never answered an original value"
	maskedDownloadWhy  = "no download: a masked key is never answered an original value"
)

// seriesWithheld says what a catalog or search row stands for was archived as
// received: a series or a study the server marks with withheld values.
func seriesWithheld(r any) bool {
	switch v := r.(type) {
	case *v1.Series:
		return v.GetValuesWithheld()
	case *v1.Study:
		return v.GetValuesWithheld()
	}
	return false
}

// editAction is the key of a catalog list that opens the header edit form for
// what the row under the cursor stands for.
func editAction(tenant string, ref func(any) []string) action {
	return action{key: "e", help: "edit headers", needsRow: true, plain: true, do: func(c *ctx, _ screen, r any) tea.Cmd {
		return push(newEditForm(c, tenant, strings.Join(ref(r), "/"), ""), nil)
	}}
}

// changeActions are the keys of a catalog list that change what a row stands
// for, offered to an admin on the tenant who is not a masked key: edit its
// headers, mark it for a batch delete and start the batch, and what more applies
// to its level.
func changeActions(c *ctx, tenant string, ref func(any) []string, more ...action) []action {
	if !c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		return nil
	}
	return append([]action{editAction(tenant, ref), batchAction(tenant), holdAction(tenant, ref)}, more...)
}

// newSeriesDetail makes the screen of one series: its catalog row, with the keys
// that show its headers and download it.
func newSeriesDetail(c *ctx, tenant string, s *v1.Series) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Series " + clean(s.GetPatientLabel()) + "/" + clean(s.GetStudyLabel()) + "/" + clean(s.GetLabel()), ref: s}
	d.crumbText = "record"
	d.cmd = "nopacs series show " + clean(tenant) + " " + clean(s.GetPatientLabel()) + "/" + clean(s.GetStudyLabel()) + "/" + clean(s.GetLabel())
	d.panels = func(c *ctx, ref any) []panelSpec {
		s, _ := ref.(*v1.Series)
		return seriesPanels(c, s)
	}
	d.refetch = func(c *ctx, id int, ref any) tea.Cmd {
		s, _ := ref.(*v1.Series)
		return getSeries(c, id, tenant, s)
	}
	d.actions = []action{
		{key: "m", help: "instances and DICOM headers", group: "Open", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			s, _ := ref.(*v1.Series)
			if maskedAsReceived(c, s) {
				return say(maskedInstancesWhy)
			}
			ns, cmd := newHeaderList(c, tenant, s)
			return push(ns, cmd)
		}},
		{key: "k", help: "topics", group: "Open", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			s, _ := ref.(*v1.Series)
			ns, cmd := newTopicRowList(c, tenant, s.GetPatientLabel()+"/"+s.GetStudyLabel()+"/"+s.GetLabel())
			return push(ns, cmd)
		}},
		{key: "D", help: "download", group: "Data out", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			s, _ := ref.(*v1.Series)
			if maskedAsReceived(c, s) {
				return say(maskedDownloadWhy)
			}
			return push(newDownloadForm(c, tenant, []string{s.GetPatientLabel(), s.GetStudyLabel(), s.GetLabel()}), nil)
		}},
		{key: "e", help: "edit headers", group: "Change", need: v1.Role_ROLE_ADMIN, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			s, _ := ref.(*v1.Series)
			return push(newEditForm(c, tenant, s.GetPatientLabel()+"/"+s.GetStudyLabel()+"/"+s.GetLabel(), ""), nil)
		}},
		{key: "S", help: "send", group: "Data out", need: v1.Role_ROLE_OPERATOR, plain: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			s, _ := ref.(*v1.Series)
			return newSendFlow(c, tenant, []string{s.GetPatientLabel(), s.GetStudyLabel(), s.GetLabel()})
		}},
	}
	d.actions = allowed(c, tenant, d.actions)
	return d
}

// newInstanceHeader makes the screen of one instance's header: one line per
// attribute, in tag order, as the DICOM JSON model carries them. It reads the
// instance itself, not the series' page of headers it was opened from, so the
// header shown is the one the archive holds for that instance now.
func newInstanceHeader(c *ctx, tenant string, s *v1.Series, instance string) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Header of " + clean(instance), ref: &v1.InstanceMetadata{InstanceId: instance}, panels: headerPanels,
		crumbText: "header", topic: topicCatalog, purpose: placePurposes["tenant/series/header"],
		cmd: "nopacs series show " + clean(tenant) + " " + clean(s.GetPatientLabel()) + "/" + clean(s.GetStudyLabel()) + "/" + clean(s.GetLabel()) + " --metadata"}
	d.refetch = func(c *ctx, id int, _ any) tea.Cmd { return getInstanceMetadata(c, id, tenant, s, instance) }
	return fetched(d, nil)
}

// maxHeaderValue is the longest value drawn for one attribute; a longer one
// is cut, since a screen shows what a person reads, and the command prints
// the whole header.
const maxHeaderValue = 300

// headerPairs turns an instance's DICOM JSON into labeled lines.
func headerPairs(in *v1.InstanceMetadata) []pair {
	ps := []pair{{"Instance", in.GetInstanceId()}, {"SOP instance UID", output.Dash(in.GetSopInstanceUid())}, {"Transfer syntax", output.Dash(in.GetTransferSyntaxUid())}}
	switch {
	case in.GetJsonTooLarge():
		return append(ps, pair{"Header", "not shown: it is longer than 1 MiB; \"nopacs dataset download\" gets the file"})
	case in.GetDicomJson() == "":
		return append(ps, pair{"Header", "none"})
	}
	var tags map[string]json.RawMessage
	if err := json.Unmarshal([]byte(in.GetDicomJson()), &tags); err != nil {
		return append(ps, pair{"Header", "could not be read as DICOM JSON"})
	}
	if in.GetBulkDataOmitted() {
		ps = append(ps, pair{"Note", "bulk data is left out: the file is in the deflated transfer syntax"})
	}
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ps = append(ps, pair{tagLabel(k, tags), attributeText(tags[k])})
	}
	return ps
}

// tagLabel labels a tag key of the DICOM JSON model, eight hexadecimal
// digits, by the element's name and the tag as (gggg,eeee): "Patient ID
// (0010,0020)", so a person reads what each line is. tags is the header the
// key is in, where a private element's creator is found (tagname.Of); an
// element no dictionary names shows its tag alone.
func tagLabel(k string, tags map[string]json.RawMessage) string {
	t, err := tag.ParseTag(k)
	if err != nil {
		return output.Clean(k)
	}
	name, _ := tagname.Of(t, func(key string) string { return firstValue(tags, key) })
	if name == tagname.None {
		return t.String()
	}
	return name + " " + t.String()
}

// attributeText writes one attribute: its value representation and its
// values. A sequence is only counted, and bulk data only named.
func attributeText(raw json.RawMessage) string {
	var a struct {
		VR          string            `json:"vr"`
		Value       []json.RawMessage `json:"Value"`
		BulkDataURI string            `json:"BulkDataURI"`
		Inline      string            `json:"InlineBinary"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "?"
	}
	switch {
	case a.BulkDataURI != "":
		return a.VR + ": bulk data"
	case a.Inline != "":
		return a.VR + ": binary"
	case a.VR == "SQ":
		return fmt.Sprintf("SQ: %d item(s)", len(a.Value))
	}
	vals := make([]string, 0, len(a.Value))
	for _, v := range a.Value {
		var s string
		var p struct {
			Alphabetic string `json:"Alphabetic"`
		}
		switch {
		case json.Unmarshal(v, &s) == nil:
			vals = append(vals, s)
		case json.Unmarshal(v, &p) == nil && p.Alphabetic != "":
			vals = append(vals, p.Alphabetic)
		default:
			vals = append(vals, string(v))
		}
	}
	if len(vals) == 0 {
		// An empty attribute, or a header answered without its values.
		return a.VR
	}
	out := a.VR + ": " + strings.Join(vals, `\`)
	if len(out) > maxHeaderValue {
		out = out[:maxHeaderValue] + ellipsis
	}
	return out
}

// downloadScreen shows a download as it runs: how many files are whole, how
// many were already, how many bytes came, and the file being written; and how
// it ended. The download is a call the screen follows, so leaving the screen
// stops it and keeps the files that are whole.
type downloadScreen struct {
	base
	set downloadSet
	dir string
	st  *dlState
	// failed collects the files removed for not matching, as they happen.
	failed *failedFiles
	done   bool
	res    *download.Result
	err    error
}

// failedFiles is a list written by the download's goroutine and read by the
// screen.
type failedFiles struct {
	mu   sync.Mutex
	list []string
}

// add records a failure.
func (f *failedFiles) add(s string) {
	f.mu.Lock()
	f.list = append(f.list, s)
	f.mu.Unlock()
}

// all returns the failures so far.
func (f *failedFiles) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.list...)
}

// newDownloadRun makes the screen and starts the download of a set into a
// directory, after the plan was seen.
func newDownloadRun(c *ctx, set downloadSet, dir string) (screen, tea.Cmd) {
	s := downloadScreen{base: base{c.newID()}, set: set, dir: dir, st: &dlState{}, failed: &failedFiles{}}
	cmd := runDownload(c, s.id, set, dir, s.st, s.failed.add)
	if c.refresh > 0 {
		cmd = tea.Batch(cmd, tea.Tick(downloadTick, func(time.Time) tea.Msg { return tickMsg{to: s.id} }))
	}
	return s, cmd
}

// update applies a message.
func (s downloadScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case downloadDoneMsg:
		s.done, s.res, s.err = true, msg.res, msg.err
	case tickMsg:
		if s.done {
			return s, nil
		}
		id := s.id
		return s, tea.Tick(downloadTick, func(time.Time) tea.Msg { return tickMsg{to: id} })
	case tea.KeyPressMsg:
		if msg.String() == "esc" {
			return s, back(false, "")
		}
	}
	return s, nil
}

// title names the screen.
func (s downloadScreen) title(*ctx) string { return downloadTitle(s.set) }

// ownPurpose says what the download screen is for: it is opened by the plan,
// not as a place of its own.
func (s downloadScreen) ownPurpose() string { return downloadRunPurpose }

// downloadRunPurpose is what the screen of a running download says it is for.
const downloadRunPurpose = "The download as it runs: each file is written and checked against its SHA-256. esc stops it and keeps the files that are whole; running it again continues where it stopped."

// command is the command of the command line that does the same download.
func (s downloadScreen) command(*ctx) string { return downloadCommand(s.set, s.dir, false, true) }

// helpTopic is the download's help page.
func (downloadScreen) helpTopic() topic { return topicDownload }

// overallProgress is the one line of the whole download's progress: the files
// settled of those the set holds, the bytes, the rate over the last ten
// seconds and the time left at that rate, the same numbers the command's line
// shows.
func overallProgress(p download.Progress) string {
	if p.Phase == download.PhaseListing {
		return fmt.Sprintf("listing the files: %d found", p.FilesTotal)
	}
	text := fmt.Sprintf("%d of %s, %s of %s", p.Finished(), plural(int(p.FilesTotal), "file"), output.Human(p.Bytes), output.Human(p.BytesTotal))
	if p.Rate > 0 {
		text += ", " + output.Human(int64(p.Rate)) + "/s"
		if p.Remaining >= 0 {
			text += ", " + p.Remaining.Round(time.Second).String() + " left"
		}
	}
	return text
}

// editing is false.
func (s downloadScreen) editing() bool { return false }

// keys lists the keys.
func (s downloadScreen) keys() []keyHelp {
	if s.done {
		return []keyHelp{{"esc", "back"}}
	}
	return []keyHelp{{"esc", "stop and go back"}}
}

// view draws the progress or the result.
func (s downloadScreen) view(c *ctx) []string {
	p := s.st.get()
	lines := []string{
		c.st.bold("Tenant:") + " " + clean(s.set.tenant),
		c.st.bold("Into:") + "   " + clean(s.dir),
	}
	files, skipped, bytes := p.Files, p.Skipped, p.Bytes
	if s.res != nil {
		files, skipped, bytes = s.res.Files, s.res.Skipped, s.res.Bytes
	}
	lines = append(lines, "",
		plural(int(files), "file")+" fetched, "+num(skipped)+" already complete, "+output.Human(bytes)+" received")
	if !s.done && p.FilesTotal > 0 {
		lines = append(lines, overallProgress(p))
	}
	switch {
	case !s.done:
		if p.Current != "" {
			lines = append(lines, c.st.faint("writing "+trunc(clean(p.Current), max(c.w-8, 10))))
		}
		lines = append(lines, "", c.st.faint("esc stops it; the files that are whole stay, and downloading again continues"))
	case s.err != nil:
		lines = append(lines, "", c.st.bad("stopped: "+clean(fault.Message(s.err))))
	default:
		lines = append(lines, "", c.st.good("done"))
	}
	for _, f := range s.failed.all() {
		lines = append(lines, c.st.bad("failed its check and was removed: "+clean(f)))
	}
	var out []string
	for _, l := range lines {
		out = append(out, wrap(l, c.w)...)
	}
	return out
}
