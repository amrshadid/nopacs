// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// topicRig is a tenant with no topics yet.
func topicRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	return r
}

// TestTopicAddShowRemoveList guards "topic add", "topic remove", "topic show"
// and "topic list": a row is named by its labels at each level and reaches
// the server as them; add says what it added and what the row held already;
// remove says what it removed and what the row did not hold; show lists the
// row's topics with who added them; list counts the rows that hold each name,
// by level, and --level keeps one level.
func TestTopicAddShowRemoveList(t *testing.T) {
	r := topicRig(t)
	out := mustOut(r, "topic", "add", "lab1", "pat-01/stu-01", "to-check", "batch-3")
	for _, want := range []string{"study pat-01/stu-01 added: batch-3, to-check", "TOPIC", "to-check", "batch-3", "key_fake"} {
		if !strings.Contains(out, want) {
			t.Errorf("add printed %q, want it to say %q", out, want)
		}
	}
	if got := r.fake.TopicsOf("lab1", "pat-01/stu-01"); !slices.Equal(got, []string{"batch-3", "to-check"}) {
		t.Fatalf("the server holds %v, want batch-3 and to-check on the study", got)
	}

	again := mustOut(r, "topic", "add", "lab1", "pat-01/stu-01", "to-check", "extra")
	if !strings.Contains(again, "added: extra (already there: to-check)") {
		t.Errorf("a second add printed %q, want extra added and to-check named as already there", again)
	}
	mustOut(r, "topic", "add", "lab1", "pat-01", "to-check")
	mustOut(r, "topic", "add", "lab1", "pat-01/stu-01/ser-02", "excluded")

	show := mustOut(r, "topic", "show", "lab1", "pat-01/stu-01")
	for _, want := range []string{"Row:", "pat-01/stu-01", "Level:", "study", "ADDED BY", "batch-3", "extra", "to-check"} {
		if !strings.Contains(show, want) {
			t.Errorf("show printed %q, want %q in it", show, want)
		}
	}
	if strings.Contains(show, "excluded") {
		t.Errorf("show of the study printed %q, want no topic of its series (a topic is not inherited)", show)
	}

	list := mustOut(r, "topic", "list", "lab1")
	for _, want := range []string{"TOPIC", "LEVEL", "ROWS", "patient", "study", "series", "excluded"} {
		if !strings.Contains(list, want) {
			t.Errorf("the list is %q, want %q in it", list, want)
		}
	}
	if lines := strings.Split(strings.TrimSpace(list), "\n"); len(lines) != 1+5 {
		t.Errorf("the list has %d lines, want its header and five names (to-check at two levels): %q", len(lines), list)
	}
	only := mustOut(r, "topic", "list", "lab1", "--level", "study")
	if strings.Contains(only, "patient") || strings.Contains(only, "series") || !strings.Contains(only, "to-check") {
		t.Errorf("list --level study is %q, want the study names alone", only)
	}

	rm := mustOut(r, "topic", "remove", "lab1", "pat-01/stu-01", "extra", "never-had")
	if !strings.Contains(rm, "study pat-01/stu-01 removed: extra (it did not hold: never-had)") {
		t.Errorf("remove printed %q, want extra removed and never-had named", rm)
	}
	if got := r.fake.TopicsOf("lab1", "pat-01/stu-01"); !slices.Equal(got, []string{"batch-3", "to-check"}) {
		t.Errorf("the server holds %v after the remove, want batch-3 and to-check", got)
	}
	none := mustOut(r, "topic", "remove", "lab1", "pat-01", "to-check")
	if !strings.Contains(none, "patient pat-01 removed: to-check") || !strings.Contains(none, "no topics on this row") {
		t.Errorf("removing the last topic printed %q, want it said and the row shown empty", none)
	}
}

// TestTopicJSON guards --json of the topic commands: add answers the row and
// the names added, show the row, and list the names under "names" with the
// counts.
func TestTopicJSON(t *testing.T) {
	r := topicRig(t)
	var add struct {
		Added []string `json:"added"`
		Row   struct {
			Level  string `json:"level"`
			Topics []struct {
				Topic string `json:"topic"`
			} `json:"topics"`
		} `json:"row"`
	}
	if err := json.Unmarshal([]byte(mustOut(r, "topic", "add", "lab1", "pat-01", "a-topic", "--json")), &add); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(add.Added, []string{"a-topic"}) || add.Row.Level != "TOPIC_LEVEL_PATIENT" || len(add.Row.Topics) != 1 || add.Row.Topics[0].Topic != "a-topic" {
		t.Errorf("add --json is %+v, want a-topic added to a patient", add)
	}
	var list struct {
		Names []struct {
			Topic string `json:"topic"`
			Level string `json:"level"`
			Rows  string `json:"rows"`
		} `json:"names"`
		More bool `json:"more"`
	}
	if err := json.Unmarshal([]byte(mustOut(r, "topic", "list", "lab1", "--json")), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Names) != 1 || list.Names[0].Topic != "a-topic" || list.Names[0].Rows != "1" || list.More {
		t.Errorf("list --json is %+v, want a-topic on one row", list)
	}
}

// TestTopicRefusals guards what is refused before any request, and what the
// server's refusal looks like: a name that cannot be a topic, the same name
// twice, none, a row that is not labels, and a series without its study never
// reach the server; a row the key may not see is answered not found.
func TestTopicRefusals(t *testing.T) {
	r := topicRig(t)
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"topic", "add", "lab1", "pat-01", "Upper"}, `"Upper" is not a topic`},
		{[]string{"topic", "add", "lab1", "pat-01", "has space"}, `"has space" is not a topic`},
		{[]string{"topic", "add", "lab1", "pat-01", "a", "a"}, `the topic "a" is given twice`},
		{[]string{"topic", "add", "lab1", "pat-01"}, "wrong number of arguments"},
		{[]string{"topic", "add", "lab1", "pat-01//ser", "a"}, "a part is empty"},
		{[]string{"topic", "add", "lab1", "a/b/c/d", "a"}, "is not <patient>"},
		{[]string{"topic", "remove", "lab1", "pat-01", strings.Repeat("x", 65)}, "is not a topic"},
		{[]string{"topic", "list", "lab1", "--level", "instance"}, "--level is patient, study or series"},
	}
	for _, c := range cases {
		if res := r.run(c.args...); res.code != 2 || !strings.Contains(res.stderr, c.want) {
			t.Errorf("%v: exit %d, stderr %q; want exit 2 saying %q", c.args, res.code, res.stderr, c.want)
		}
	}
	many := []string{"topic", "add", "lab1", "pat-01"}
	for i := range 33 {
		many = append(many, "t"+strings.Repeat("x", i))
	}
	if res := r.run(many...); res.code != 2 || !strings.Contains(res.stderr, "at most 32 topics") {
		t.Errorf("33 names: exit %d, stderr %q; want the bound named", res.code, res.stderr)
	}

	r.fake.HideTopicRow("lab1", "pat-hidden")
	for _, verb := range []string{"show", "add", "remove"} {
		args := []string{"topic", verb, "lab1", "pat-hidden"}
		if verb != "show" {
			args = append(args, "a")
		}
		if res := r.run(args...); res.code == 0 || !strings.Contains(res.stderr, "no patient") {
			t.Errorf("%s on a row the key may not see: exit %d, stderr %q; want not found", verb, res.code, res.stderr)
		}
	}
	if got := r.fake.TopicsOf("lab1", "pat-hidden"); len(got) != 0 {
		t.Errorf("a refused add left %v on the hidden row", got)
	}
}

// TestTopicHelpSaysWhatATopicIs guards the help of every topic command: it
// says what a topic is, that it grants nothing, and what a backup keeps and a
// rebuild from storage does not.
func TestTopicHelpSaysWhatATopicIs(t *testing.T) {
	r := topicRig(t)
	for _, verb := range []string{"add", "remove", "show", "list"} {
		out := mustOut(r, "topic", verb, "--help")
		for _, want := range []string{"A topic is a short name", "grants nothing", "not inherited", "backup", "no storage"} {
			if !strings.Contains(out, want) {
				t.Errorf("topic %s --help lacks %q: %s", verb, want, out)
			}
		}
	}
}
