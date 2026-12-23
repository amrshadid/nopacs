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

// topicsBatchSetup is the search's rows with a topic already on the first
// series, so the results show a topic and the form has a name to pick.
func topicsBatchSetup(f *fakeserver.Server) {
	searchSetup(f)
	f.SeedTopics("t000", "pat-a/stu-1/ser-000", "to-check")
}

// TestChangeTopicsOfASearchsRows guards the T key of a search's results and
// the screens behind it: the results show each row's topics; the form names
// the command, refuses nothing typed and a name outside the alphabet or on
// both sides before any call, offers the names in use at the level to pick,
// and sends the preview (validate_only) with what was chosen; the next screen
// says how many rows and which come first and sends nothing until the tenant's
// name is typed; confirmed, the request is the one previewed without
// validate_only, the rows hold the names, and the job opens.
func TestChangeTopicsOfASearchsRows(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, topicsBatchSetup)
		r.key("enter", "enter", "m")
		r.expect("Search attributes of t000")
		r.key("s", "tab")
		r.typeText(`Modality == "MR"`)
		r.key("tab", "tab", "enter")
		r.expect("Search of t000: series", "ser-000")
		if w >= 120 {
			// A narrow screen leaves the last column out.
			r.expect("TOPICS", "to-check")
		}

		r.key("T")
		r.expect("Change the topics of the rows of the search of t000", "Add, names in use", "to-check (1 row)", "Add, new names", "Remove, names in use")
		r.expectJoined(`$ nopacs topic change t000 --level series --query 'Modality == "MR"' --add`)

		// Nothing chosen, and a name outside the alphabet, are refused here.
		r.key("tab", "tab", "enter")
		r.expect("give at least one topic")
		r.key("shift+tab")
		r.typeText("Bad Name")
		r.key("tab", "enter")
		r.expect("is not a topic")
		if n := r.calls("ChangeTopicsBySearch"); n != 0 {
			t.Fatalf("a refused form reached the server: %d calls", n)
		}
		// The name in use is picked, a new one is typed beside it.
		r.key("shift+tab", "ctrl+u")
		r.typeText("fresh-one")
		r.key("shift+tab", "space", "tab", "tab", "enter")
		// The preview is asked first and nothing is changed by it.
		var prev v1.ChangeTopicsBySearchRequest
		lastRequest(t, r, "ChangeTopicsBySearch", &prev)
		if !prev.GetValidateOnly() || prev.GetTenant() != "t000" || prev.GetLevel() != v1.TopicLevel_TOPIC_LEVEL_SERIES ||
			prev.GetQuery() != `Modality == "MR"` || !slices.Equal(prev.GetAdd(), []string{"to-check", "fresh-one"}) || len(prev.GetRemove()) != 0 {
			t.Fatalf("the preview asked %v", &prev)
		}
		r.expect("The search finds 105 series rows now", "Add: to-check, fresh-one", "The first 20: pat-a/stu-1/ser-000", "and 85 more", "Type the tenant")
		if got := r.fake.TopicsOf("t000", "pat-a/stu-1/ser-001"); len(got) != 0 {
			t.Fatalf("the preview put %v on a row", got)
		}

		// Without the tenant's name typed, nothing is sent.
		r.key("enter")
		r.expect("Type the tenant")
		if n := r.calls("ChangeTopicsBySearch"); n != 1 {
			t.Fatalf("%d calls after an unconfirmed enter, want the preview only", n)
		}
		r.typeText("t000")
		r.key("enter")
		var req v1.ChangeTopicsBySearchRequest
		lastRequest(t, r, "ChangeTopicsBySearch", &req)
		if req.GetValidateOnly() || !slices.Equal(req.GetAdd(), []string{"to-check", "fresh-one"}) || req.GetQuery() != `Modality == "MR"` {
			t.Fatalf("the change asked %v", &req)
		}
		r.expect("Job job_1")
		if got := r.fake.TopicsOf("t000", "pat-a/stu-1/ser-001"); !slices.Equal(got, []string{"fresh-one", "to-check"}) {
			t.Errorf("a row holds %v, want fresh-one and to-check", got)
		}
		j := r.fake.Job("t000", "job_1")
		if j.GetTopicsBatch().GetLevel() != "series" || j.GetCounts().GetSeries() != 105 {
			t.Errorf("the job is %v", j)
		}
	})
}

// TestChangeTopicsKeyIsLeftOutWhereItDoesNotApply guards the levels the T key
// is offered at: a patient, a study and a series hold topics, and an instance
// holds none, so a search at that level has no such key.
func TestChangeTopicsKeyIsLeftOutWhereItDoesNotApply(t *testing.T) {
	for _, level := range []v1.SearchLevel{v1.SearchLevel_SEARCH_LEVEL_INSTANCE} {
		if _, ok := topicsBatchLevel(level); ok {
			t.Errorf("level %v can change topics, and an instance holds none", level)
		}
	}
	for _, level := range []v1.SearchLevel{v1.SearchLevel_SEARCH_LEVEL_PATIENT, v1.SearchLevel_SEARCH_LEVEL_STUDY, v1.SearchLevel_SEARCH_LEVEL_SERIES} {
		if _, ok := topicsBatchLevel(level); !ok {
			t.Errorf("level %v cannot change topics, and its rows hold them", level)
		}
	}
}

// TestTheBatchConfirmHoldsTheFirstRowsOnly guards the memory a change of
// topics by search takes in the program: the change is sent as its search,
// and the job reads the rows from the server in pages, so the confirmation
// keeps only the first rows the server names, at most the preview's bound,
// even when a preview answers a hundred thousand of them.
func TestTheBatchConfirmHoldsTheFirstRowsOnly(t *testing.T) {
	r := newRig(t, 120, 40, catalogSetup)
	const rows = 100000
	first := make([]*v1.TopicTarget, rows)
	for i := range first {
		first[i] = &v1.TopicTarget{PatientLabel: fmt.Sprintf("pat-%06d", i)}
	}
	req := &v1.ChangeTopicsBySearchRequest{Tenant: "t000", Level: v1.TopicLevel_TOPIC_LEVEL_PATIENT, Add: []string{"a"}}
	f, ok := newTopicsBatchConfirm(r.m.c, topicsBatchPreviewMsg{prev: &v1.ChangeTopicsBySearchResponse{Rows: rows, First: first}, req: req}).(formScreen)
	if !ok {
		t.Fatal("the confirmation is not a form")
	}
	text := strings.Join(f.intro, "\n")
	if n := strings.Count(text, "pat-"); n != 20 {
		t.Errorf("the confirmation names %d rows, want the first 20: %.300s", n, text)
	}
	if !strings.Contains(text, "The first 20: pat-000000") || !strings.Contains(text, "and 99980 more") || strings.Contains(text, "pat-000020") {
		t.Errorf("the confirmation says %.400s", text)
	}
	if len(text) > 4096 {
		t.Errorf("the confirmation holds %d bytes of text, want it bounded by the first rows", len(text))
	}
}
