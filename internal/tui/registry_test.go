// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// placeSamples are the names a place is opened with in the rig, by the kind
// of thing it shows: names the lab fixture holds, so a place that opens one
// row of its list finds it.
var placeSamples = map[string]placeArgs{
	"storage":          {name: "main"},
	"receiver":         {name: "scanner1"},
	"sender":           {name: "pacs1"},
	"node":             {name: "pacs-lab"},
	"patient":          {name: "pat-u7ltdkd4"},
	"topic row":        {name: "pat-u7ltdkd4/stu-k9w0p4ra"},
	"held":             {name: "q-0001"},
	"profile":          {name: "research"},
	"key":              {name: "k00000000100"},
	"reception":        {name: "rc-1"},
	"job":              {name: "job-1"},
	"correction":       {name: "cor-1"},
	"rejection":        {name: "rej-1"},
	"hold":             {name: "hold-1"},
	"package":          {name: "pkg-1"},
	"study link":       {name: "slink-1"},
	"prepared study":   {name: "stu_aaaaaaaaaaaaaaaa"},
	"prepared patient": {name: "pat_aaaaaaaaaaaaaaaa"},
	"snapshot":         {name: "snap-1"},
	"rule":             {name: "review"},
	"transfer":         {name: "xfer-1"},
	"template":         {name: "ACME Imaging", other: "Scan One"},
	"webhook":          {name: "hook"},
}

// placeFixture is the lab with one of each thing a place shows: a node, a
// key, a reception, a job, a correction and a hold beside its receiver,
// sender, storage, profile, catalog and held file.
func placeFixture(f *fakeserver.Server) {
	addPeers(f)
	addKeys(f, 1)
	f.AddNode("lab1", &v1.Node{Name: "pacs-lab", Receiver: "scanner1"})
	f.AddWebhook("lab1", "hook", "https://h.example/in")
	f.AddReception("lab1", &v1.Reception{Id: "rc-1", Receiver: "scanner1", Step: v1.ReceptionStep_RECEPTION_STEP_DONE, StartTime: timestamp(-1)})
	f.AddJob("lab1", &v1.Job{Id: "job-1", State: v1.JobState_JOB_STATE_DONE, CreateTime: timestamp(-1)})
	f.AddCorrection("lab1", &v1.Correction{Id: "cor-1", Kind: v1.CorrectionKind_CORRECTION_KIND_RELABEL, State: v1.CorrectionState_CORRECTION_STATE_COMMITTED})
	f.AddRejection("lab1", &v1.Rejection{Id: "rej-1", Title: v1.RejectionTitle_REJECTION_TITLE_QUALITY, State: v1.RejectionState_REJECTION_STATE_APPLIED,
		Receiver: "scanner1", CallerAeTitle: "CT1", Received: timestamp(-1), CorrectionIds: []string{"cor-1"},
		Counts: []*v1.RejectionOutcomeCount{{Outcome: v1.RejectionOutcome_REJECTION_OUTCOME_APPLIED, Count: 1}}},
		&v1.RejectionTarget{Level: "series", Uid: "2.25.1", PatientLabel: "pat-u7ltdkd4", StudyLabel: "stu-k9w0p4ra", SeriesLabel: "ser-d1abc",
			Outcome: v1.RejectionOutcome_REJECTION_OUTCOME_APPLIED, CorrectionId: "cor-1"})
	f.AddRetentionRule("lab1", &v1.RetentionRule{Name: "review", Action: v1.RetentionAction_RETENTION_ACTION_REVIEW, DisposeAfter: &v1.RetentionPeriod{Days: 1}})
	f.AddPixelTemplate("lab1", &v1.PixelTemplate{Manufacturer: "ACME Imaging", Model: "Scan One", Rows: 480, Columns: 640,
		Rectangles: []*v1.PixelRectangle{{X: 0, Y: 0, Width: 640, Height: 40}}})
	f.AddHold("lab1", &v1.Hold{Id: "hold-1", Reason: "a study under review", State: v1.HoldState_HOLD_STATE_ACTIVE})
	f.AddDataset("lab1", &v1.Dataset{Id: "snap-1", CreateTime: timestamp(-1), Description: "training set"},
		&v1.ResolvedDatasetMember{State: v1.DatasetMemberState_DATASET_MEMBER_STATE_CURRENT, Member: &v1.DatasetMember{SopInstanceUid: "2.25.5", Revision: 1, Size: 10, Sha256: "ab"}})
	f.AddStudyLink("lab1", &v1.StudyLink{Id: "slink-1", State: v1.StudyLinkState_STUDY_LINK_STATE_OPEN, Study: "pat-u7ltdkd4/stu-k9w0p4ra", StudyUid: "2.25.1",
		CreateTime: timestamp(-1), ExpireTime: timestamp(24), KeyId: "k1"})
	f.AddPreparedPatient("lab1", &v1.PreparedPatient{Id: "pat_aaaaaaaaaaaaaaaa", Label: "S-001", State: v1.PreparedState_PREPARED_STATE_WAITING, CreateTime: timestamp(-1), ExpireTime: timestamp(24), Etag: "e1"})
	f.AddPreparedStudy("lab1", &v1.PreparedStudy{Id: "stu_aaaaaaaaaaaaaaaa", PatientId: "pat_aaaaaaaaaaaaaaaa", PatientLabel: "S-001", StudyLabel: "S-001-MR1",
		State: v1.PreparedState_PREPARED_STATE_WAITING, CreateTime: timestamp(-1), ExpireTime: timestamp(24), Etag: "e2"})
	f.AddPackage("lab1", &v1.DownloadPackage{Id: "pkg-1", State: v1.PackageState_PACKAGE_STATE_READY, Format: v1.PackageFormat_PACKAGE_FORMAT_TAR, Files: 3, Bytes: 4096,
		Parts: 1, CreateTime: timestamp(-1), ExpireTime: timestamp(24), KeyId: "k1", Description: "for the viewer"})
	f.AddTransfer("lab1", &v1.Transfer{Job: &v1.Job{Id: "xfer-1", State: v1.JobState_JOB_STATE_DONE, CreateTime: timestamp(-1)}, PatientLabel: "pat-u7ltdkd4", TargetTenant: "lab2",
		Step: v1.TransferStep_TRANSFER_STEP_ENDED, Items: &v1.TransferItemCounts{}})
}

// argsFor are the arguments a place is opened with in the rig.
func argsFor(p Place) placeArgs {
	a := placeArgs{tenant: "lab1"}
	kind := p.thing
	if kind == "" {
		// A place under a thing is opened with that thing's name.
		for q := p; q.Parent != ""; {
			parent, ok := placeByID(q.Parent)
			if !ok {
				break
			}
			if parent.thing != "" {
				kind = parent.thing
				break
			}
			q = parent
		}
	}
	if s, ok := placeSamples[kind]; ok {
		a.name, a.other = s.name, s.other
	}
	switch {
	case p.ID == "tenant/study-link/new":
		a.name = "pat-u7ltdkd4/stu-k9w0p4ra"
	case strings.HasPrefix(p.ID, "tenant/study-link"):
		// The link's own name, not a study's path.
	case strings.HasPrefix(p.ID, "tenant/study"), strings.HasPrefix(p.ID, "tenant/series"), p.ID == "tenant/ingest":
		a.name = "pat-u7ltdkd4/stu-k9w0p4ra/ser-d1abc"
	case strings.HasPrefix(p.ID, "tenant/receiver/route"):
		a.name, a.other = "scanner1", "1"
	case strings.HasPrefix(p.ID, "tenant/receptions/of"):
		a.name = "scanner1"
	case strings.HasPrefix(p.ID, "tenant/profile/"):
		a.name = "research"
	}
	return a
}

// placeOpenGaps are the places the rig cannot open whole yet, each with the
// work that closes the gap: the test fails on any other place that does not
// open, and on an entry here that has started to open.
var placeOpenGaps = map[string]string{}

// openedPlace opens a place in a fresh rig at a size and says what went
// wrong, if anything: the place on top, its title, its command, its help.
func openedPlace(t *testing.T, p Place, w, h int) []string {
	t.Helper()
	r := newRig(t, w, h, placeFixture)
	a := argsFor(p)
	before := r.fake.Requests()
	r.exec(openPlace(r.m.c, p, a))
	r.record()
	var bad []string
	top := r.m.top()
	ref, tagged := r.m.c.placeOf(top.sid())
	switch {
	case tagged && ref.id == p.ID:
	case tagged && p.thing != "" && ref.id == p.Parent:
		bad = append(bad, "its list opened but the row "+a.name+" was not found")
	default:
		bad = append(bad, fmt.Sprintf("the screen on top is %T (place %q), not the place", top, ref.id))
		return bad
	}
	if want := fill(strings.Split(p.Title, "{name}")[0], a); !strings.Contains(top.title(r.m.c), strings.TrimSpace(want)) {
		bad = append(bad, fmt.Sprintf("the title %q does not hold %q", top.title(r.m.c), want))
	}
	if p.Command != "" {
		words := strings.Fields(fill(p.Command, a))
		path := strings.Join(words[:min(3, len(words))], " ")
		if got := r.m.commandOf(top); !strings.HasPrefix(got, path) {
			bad = append(bad, fmt.Sprintf("the command shown is %q, the place names %q", got, p.Command))
		}
	}
	// A list or a detail whose place reads (its first method lists or gets)
	// asks the server as it opens; home has asked already, at the start.
	reads := len(p.Methods) > 0 && (strings.Contains(p.Methods[0], ".List") || strings.Contains(p.Methods[0], ".Get"))
	if _, isForm := top.(formScreen); !isForm && reads && p.ID != "home" && r.fake.Requests() == before {
		bad = append(bad, "it made no call")
	}
	r.key("?")
	if hs, ok := r.m.top().(helpScreen); ok {
		seen := map[string]bool{}
		own := map[string]string{}
		for _, k := range top.keys() {
			own[k.key] = k.what
		}
		for _, k := range hs.entries {
			if seen[k.key] {
				bad = append(bad, "its help names the key "+k.key+" twice")
			}
			seen[k.key] = true
			// A line is the screen's own words for the key: no other
			// screen's words for the same letter are joined to them, and
			// no clause is said twice.
			if what, ok := own[k.key]; ok && what != k.what {
				bad = append(bad, fmt.Sprintf("its help says %q for %s, the screen says %q", k.what, k.key, what))
			}
			clauses := map[string]bool{}
			for _, cl := range strings.Split(k.what, ": ") {
				if cl = strings.ToLower(strings.TrimSpace(cl)); clauses[cl] {
					bad = append(bad, fmt.Sprintf("its help line for %s says %q twice", k.key, cl))
				}
				clauses[cl] = true
			}
		}
	}
	return bad
}

// TestEveryPlaceOpens guards the registry against the screens: each place
// opened in the rig over the lab fixture, at 80 by 24 and at 200 by 50, puts
// itself on top, with its title, the command its place names and a help page
// that names no key twice, and a list or a detail asks the server. A gap is
// listed with the work that closes it.
func TestEveryPlaceOpens(t *testing.T) {
	found := map[string]bool{}
	for _, s := range sizes {
		for _, p := range registry() {
			bad := openedPlace(t, p, s.w, s.h)
			_, listed := placeOpenGaps[p.ID]
			switch {
			case len(bad) > 0 && !listed:
				t.Errorf("%dx%d %s: %s", s.w, s.h, p.ID, strings.Join(bad, "; "))
			case len(bad) > 0:
				found[p.ID] = true
			}
		}
	}
	for id, gap := range placeOpenGaps {
		if !found[id] {
			t.Errorf("%s opens now: remove it from the gaps (%s)", id, gap)
		}
	}
}

// TestPlacesCallWhatTheyName guards the methods the registry names: every one
// is a method of the contract, and together they are exactly what the
// package's code calls, so the reference of the screens and the surfaces
// table cannot claim a call no screen makes, nor miss one.
func TestPlacesCallWhatTheyName(t *testing.T) {
	named := map[string]bool{}
	for _, p := range registry() {
		for _, m := range p.Methods {
			named[m] = true
			svc, method, ok := strings.Cut(m, ".")
			d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName("nopacs.v1." + svc))
			if !ok || err != nil {
				t.Errorf("%s names %s, which is not a service of the contract", p.ID, m)
				continue
			}
			if sd, isSvc := d.(protoreflect.ServiceDescriptor); !isSvc || sd.Methods().ByName(protoreflect.Name(method)) == nil {
				t.Errorf("%s names %s, which is not a method of the contract", p.ID, m)
			}
		}
	}
	called, err := testkit.SourceCalls(".")
	if err != nil {
		t.Fatal(err)
	}
	var missing, extra []string
	for m := range called {
		if !named[m] {
			missing = append(missing, m)
		}
	}
	for m := range named {
		if !called[m] {
			extra = append(extra, m)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 {
		t.Errorf("the code calls methods no place names: %s", strings.Join(missing, ", "))
	}
	if len(extra) > 0 {
		t.Errorf("places name methods the code never calls: %s", strings.Join(extra, ", "))
	}
}

// reservedGaps are the keys that use a reserved letter for another verb,
// by the letter and its words. It is empty and stays empty: a reserved letter
// means its verb on every screen, so a new verb takes another key.
var reservedGaps = map[string]string{}

// TestReservedGapsStayEmpty guards the rule that no key may use a reserved
// letter for another verb: an entry added to the exception list fails here.
func TestReservedGapsStayEmpty(t *testing.T) {
	if len(reservedGaps) != 0 {
		t.Fatalf("reservedGaps must stay empty, it lists %d keys", len(reservedGaps))
	}
}

// TestReservedLettersMeanOneThing guards the letter table over every place:
// a reserved letter's words begin with its verb, on a screen's keys and on
// its rows' actions, and no place drawn as an action of its parent uses a
// reserved letter for anything but its verb.
func TestReservedLettersMeanOneThing(t *testing.T) {
	check := func(where string, k keyHelp) {
		if keepsReserved(k) {
			return
		}
		id := k.key + " " + k.what
		t.Errorf("%s: %q uses the reserved letter %s, which means %q", where, id, k.key, reservedLetters[k.key])
	}
	for _, p := range registry() {
		if p.Key != "" {
			check(p.Parent, keyHelp{p.Key, p.Words})
		}
		r := newRig(t, 200, 50, placeFixture)
		r.exec(openPlace(r.m.c, p, argsFor(p)))
		top := r.m.top()
		if top.editing() {
			continue
		}
		for _, k := range top.keys() {
			check(p.ID, k)
		}
		if l, ok := top.(listScreen); ok {
			for _, a := range l.actions {
				check(p.ID+" (row)", keyHelp{a.key, a.help})
			}
		}
	}
}

// TestPlacesAreWhole guards the registry's own shape: ids are unique, every
// parent is a place, every place under a tenant has a tenant in its command,
// a place with a letter has a group, and no two places share a letter on one
// parent.
func TestPlacesAreWhole(t *testing.T) {
	seen := map[string]bool{}
	letters := map[string]string{}
	for _, p := range registry() {
		if seen[p.ID] {
			t.Errorf("%s is two places", p.ID)
		}
		seen[p.ID] = true
		if p.Parent != "" {
			if _, ok := placeByID(p.Parent); !ok {
				t.Errorf("%s: its parent %s is not a place", p.ID, p.Parent)
			}
		}
		if strings.HasPrefix(p.ID, "tenant/") && p.Command != "" && !strings.Contains(p.Command, "{tenant}") && !strings.Contains(p.Command, "grant ") {
			t.Errorf("%s: its command %q names no tenant", p.ID, p.Command)
		}
		if p.Key != "" {
			if p.Group == "" {
				t.Errorf("%s has the letter %s but no group", p.ID, p.Key)
			}
			if other, dup := letters[p.Parent+" "+p.Key]; dup {
				t.Errorf("%s and %s share the letter %s", other, p.ID, p.Key)
			}
			letters[p.Parent+" "+p.Key] = p.ID
		}
		if p.open == nil {
			t.Errorf("%s opens nothing", p.ID)
		}
	}
	if got := Places(); len(got) != len(registry()) || !slices.EqualFunc(got, registry(), func(a, b Place) bool { return a.ID == b.ID }) {
		t.Error("Places is not the registry in its order")
	}
}

// describedKeys are the keys a screen's own list names, with "up/down" and
// "1-9" taken apart, and the keys every screen has.
func describedKeys(s screen) map[string]bool {
	out := map[string]bool{"/": true, "?": true, "q": true}
	for _, k := range s.keys() {
		for part := range strings.SplitSeq(k.key, "/") {
			out[part] = true
		}
		if from, to, ok := strings.Cut(k.key, "-"); ok && len(from) == 1 && len(to) == 1 {
			for ch := from[0]; ch <= to[0]; ch++ {
				out[string(ch)] = true
			}
		}
	}
	return out
}

// undescribedGaps are the letters a screen acts on without naming them,
// by place and letter, each with the work that names or drops it.
var undescribedGaps = map[string]string{}

// TestEveryHandledKeyIsDescribed guards the other half of the help pages:
// on every place, a letter or digit the screen does not name does nothing
// (no other screen, no request), so what a person can press is what the
// footer and the help page list.
func TestEveryHandledKeyIsDescribed(t *testing.T) {
	var probe []string
	for ch := 'a'; ch <= 'z'; ch++ {
		probe = append(probe, string(ch), strings.ToUpper(string(ch)))
	}
	for ch := '0'; ch <= '9'; ch++ {
		probe = append(probe, string(ch))
	}
	found := map[string]bool{}
	probed, places := 0, 0
	defer func() { t.Logf("%d keys probed on %d places", probed, places) }()
	for _, p := range registry() {
		open := func() *rig {
			r := newRig(t, 120, 40, placeFixture)
			r.exec(openPlace(r.m.c, p, argsFor(p)))
			return r
		}
		r := open()
		if r.m.top().editing() {
			continue
		}
		known := describedKeys(r.m.top())
		places++
		for _, key := range probe {
			if known[key] {
				continue
			}
			probed++
			top, asked := r.m.top().sid(), r.fake.Requests()
			// send, not key: the rig's letter translation on a tenant's screen
			// would hide a letter that still does something there.
			r.send(keyMsg(key))
			if r.m.top().sid() == top && r.fake.Requests() == asked {
				continue
			}
			id := p.ID + " " + key
			if _, listed := undescribedGaps[id]; listed {
				found[id] = true
			} else {
				t.Errorf("%s: the key %s does something its screen does not name", p.ID, key)
			}
			r = open()
		}
	}
	for id, gap := range undescribedGaps {
		if !found[id] {
			t.Errorf("%q is named or does nothing now: remove it from the gaps (%s)", id, gap)
		}
	}
}

// nonSharedLetters are the letters TestOnlySharedLettersDoAnything probes:
// every letter but the shared action set and the universal keys (q, j, k).
func nonSharedLetters() []string {
	var probe []string
	for ch := 'a'; ch <= 'z'; ch++ {
		for _, s := range []string{string(ch), strings.ToUpper(string(ch))} {
			if !sharedLetters[s] && !strings.Contains("qjk", s) {
				probe = append(probe, s)
			}
		}
	}
	return probe
}

// TestOnlySharedLettersDoAnything guards the arrows-and-enter rule across
// every screen that takes no text: a letter outside the shared action set
// (a add, e change, d remove, t test, u undo) and the universal keys (q, ?, /,
// j and k) neither opens a screen nor makes a request, so every place is
// reached by the arrows and enter, from the screen's action list or the menu
// that tab opens. Each place is probed, and so is the screen enter opens from
// it and the one each entry of its tab menu opens.
func TestOnlySharedLettersDoAnything(t *testing.T) {
	probe := nonSharedLetters()
	probed := 0
	// probeScreen opens a screen with the keys, and tries every letter on it.
	probeScreen := func(name string, p Place, keys []string) {
		open := func() *rig {
			r := newRig(t, 120, 40, placeFixture)
			r.exec(openPlace(r.m.c, p, argsFor(p)))
			for _, k := range keys {
				r.send(keyMsg(k))
			}
			return r
		}
		r := open()
		if r.m.top().editing() {
			return
		}
		for _, key := range probe {
			probed++
			top, asked := r.m.top().sid(), r.fake.Requests()
			r.send(keyMsg(key))
			if r.m.top().sid() == top && r.fake.Requests() == asked {
				continue
			}
			t.Errorf("%s: the letter %s changes the place or asks the server", name, key)
			r = open()
		}
	}
	for _, p := range registry() {
		probeScreen(p.ID, p, nil)
		// The screen enter opens, and each entry of the tab menu.
		r := newRig(t, 120, 40, placeFixture)
		r.exec(openPlace(r.m.c, p, argsFor(p)))
		if r.m.top().editing() {
			continue
		}
		root := r.m.top().sid()
		r.send(keyMsg("enter"))
		if r.m.top().sid() != root {
			probeScreen(p.ID+" > enter", p, []string{"enter"})
		}
		r = newRig(t, 120, 40, placeFixture)
		r.exec(openPlace(r.m.c, p, argsFor(p)))
		r.send(keyMsg("tab"))
		if menu, ok := r.m.top().(rowMenu); ok {
			for i := range menu.acts {
				keys := []string{"tab"}
				for range i {
					keys = append(keys, "down")
				}
				probeScreen(p.ID+" > tab "+menu.acts[i].help, p, append(keys, "enter"))
			}
		}
	}
	t.Logf("%d letters probed", probed)
}
