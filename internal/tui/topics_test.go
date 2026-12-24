// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// topicsSetup is the catalog with topics already in use on a study, so a
// patient's add form has names to pick.
func topicsSetup(f *fakeserver.Server) {
	catalogSetup(f)
	f.SeedTopics("t000", "pat-a/stu-1", "to-check", "batch-3")
	f.SeedTopics("t000", "pat-b", "to-check")
}

// TestTopicsOfARowAreAddedAndRemovedFromTheCatalog guards the k key of the
// catalog and the screens behind it: the row's topics are shown with the
// command that shows them; the add form shows the command, refuses a name
// outside the alphabet before any call, offers the names in use at the row's
// level to pick (and not the ones the row holds), takes new names typed
// beside the picked one, and reaches the server with the picked and the typed
// names; the remove form offers only what the row holds, with the topic under
// the cursor marked, and removes it; and the list of names counts the rows.
func TestTopicsOfARowAreAddedAndRemovedFromTheCatalog(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, topicsSetup)
		r.key("enter", "enter", "c")
		r.expect("Patients of t000", "pat-a")
		r.key("k")
		r.expect("Topics of pat-a", "this row holds no topic", "$ nopacs topic show t000 pat-a")

		r.key("a")
		r.expect("Add topics to pat-a", "Topics in use", "to-check (1 row)", "New topics", "$ nopacs topic add t000 pat-a NAME...")
		r.key("tab")
		r.typeText("Bad Name")
		r.key("enter")
		r.expect("is not a topic")
		if n := r.calls("AddTopics"); n != 0 {
			t.Fatalf("a refused name reached the server: %d AddTopics calls", n)
		}

		// The name in use is picked, a new one is typed beside it.
		r.key("ctrl+u")
		r.typeText("fresh-one")
		r.key("shift+tab", "space", "enter")
		r.expect("$ nopacs topic add t000 pat-a to-check fresh-one")
		r.key("enter")
		r.expect("added fresh-one, to-check to pat-a", "Topics of pat-a", "fresh-one", "to-check", "undo: nopacs topic remove t000 pat-a")
		if got := r.fake.TopicsOf("t000", "pat-a"); !slices.Equal(got, []string{"fresh-one", "to-check"}) {
			t.Fatalf("the server holds %v on pat-a, want fresh-one and to-check", got)
		}

		// Removing starts with the topic under the cursor marked.
		r.key("d")
		r.expect("Remove topics from pat-a", "Topics to remove", "$ nopacs topic remove t000 pat-a fresh-one")
		r.refuse("batch-3")
		r.key("enter")
		r.expect("removed fresh-one from pat-a")
		if got := r.fake.TopicsOf("t000", "pat-a"); !slices.Equal(got, []string{"to-check"}) {
			t.Fatalf("the server holds %v on pat-a after the remove, want to-check", got)
		}
	})
}

// TestTopicNamesAreListedWithTheirRows guards the topic names place: the
// names in use with their level and how many rows hold each, and the command
// that lists them.
func TestTopicNamesAreListedWithTheirRows(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, topicsSetup)
		r.exec(openPlace(r.m.c, mustPlace(t, "tenant/topics"), placeArgs{tenant: "t000"}))
		r.expect("Topics of t000", "TOPIC", "LEVEL", "ROWS", "to-check", "patient", "study", "batch-3", "$ nopacs topic list t000")
		var rows []string
		for _, ln := range r.lines() {
			if strings.Contains(ln, "to-check") && (strings.Contains(ln, "patient") || strings.Contains(ln, "study")) {
				rows = append(rows, strings.Join(strings.Fields(ln), " "))
			}
		}
		if len(rows) != 2 {
			t.Errorf("to-check is listed %d times (%v), want once at the patient level and once at the study level", len(rows), rows)
		}
	})
}

// TestAReaderSeesTopicsButIsOfferedNoChange guards the keys of the row's
// topics: a reader on the tenant reads them but is offered neither add nor
// remove, as the server refuses both to a reader.
func TestAReaderSeesTopicsButIsOfferedNoChange(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_READER}}, topicsSetup)
	r.key("enter", "enter", "c", "k")
	r.expect("Topics of pat-a")
	for _, key := range []string{"a add topics", "d remove topics"} {
		r.refuse(key)
	}
	r.key("a")
	r.refuse("Add topics to")
}

// TestTopicFormsReadEveryNameInUse guards the names a topic form offers: they
// are read page after page, so a tenant with more names than one page holds
// is offered all of them and not told the list was cut; and the reading
// stops at its bound, saying so, however many names the tenant holds.
func TestTopicFormsReadEveryNameInUse(t *testing.T) {
	for _, c := range []struct {
		seeded, want int
		cut          bool
	}{
		{pageSize*2 + 50, pageSize*2 + 50, false},
		{maxTopicChoices + 5, maxTopicChoices, true},
	} {
		t.Run(fmt.Sprint(c.seeded), func(t *testing.T) {
			r := newRig(t, 120, 40, func(f *fakeserver.Server) {
				catalogSetup(f)
				for i := range c.seeded {
					f.SeedTopics("t000", fmt.Sprintf("pat-x%04d", i), fmt.Sprintf("name-%04d", i))
				}
			})
			before := r.calls("ListTopicNames")
			names, cut, err := topicNamesUpTo(t.Context(), r.m.c.client, "t000", v1.TopicLevel_TOPIC_LEVEL_PATIENT)
			if err != nil {
				t.Fatal(err)
			}
			if len(names) != c.want || cut != c.cut {
				t.Fatalf("read %d names, cut %v; want %d, cut %v", len(names), cut, c.want, c.cut)
			}
			if last := names[len(names)-1].GetTopic(); last != fmt.Sprintf("name-%04d", c.want-1) {
				t.Errorf("the last name read is %s", last)
			}
			if got, want := r.calls("ListTopicNames")-before, (c.want+pageSize-1)/pageSize; got != want {
				t.Errorf("%d pages asked, want %d", got, want)
			}
		})
	}
}

// TestTopicNamesStopAtTheirPageBound guards the bound on the pages a topic
// form reads: a server that answers every page empty with a next token is
// asked ten pages, and the form is told the names were cut.
func TestTopicNamesStopAtTheirPageBound(t *testing.T) {
	asked := 0
	names, cut, err := topicNamesPaged(func(string) (*v1.ListTopicNamesResponse, error) {
		asked++
		if asked > 100 {
			t.Fatal("the reading of names does not stop")
		}
		return &v1.ListTopicNamesResponse{NextPageToken: "more"}, nil
	})
	if err != nil || len(names) != 0 || !cut || asked != maxTopicChoicePages {
		t.Fatalf("read %d names, cut %v, %v, in %d pages; want none, cut, in %d pages", len(names), cut, err, asked, maxTopicChoicePages)
	}
}
