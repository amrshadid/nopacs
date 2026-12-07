// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"errors"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestListLoadFailureGivesTheServersReason guards the text under a list that
// did not load: the server's own reason, and whether asking again can help (a
// refusal is answered the same every time).
func TestListLoadFailureGivesTheServersReason(t *testing.T) {
	c := &ctx{w: 80, h: 24}
	denied := fault.New(fault.Denied, "a masked key is never answered an original value")
	text := strings.Join(loadFailure(c, denied), "\n")
	if !strings.Contains(text, "could not load the list: ") || !strings.Contains(text, "never answered an original value") ||
		!strings.Contains(text, "will not fix this") {
		t.Errorf("a refusal gives no reason or promises a retry helps:\n%s", text)
	}
	text = strings.Join(loadFailure(c, errors.New("connection refused")), "\n")
	if !strings.Contains(text, "a later try may work") {
		t.Errorf("a server that did not answer is not told it may be tried again:\n%s", text)
	}
}

// TestTimeColumnsAreNeverCut guards the widths: a column of times keeps its
// widest cell whole at 80 columns, the columns after it giving way.
func TestTimeColumnsAreNeverCut(t *testing.T) {
	cols := []column{{"NAME", 6, 30}, {"NOTE", 6, 40}, {"CREATED", 10, 12}}
	rows := []row{{cells: []string{"first-tenant-name-long", "a note that is long enough to want room", "2026-11-17 15:00:00"}}}
	w := layout(cols, rows, 60)
	if got := w[len(w)-1]; len(w) != 3 || got < len("2026-11-17 15:00:00") {
		t.Errorf("the time column was cut or dropped: widths %v", w)
	}
}

// TestNodesBoxShowsEveryGroupWithFiveReceivers guards the tenant screen at 80
// by 24 with five receivers: the box shows about two and counts the rest, so
// the groups below it, and the screen's purpose, are still on screen.
func TestNodesBoxShowsEveryGroupWithFiveReceivers(t *testing.T) {
	r := newRig(t, 80, 24, func(f *fakeserver.Server) {
		addPeers(f)
		for i := range 4 {
			f.CreateReceiver("lab1", &v1.Receiver{Name: "extra-" + itoa(int64(1000+i)), Enabled: true,
				Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 12000 + int32(i), AeTitle: "X"}}})
		}
	})
	r.key("1", "enter")
	r.expect("─ Nodes ", "more", "─ Waiting ", "Explore", "Data out", "Admin", "What this tenant holds")
}

// TestTenantsListNewIsAAndPurposeFitsTheRole guards the key that makes a
// tenant (a, as everywhere else) and the purpose line said to the caller's
// role: the offer to make a tenant is for an admin only.
func TestTenantsListNewIsAAndPurposeFitsTheRole(t *testing.T) {
	r := newRig(t, 100, 30, addLab)
	r.key("1")
	r.expect("a new", "make a new one")
	r.refuse("n new")
	r = newKeyRig(t, 100, 30, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, addLab)
	r.key("1")
	r.expect("Each tenant is one independent archive")
	r.refuse("make a new one")
}

// TestGrantsPurposeAgreesWithTheForm guards the grants purpose: it names the
// holder and every role the form offers, writer among them.
func TestGrantsPurposeAgreesWithTheForm(t *testing.T) {
	p := placePurposes["tenant/grants"]
	for _, want := range []string{"holder", "reader", "writer", "operator", "admin"} {
		if !strings.Contains(p, want) {
			t.Errorf("the grants purpose does not name %q: %s", want, p)
		}
	}
}

// TestSelectionCountsTheUnion guards the selection's totals: a series marked
// and then its study is the study's files once, and a part left out is taken
// off once.
func TestSelectionCountsTheUnion(t *testing.T) {
	// Entries as they stand when a series was marked, then its study.
	s := selection{tenant: "lab1", entries: []selEntry{
		{ref: "pat-a/stu-1/ser-1", instances: 3, bytes: 30, known: true},
		{ref: "pat-a/stu-1", instances: 10, bytes: 100, known: true},
	}}
	if got := s.totals("lab1"); got.instances != 10 || got.bytes != 100 {
		t.Errorf("a series and its study count %d instances, %d bytes; want 10 and 100", got.instances, got.bytes)
	}
	s.entries = append(s.entries,
		selEntry{ref: "pat-a/stu-1/ser-2", excluded: true, instances: 4, bytes: 40, known: true},
		selEntry{ref: "pat-a/stu-1/ser-2/ins-1", excluded: true, instances: 1, bytes: 10, known: true})
	if got := s.totals("lab1"); got.instances != 6 || got.bytes != 60 {
		t.Errorf("a part left out counts %d instances, %d bytes; want 6 and 60", got.instances, got.bytes)
	}
}

// TestPluralsOfOne guards "1 file", not "1 files", in the download's counts.
func TestPluralsOfOne(t *testing.T) {
	if got := unitFor(1, "files"); got != "file" {
		t.Errorf("unitFor(1, files) = %q", got)
	}
	if got := unitFor(1, "studies"); got != "study" {
		t.Errorf("unitFor(1, studies) = %q", got)
	}
	if got := unitFor(2, "files"); got != "files" {
		t.Errorf("unitFor(2, files) = %q", got)
	}
}

// TestEveryAttributeHasARealExample guards the search form's example: no
// attribute the server lists shows a placeholder where a value belongs.
func TestEveryAttributeHasARealExample(t *testing.T) {
	for _, a := range search.Attributes() {
		g := guideForAttr(&v1.SearchAttribute{Field: a.Keyword, Description: a.Description, Example: a.Example})
		if g.example == "" || g.example == "..." || g.example == "VALUE" {
			t.Errorf("%s has no real example: %q", a.Keyword, g.example)
		}
	}
}

// TestSearchExportShowsTheQuotedCondition guards the export's command: the
// condition is shown as the shell needs it, quoted, so it can be pasted.
func TestSearchExportShowsTheQuotedCondition(t *testing.T) {
	got := paramsCommand("lab1", searchParams{query: `Modality == "MR"`})
	if !strings.Contains(got, `'Modality == "MR"'`) {
		t.Errorf("the condition is not quoted in %q", got)
	}
}

// TestTenantGrantsNameTheHolderOfEachKey guards the grants list of a tenant:
// each line names the key's holder as well as its id, so a person is told
// from a bare identifier.
func TestTenantGrantsNameTheHolderOfEachKey(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) {
		addKeys(f, 1)
		addTenants(f, 1)
		f.AddGrant("k00000000100", tenantScope("t000"), v1.Role_ROLE_OPERATOR)
	})
	r.key("enter", "enter", "g")
	r.expect("Grants on tenant t000", "HOLDER", "holder 0", "k00000000100", "operator")
}

// TestMaskedHomeAccessLineIsWrappedNotCut guards the Access line of a masked
// key at 80 columns: what is withheld from the key is read whole.
func TestMaskedHomeAccessLineIsWrappedNotCut(t *testing.T) {
	r := newKeyRig(t, 80, 30, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, maskedKeySetup(addLab))
	r.expect("Access     reader on tenant lab1; masked key: values read from files are", "           withheld")
}

// TestMaskedKeyIsToldWhyDownloadIsRefused guards the download of a series
// archived as received for a masked key: the reason is said and no request
// goes to the server that could only be refused.
func TestMaskedKeyIsToldWhyDownloadIsRefused(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, maskedKeySetup(func(f *fakeserver.Server) {
		addLab(f)
		f.AddSeries("lab1", &v1.Series{PatientLabel: "pat-u7ltdkd4", StudyLabel: "stu-k9w0p4ra", Label: "ser-asrx", ValuesWithheld: true, InstanceCount: 1,
			ArchiveTime: timestamp(-1)}, mrInstance("ser-asrx", 1))
	}))
	openSeries(r)
	for range 4 {
		if strings.Contains(selectedLine(r), "ser-asrx") {
			break
		}
		r.key("down")
	}
	r.key("D")
	r.expectJoined("no download: a masked key is never answered an original value")
	r.refuse("Download to")
}

// TestSearchResultsSayWhatTheyAreAndTheCommand guards the results screen of a
// search: a purpose line, and the command that makes the same search with its
// condition quoted for the shell.
func TestSearchResultsSayWhatTheyAreAndTheCommand(t *testing.T) {
	r := newRig(t, 100, 30, searchSetup)
	r.key("enter", "enter", "m", "s")
	r.key("tab")
	r.typeText(`Modality == "MR"`)
	r.key("enter", "enter", "enter")
	r.expect("Search of t000: series", "whose headers match your conditions", `$ nopacs search t000 'Modality == "MR"'`)
}

// TestSearchValuesOfAFieldPicksTheField guards v on the results: with no
// field chosen yet it asks which, and lists the values of the field picked.
func TestSearchValuesOfAFieldPicksTheField(t *testing.T) {
	r := newRig(t, 100, 30, searchSetup)
	r.key("enter", "enter", "m", "s", "enter", "enter", "enter", "enter")
	r.expect("Search of t000: series")
	r.key("v")
	r.expect("Field")
	if r.calls("Search") < 1 {
		t.Errorf("nothing was asked")
	}
}

// TestModalityValueIsPickedFromTheArchivesOwn guards the condition form on a
// text attribute: the values the archive holds are offered to pick from (read
// with one facet request), and the difference between "is" and "is exactly"
// is explained.
func TestModalityValueIsPickedFromTheArchivesOwn(t *testing.T) {
	r := newRig(t, 100, 30, searchSetup)
	r.key("enter", "enter", "m", "enter")
	r.expect("Add a condition on Modality", "is exactly")
	if got := r.fake.SearchRequests(); len(got) == 0 || got[len(got)-1].GetFacet() != "Modality" {
		t.Errorf("the archive's values of Modality were not read: %v", got)
	}
	r.key("tab")
	r.expect("MR", "CT")
}
