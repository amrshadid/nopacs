// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strconv"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
)

// TestChangesOfWritesEachNamedField guards changesOf: a field the mask
// names and the change alters is told before and after; one it names and
// leaves alone is not told; a credential named is told only as replaced,
// and one inside a message named whole too; nothing of a secret's value
// is in any change.
func TestChangesOfWritesEachNamedField(t *testing.T) {
	t.Parallel()
	before := &v1.Sender{Name: "pacs", Enabled: true, MaxAssociations: 2,
		Type: &v1.Sender_Stow{Stow: &v1.StowSender{Url: "https://a.example/dicom-web", CredentialSet: true}}}
	after := &v1.Sender{Name: "pacs", Enabled: false, MaxAssociations: 2,
		Type: &v1.Sender_Stow{Stow: &v1.StowSender{Url: "https://b.example/dicom-web", CredentialSet: true}}}
	req := &v1.Sender{Name: "pacs", Type: &v1.Sender_Stow{Stow: &v1.StowSender{Url: "https://b.example/dicom-web", Credential: "the-token"}}}
	got := changesOf(before, after, req, []string{"enabled", "max_associations", "stow.url", "stow.credential"})
	want := []fieldChange{
		{path: "enabled", before: "true", after: "false"},
		{path: "stow.url", before: "https://a.example/dicom-web", after: "https://b.example/dicom-web"},
		{path: "stow.credential", replaced: true},
	}
	if len(got) != len(want) {
		t.Fatalf("changes %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("change %d: %+v, want %+v", i, got[i], want[i])
		}
	}
	// A message named whole: its secret told by name only.
	whole := changesOf(before, after, req, []string{"stow"})
	var named bool
	for _, ch := range whole {
		if strings.Contains(ch.before+ch.after, "the-token") {
			t.Errorf("a change holds the secret: %+v", ch)
		}
		named = named || (ch.path == "stow.credential" && ch.replaced)
	}
	if !named {
		t.Errorf("the credential inside the message named whole is not told: %+v", whole)
	}
}

// TestWithChangesKeepsTheBound guards withChanges: changes that fit are a
// pair of details each; more than the entry's bound holds become one list
// with its count, its SHA-256 and numbered pieces, and the entry never
// holds more than access.MaxRequestDetails details.
func TestWithChangesKeepsTheBound(t *testing.T) {
	t.Parallel()
	base := map[string]string{"update_mask": "a"}
	few := withChanges(base, []fieldChange{{path: "a", before: "1", after: "2"}, {path: "s", replaced: true}})
	if few["a_before"] != "1" || few["a_after"] != "2" || few["s"] != "replaced" || few["update_mask"] != "a" {
		t.Errorf("few: %v", few)
	}
	var many []fieldChange
	for i := range 40 {
		many = append(many, fieldChange{path: "field" + strconv.Itoa(i), before: strings.Repeat("b", 30), after: strings.Repeat("a", 30)})
	}
	out := withChanges(base, many)
	if len(out) > access.MaxRequestDetails {
		t.Errorf("%d details, past the bound %d", len(out), access.MaxRequestDetails)
	}
	if out[detailFieldsChanged+"_count"] != "40" || len(out[detailFieldsChanged+"_sha256"]) != 64 || !strings.HasPrefix(out[detailFieldsChanged+"_1"], "field0: ") {
		t.Errorf("many: %v", out)
	}
	if _, kept := base["a_before"]; kept {
		t.Error("the caller's details were changed")
	}
}
