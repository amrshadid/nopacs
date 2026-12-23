// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestSearchSaysRowsMayBeLeftOut guards how a search whose answer says the
// rows archived as received may be left out (originals_may_be_omitted, a
// masked key's search while the tenant's mask is off) is shown: "nopacs
// search --json" writes originalsMayBeOmitted true in its document, the text
// form writes one line saying so beside the table, and the assistant's
// search tool answers the member and the note, even with no row, so an empty
// answer is not read as the tenant holding none; an answer without it shows
// neither, and its JSON holds no such member.
func TestSearchSaysRowsMayBeLeftOut(t *testing.T) {
	r := maskedRig(t)
	r.fake.SetSearchRows(nil, nil, []*v1.Series{{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "ser-01", Modality: "MR"}})
	const line = "rows archived as received, if the tenant holds any, are left out of this answer"

	plain := r.must("search", "lab1")
	if strings.Contains(plain.stderr, line) {
		t.Errorf("an answer that left nothing out says it did: %q", plain.stderr)
	}
	if out := mustOut(r, "search", "lab1", "--json"); strings.Contains(out, "originalsMayBeOmitted") {
		t.Errorf("an answer that left nothing out writes the member: %s", out)
	}

	r.fake.SetSearchOriginalsOmitted(true)
	text := r.must("search", "lab1")
	if !strings.Contains(text.stderr, line) || !strings.Contains(text.stdout, "ser-01") {
		t.Errorf("the text form: stdout %q, stderr %q; want the row and the line %q", text.stdout, text.stderr, line)
	}
	var doc map[string]any
	out := mustOut(r, "search", "lab1", "--json")
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("the JSON form does not parse: %v\n%s", err, out)
	}
	if doc["originalsMayBeOmitted"] != true || len(doc["series"].([]any)) != 1 {
		t.Errorf("the JSON form is %s; want originalsMayBeOmitted true beside the one row", out)
	}

	m := startMCP(t, r.env)
	r.fake.SetSearchRows(nil, nil, nil)
	answer, isErr := m.tool("search", `{"tenant":"lab1"}`)
	if isErr {
		t.Fatalf("search: %s", answer)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(answer), &got); err != nil {
		t.Fatalf("the tool's answer does not parse: %v\n%s", err, answer)
	}
	if got["originalsMayBeOmitted"] != true || !strings.Contains(got["note"].(string), line) || len(got["series"].([]any)) != 0 {
		t.Errorf("the tool answers %s; want originalsMayBeOmitted true, the note and no row", answer)
	}
}
