// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// whole is every line of the screen on top before scrolling, when it draws
// lines of its own (a detail screen), so a test reads what a short terminal
// would scroll to; the frame otherwise.
func (r *rig) whole() string {
	type liner interface{ lines(*ctx) []string }
	if l, ok := r.m.top().(liner); ok {
		return strings.Join(l.lines(r.m.c), "\n")
	}
	return r.screen()
}

// expectWhole fails the test unless the whole screen holds every text.
func (r *rig) expectWhole(texts ...string) {
	r.t.Helper()
	s := r.whole()
	for _, want := range texts {
		if !strings.Contains(s, want) {
			r.t.Errorf("the screen does not hold %q:\n%s", want, s)
		}
	}
}

// refuseWhole fails the test if the whole screen holds any of the texts.
func (r *rig) refuseWhole(texts ...string) {
	r.t.Helper()
	s := r.whole()
	for _, bad := range texts {
		if strings.Contains(s, bad) {
			r.t.Errorf("the screen holds %q and must not:\n%s", bad, s)
		}
	}
}

// expectRow fails the test unless a line of the whole screen holds label,
// then at least two spaces, then value: a row of a panel.
func (r *rig) expectRow(label, value string) {
	r.t.Helper()
	re := regexp.MustCompile(regexp.QuoteMeta(label) + ` {2,}` + regexp.QuoteMeta(value))
	if !re.MatchString(r.whole()) {
		r.t.Errorf("the screen has no row %q with %q:\n%s", label, value, r.whole())
	}
}

// dashRow matches a row whose value is a lone dash, which a panel never shows.
var dashRow = regexp.MustCompile(`\S {2,}-( {2,}| *│| *$)`)

// checkPanels fails the test unless lines hold every title as a panel's top
// edge, no row whose value is a dash, and no line wider than w.
func checkPanels(t *testing.T, lines []string, w int, titles ...string) {
	t.Helper()
	frame := strings.Join(lines, "\n")
	for _, title := range titles {
		if !strings.Contains(frame, "┌─ "+title+" ") {
			t.Errorf("at %d columns there is no panel %q:\n%s", w, title, frame)
		}
	}
	for _, l := range lines {
		if dashRow.MatchString(l) {
			t.Errorf("at %d columns a row says only a dash: %q", w, l)
		}
		if width(l) > w {
			t.Errorf("a line is %d cells wide on %d columns: %q", width(l), w, l)
		}
	}
}

// receiverFixture is a receiver with every part a screen shows: a listener,
// caller rules, a profile, limits and a health.
func receiverFixture(f *fakeserver.Server) {
	addPeers(f)
	f.CreateReceiver("lab1", &v1.Receiver{Name: "ward2", Storage: "main", Enabled: true, CreateTime: timestamp(-50), UpdateTime: timestamp(-5),
		QuietPeriod: durationpb.New(30 * time.Second), MaxOpenTime: durationpb.New(2 * time.Hour), MaxFileBytes: 1 << 30,
		Deidentification: &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "research", Version: 2}},
		Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11200, AeTitle: "WARD2",
			Callers: &v1.DimseReceiver_AllowedCallers{AllowedCallers: &v1.AllowedCallers{Rules: []*v1.CallerRule{
				{CallingAeTitle: "MR1"}, {AddressRange: "10.0.0.0/24"}, {CallingAeTitle: "CT2", AddressRange: "10.0.1.5/32"}}}}}}})
	f.SetReceiverHealth("lab1", "ward2", &v1.ReceiverHealth{State: v1.ReceiverState_RECEIVER_STATE_DOWN,
		DownReason: v1.ReceiverDownReason_RECEIVER_DOWN_REASON_ADDRESS_IN_USE, Since: timestamp(-2)})
}

// TestReceiverScreenIsPanels guards a receiver's screen at three sizes: the
// Listening, Health, Who may send, Into and Limits panels, each caller rule on
// its own row, the health as a dot with its word and what to fix, defaults said
// in words, the keys in their group, and no dash for an empty value.
func TestReceiverScreenIsPanels(t *testing.T) {
	forDashSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, receiverFixture)
		r.key("1", "enter", "r", "down", "enter")
		r.expect("Receiver ward2", "─ Listening ", "─ Health ")
		r.expectWhole("─ Who may send ", "─ Into ", "─ Limits ", "· AE MR1 from any address", "· any AE title from 10.0.0.0/24",
			"· AE CT2 from 10.0.1.5/32", "● down (address in use)", "another program holds its", "Routing", "routes", "versions")
		r.expectRow("Address", "every address of the")
		r.expectRow("Quiet period", "30 seconds")
		r.expectRow("Max open time", "2 hours")
		r.expectRow("De-identify", "profile research@2")
		r.expectRow("SOP classes", "the server's default set")
		r.refuse("Admits:")
		checkPanels(t, strings.Split(r.whole(), "\n"), w, "Listening", "Health", "Who may send", "Into", "Limits")
		if w >= twoColumnWidth && lineWith(r.screen(), "─ Listening ", "─ Health ") == "" {
			t.Errorf("at %d columns Listening and Health do not stand side by side:\n%s", w, r.screen())
		}
	})
}

// TestSenderScreenIsPanels guards a sender's screen at three sizes: the
// Destination, Health, Limits and Sends panels, a failing peer's tries and
// next try in words, limits left to the server said so, and the keys grouped.
func TestSenderScreenIsPanels(t *testing.T) {
	forDashSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPeers(f)
			f.SetSenderHealth("lab1", "pacs1", &v1.SenderHealth{State: v1.SenderState_SENDER_STATE_DOWN,
				DownReason: v1.SenderDownReason_SENDER_DOWN_REASON_PEER_FAILING, Since: timestamp(-2), FailedConnections: 4, NextTryTime: timestamp(1)})
		})
		r.key("1", "enter", "n", "enter")
		r.expect("Sender pacs1", "─ Destination ", "─ Health ")
		r.expectWhole("─ Limits ", "─ Sends ", "● down (peer failing)", "Test", "t test")
		r.expectRow("Called AE", "PACS")
		r.expectRow("Failed tries", "4 in a row")
		r.expectRow("Next try", "2026-11-17 16:00")
		r.expectRow("Last success", "never")
		r.expectRow("Associations", "the server's default")
		r.expectRow("Rate", "no limit")
		checkPanels(t, strings.Split(r.whole(), "\n"), w, "Destination", "Health", "Limits", "Sends")
	})
}

// TestJobScreenIsPanels guards a job's screen at three sizes: its progress as
// bars with the numbers beside them, its state with a dot, what it sends and
// where, its timing in words, its failures, and the keys in groups.
func TestJobScreenIsPanels(t *testing.T) {
	forDashSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			sendTenant(f)
			f.AddJob("t000", &v1.Job{Id: "job_2", State: v1.JobState_JOB_STATE_PARTIAL, CreateTime: timestamp(-3), StartTime: timestamp(-3),
				EndTime: timestamp(-1), StateTime: timestamp(-1), Reason: "10 refused",
				Kind:   &v1.Job_Send{Send: &v1.SendJob{Sender: "pacs", PatientLabel: "pat-0018"}},
				Counts: jobCounts(90, 10)})
		})
		r.key("enter", "enter", "w", "down", "enter")
		r.expect("Job job_2", "─ Progress ", "─ State ")
		r.expectWhole("─ What it does ", "─ Timing ", "─ Failures ", "██████████ 100%", "100 of 100 instances",
			"█████░░░░░ 50%", "1 of 2 series done", "● partial", "Open", "failures", "Change", "cancel")
		r.expectRow("Refused", "10, 0 B")
		r.expectRow("Sends", "pat-0018")
		r.expectRow("To sender", "pacs")
		r.expectRow("Took", "2 hours")
		r.expectRow("Reason", "10 refused")
		checkPanels(t, strings.Split(r.whole(), "\n"), w, "Progress", "State", "What it does", "Timing", "Failures")
	})
}

// TestQuarantinedFileScreenIsPanels guards a held file's screen at three
// sizes: why it is held in full, what it is, when, the two decisions with
// what each does, and its UIDs in a panel of the whole width, none cut.
func TestQuarantinedFileScreenIsPanels(t *testing.T) {
	forDashSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addLab(f)
			f.AddQuarantined("lab1", &v1.QuarantinedFile{Id: "q-0002", Reason: v1.QuarantineReason_QUARANTINE_REASON_RESIDUAL_VALUE,
				State: v1.QuarantineState_QUARANTINE_STATE_HELD, Receiver: "scanner1", Reception: "rc-1", SizeBytes: 2782, ContentKept: true,
				QuarantineTime: timestamp(-3), Caller: &v1.Caller{CallingAeTitle: "MR1", Address: "10.0.0.7"},
				SopInstanceUid: "2.25.284224769443731037970729722494117778996", Details: map[string]string{"path": "00080070"}}, "")
		})
		// The list is newest first: q-0002 is the second row.
		r.key("1", "enter", "h", "down", "enter")
		r.expect("Quarantined file q-0002", "─ Why ", "─ What ")
		r.expectWhole("─ When ", "─ The two decisions ", "─ File ", "a value the profile", "● held",
			"2.25.284224769443731037970729722494117778996", "Release", "d reject", "its bytes are removed")
		r.expectRow("Caller", "MR1 from")
		r.expectRow("Size", "2.7 KiB")
		r.expectRow("path", "00080070")
		checkPanels(t, strings.Split(r.whole(), "\n"), w, "Why", "What", "When", "The two decisions", "File")
	})
}

// TestStorageAndReceptionScreensArePanels guards a storage's screen (where,
// space as a bar with its numbers, care) and a reception's (its files as a
// bar, its step, timing and source) at three sizes.
func TestStorageAndReceptionScreensArePanels(t *testing.T) {
	forDashSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addLab(f)
			f.SetStorageStatus("lab1", "main", func(s *v1.StorageStatus) { s.UsedBytes = 30 << 30 })
			f.AddReception("lab1", &v1.Reception{Id: "rc-1", Receiver: "scanner1", Step: v1.ReceptionStep_RECEPTION_STEP_DONE,
				StartTime: timestamp(-2), EndTime: timestamp(-1), CallingAeTitles: []string{"MR1"}, PatientLabel: "pat-1",
				Counts: &v1.ReceptionCounts{FilesReceived: 8, FilesArchived: 6, FilesQuarantined: 2, BytesReceived: 8 << 20}})
		})
		r.key("1", "enter", "o", "enter")
		r.expect("Storage main", "─ Where ", "─ Space ")
		r.expectWhole("███░░░░░░░ 30%", "30.0 GiB of 100.0 GiB")
		checkPanels(t, strings.Split(r.whole(), "\n"), w, "Where", "Space")
		r.key("esc", "esc", "R", "enter")
		r.expect("Reception rc-1", "─ Files ", "─ Steps ")
		r.expectWhole("─ Timing ", "─ Source ", "████████░░ 75%", "6 of 8 files archived", "● done")
		r.expectRow("Calling AE", "MR1")
		r.expectRow("Took", "1 hour")
		checkPanels(t, strings.Split(r.whole(), "\n"), w, "Files", "Steps", "Timing", "Source")
	})
}

// TestEveryDetailScreenDrawsPanels guards the panels of the other detail
// screens, drawn from their records at three widths: each panel present, no
// row of a lone dash, and every line within the width.
func TestEveryDetailScreenDrawsPanels(t *testing.T) {
	expire := timestamp(24 * 3)
	cases := []struct {
		name   string
		panels func(c *ctx) []panelSpec
		titles []string
	}{
		{"correction", func(c *ctx) []panelSpec {
			return correctionPanels(c, &v1.Correction{Id: "c1", Kind: v1.CorrectionKind_CORRECTION_KIND_DELETE, State: v1.CorrectionState_CORRECTION_STATE_COMMITTED,
				Target: &v1.CorrectionTarget{PatientLabel: "pat-1"}, Reason: "consent withdrawn", CreateTime: timestamp(-5), PurgeTime: timestamp(24),
				Counts: &v1.CorrectionCounts{Instances: 4, Bytes: 4096}, Dispositions: []*v1.StorageDisposition{{Storage: "main", ObjectsRemoved: 4}}})
		}, []string{"What it changes", "Why and when", "What it touched", "Storages"}},
		{"finding", func(c *ctx) []panelSpec {
			return findingPanels(c, &v1.ScrubFinding{Id: "f1", Kind: v1.ScrubFindingKind_SCRUB_FINDING_KIND_DAMAGED, Storage: "main", PatientLabel: "s",
				StudyLabel: "e", SeriesLabel: "x", FindTime: timestamp(-2), ExpectedSize: proto.Int64(10), FoundSize: proto.Int64(9),
				ExpectedSha256: strings.Repeat("a", 64), FoundSha256: strings.Repeat("b", 64)})
		}, []string{"Finding", "When", "Size", "Checksums"}},
		{"hold", func(c *ctx) []panelSpec {
			return holdPanels(c, &v1.Hold{Id: "h1", Target: &v1.HoldTarget{PatientLabel: "pat-1"}, State: v1.HoldState_HOLD_STATE_ACTIVE, Reason: "audit",
				PlacedByKeyId: "k1", PlaceTime: timestamp(-3), Storages: []string{"main"}, StoragesPending: []string{"copy"}})
		}, []string{"Hold", "Placed", "Record on the storages"}},
		{"rule", func(c *ctx) []panelSpec {
			return rulePanels(c, &v1.RetentionRule{Name: "r1", KeepAtLeast: &v1.RetentionPeriod{Years: 7}, Action: v1.RetentionAction_RETENTION_ACTION_REVIEW,
				StudiesDue: 2, CreateTime: timestamp(-50)})
		}, []string{"Rule", "Periods", "Now"}},
		{"retention", func(c *ctx) []panelSpec {
			return retentionPanels(c, &v1.RetentionStatus{Rules: 2, StudiesDue: 3, StudiesDueHeld: 1, ActiveHolds: 1, LastPassTime: timestamp(-4)})
		}, []string{"Clock", "Due", "Holds"}},
		{"key", func(c *ctx) []panelSpec {
			return keyPanels(c, &v1.Key{Id: "k1", Holder: "ana", CreateTime: timestamp(-24 * 87), ExpireTime: expire, Networks: []string{"10.0.0.0/8"}}, "reader on lab1")
		}, []string{"Key", "Lifetime", "Where it works"}},
		{"series", func(c *ctx) []panelSpec {
			return seriesPanels(c, &v1.Series{Label: "x", SeriesInstanceUid: "2.25.284224769443731037970729722494117778996", Modality: "MR",
				InstanceCount: 2, SizeBytes: 2048, Storage: "main", ArchiveTime: timestamp(-2)})
		}, []string{"Series", "Size", "Kept", "Dates", "Identifiers"}},
		{"template", func(c *ctx) []panelSpec {
			return templatePanels(c, templateView{t: &v1.PixelTemplate{Manufacturer: "ACME", Model: "US1", Rows: 480, Columns: 640,
				Rectangles: []*v1.PixelRectangle{{X: 0, Y: 0, Width: 640, Height: 40}}}})
		}, []string{"Device", "Image", "Blanks", "Outline"}},
		{"transfer", func(c *ctx) []panelSpec {
			return transferPanels(c, &v1.Transfer{PatientLabel: "pat-1", TargetTenant: "t1", Receiver: "xfer", Step: v1.TransferStep_TRANSFER_STEP_COPYING,
				Items: &v1.TransferItemCounts{Confirmed: 3, Copied: 1, Listed: 4},
				Job:   &v1.Job{Id: "j1", State: v1.JobState_JOB_STATE_RUNNING, CreateTime: timestamp(-1), StartTime: timestamp(-1), Counts: &v1.JobCounts{Instances: 8}}})
		}, []string{"Progress", "Transfer", "State", "Timing"}},
		{"failure", func(c *ctx) []panelSpec {
			return failurePanels(c, &v1.JobFailure{InstanceId: "i1", PatientLabel: "s", StudyLabel: "e", SeriesLabel: "x",
				Code: v1.JobFailureCode_JOB_FAILURE_CODE_PEER_REFUSED, PeerStatus: 0xA900, Time: timestamp(-1)})
		}, []string{"Why", "What"}},
	}
	for _, tc := range cases {
		for _, s := range dashSizes {
			t.Run(fmt.Sprintf("%s/%dx%d", tc.name, s.w, s.h), func(t *testing.T) {
				c := &ctx{w: s.w, h: s.h, loc: zone, now: func() time.Time { return fixedNow }}
				checkPanels(t, panelBodyOf(c, tc.panels(c), nil), s.w, tc.titles...)
			})
		}
	}
}

// TestLongWordGoesUnderItsLabel guards a value with a word longer than the
// room beside its label, such as a UID: it moves to the line under the label,
// whole, rather than being cut in two.
func TestLongWordGoesUnderItsLabel(t *testing.T) {
	c := &ctx{w: 80, h: 24}
	uid := "2.25.284224769443731037970729722494117778996"
	lines := labeledLines(c, []pair{{"Instance", uid}, {"Size", "2 KiB"}}, 50)
	if len(lines) < 2 || lines[0] != "Instance" || strings.TrimSpace(lines[1]) != uid {
		t.Errorf("the UID is not whole under its label: %q", lines)
	}
}

// TestSplitPanelsGroupsRowsAtItsCuts guards the grouping of an answer's rows:
// a new panel at each cut, rows without a label kept with the row before, and
// a cut after a row starting the next panel there.
func TestSplitPanelsGroupsRowsAtItsCuts(t *testing.T) {
	c := &ctx{w: 120, h: 40}
	ps := []pair{{"Ready", "no"}, {"Blocked by", "a"}, {"", "b"}, {"Series not in step", "3"}, {"Confirm token", "t"}, {"pat-1", "x"}}
	got := splitPanels(c, "Ready", ps, cut{at: "Series not in step", title: "What it does"}, cut{at: "Confirm token", after: true, title: "Targets", wide: true})
	var titles []string
	for _, p := range got {
		titles = append(titles, p.title)
	}
	if strings.Join(titles, ",") != "Ready,What it does,Targets" || !got[2].wide {
		t.Fatalf("the panels are %v (wide %v)", titles, got[len(got)-1].wide)
	}
	if first := strings.Join(got[0].lines(50), "\n"); !strings.Contains(first, "Blocked by  a") || !strings.Contains(first, "            b") {
		t.Errorf("the row without a label did not stay under the one before:\n%s", first)
	}
}

// TestDetailKeysStandInGroups guards the keys under a detail screen's panels:
// grouped under their headings in the order they first appear, those with no
// group under "Keys".
func TestDetailKeysStandInGroups(t *testing.T) {
	groups := keyGroupsOf([]action{{key: "f", group: "Open"}, {key: "c", group: "Change"}, {key: "t", group: "Open"}, {key: "z"}})
	var got []string
	for _, g := range groups {
		keys := ""
		for _, k := range g.keys {
			keys += k.key
		}
		got = append(got, g.heading+":"+keys)
	}
	if strings.Join(got, " ") != "Open:ft Change:c Keys:z" {
		t.Errorf("the groups are %v", got)
	}
}

// TestSpanWordsSaysLengthsPlainly guards the words of a length of time.
func TestSpanWordsSaysLengthsPlainly(t *testing.T) {
	for d, want := range map[time.Duration]string{
		500 * time.Millisecond: "", 45 * time.Second: "45 seconds", 5 * time.Minute: "5 minutes",
		150 * time.Minute: "2 hours 30 minutes", 30 * time.Hour: "30 hours", 72 * time.Hour: "3 days",
	} {
		if got := spanWords(d); got != want {
			t.Errorf("spanWords(%v) = %q, want %q", d, got, want)
		}
	}
}

// TestEnterDoesNothingUnseen guards a detail screen on a terminal too short for
// its actions: the screen says there is more below, and the first enter brings
// the selected action into view and does nothing else. It once did an action
// nobody could see.
func TestEnterDoesNothingUnseen(t *testing.T) {
	r := newRig(t, 100, 14, func(f *fakeserver.Server) { addKeys(f, 1) })
	r.key("2", "enter")
	r.expect("Key k00000000100", "more below")
	r.refuse("> grants")
	before := len(r.m.stack)
	r.send(keyMsg("enter"))
	if len(r.m.stack) != before {
		t.Fatalf("enter opened a screen by an action that was out of sight:\n%s", r.screen())
	}
	r.expect("> grants")
	r.send(keyMsg("enter"))
	r.expect("Grants of key k00000000100")
}

// TestEnterOnAnActionScrolledAwayShowsItFirst guards the two other ways an
// action is out of sight: a value above the actions that holds the characters of
// the selection mark, which once passed for the action, and actions scrolled off
// the top.
func TestEnterOnAnActionScrolledAwayShowsItFirst(t *testing.T) {
	d := detailScreen{heading: "Key k1", body: func(*ctx, any) []string {
		return []string{"Holder  bridge -> pacs", "a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m"}
	}, actions: []action{{key: "g", help: "grants", do: func(*ctx, screen, any) tea.Cmd { return say("done") }}}}
	c := newRig(t, 100, 14, addLab).m.c
	enter := keyMsg("enter")
	next, cmd := d.key(c, enter)
	if cmd != nil {
		t.Fatal("enter did an action below the foot of the screen")
	}
	if _, cmd = next.(detailScreen).key(c, enter); cmd == nil {
		t.Fatal("enter did nothing once the action was in view")
	}
	d.actions = append([]action{}, d.actions...)
	for _, k := range strings.Split("abcdefghijklmnopqrs", "") {
		d.actions = append(d.actions, action{key: k, help: "act " + k, group: "Group " + k, do: d.actions[0].do})
	}
	end, _ := d.key(c, keyMsg("end"))
	if next, cmd = end.(detailScreen).key(c, enter); cmd != nil {
		t.Fatal("enter did an action scrolled off the top")
	}
	if _, cmd = next.(detailScreen).key(c, enter); cmd == nil {
		t.Fatal("enter did nothing once the action was in view again")
	}
}
