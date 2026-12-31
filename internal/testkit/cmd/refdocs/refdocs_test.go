// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/tui"
)

// TestSettingBoundsHoldInTheCatalog guards the ranges the settings page prints:
// each setting's own rule must accept the least and the most the page names
// and refuse the value just outside each, so the page cannot print a bound the
// server does not hold.
func TestSettingBoundsHoldInTheCatalog(t *testing.T) {
	t.Parallel()
	table := settings.MustBuiltin()
	for name, b := range settingBounds {
		def, ok := table.Lookup(name)
		if !ok {
			t.Errorf("%s: no such setting", name)
			continue
		}
		for i, v := range b {
			if v == "" {
				continue
			}
			err := def.Validate(v)
			inside := i == 1 || i == 2
			if inside && err != nil {
				t.Errorf("%s: %q is a bound of the page, and the setting refuses it: %v", name, v, err)
			}
			if !inside && err == nil {
				t.Errorf("%s: %q is outside the bounds of the page, and the setting accepts it", name, v)
			}
		}
	}
}

// TestEveryDefaultIsShownAsTheCatalogHasIt guards the settings page against
// dropping a setting: every built-in setting is a row, with its default.
func TestEveryDefaultIsShownAsTheCatalogHasIt(t *testing.T) {
	t.Parallel()
	text, err := renderSettings("")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range settings.Builtin() {
		row := "| `" + d.Name + "` |"
		i := strings.Index(text, row)
		if i < 0 {
			t.Errorf("%s has no row", d.Name)
			continue
		}
		line, _, _ := strings.Cut(text[i:], "\n")
		want := "empty"
		if d.Default != "" {
			want = "`" + d.Default + "`"
		}
		if !strings.Contains(line, "| "+want+" |") {
			t.Errorf("%s: the row does not show the default %s: %s", d.Name, want, line)
		}
	}
}

// TestEnumComments guards the reading of a contract's enum: a comment of
// several lines above a value joins into one sentence, and a value after a
// blank line gets none of the one before.
func TestEnumComments(t *testing.T) {
	t.Parallel()
	proto := "enum Other {\n  OTHER_A = 0;\n}\n\nenum Kind {\n  // Never answered.\n  KIND_UNSPECIFIED = 0;\n\n  // One line\n  // and another.\n  KIND_A = 1;\n}\n"
	got, err := enumComments(proto, "Kind")
	if err != nil {
		t.Fatal(err)
	}
	if got["KIND_A"] != "One line and another." || got["KIND_UNSPECIFIED"] != "Never answered." || len(got) != 2 {
		t.Fatalf("comments = %#v", got)
	}
	if _, err := enumComments(proto, "Missing"); err == nil {
		t.Fatal("an enum the file does not hold was found")
	}
}

// TestMessageFieldComments guards the payload sections of the events page: a
// top-level message's own comment and each field's comment are read, a blank
// line ends a comment, and a nested message's fields and a reserved number are
// left out, so the page cannot name a field the payload does not have; and an
// empty message on one line does not take the fields of the one after it.
func TestMessageFieldComments(t *testing.T) {
	t.Parallel()
	proto := "// Unrelated is not asked for.\nmessage Unrelated {\n  int32 x = 1;\n}\n\n// Empty is none.\nmessage Empty {}\n\n" +
		"// Settled is a thing that\n// ended.\nmessage Settled {\n  // The id.\n  string id = 1;\n\n  // Lost: a blank line follows.\n\n" +
		"  // The counts.\n  repeated int64 counts = 2;\n  message Inner {\n    string hidden = 1;\n  }\n  reserved 3;\n" +
		"  oneof kind {\n    // Either.\n    bool either = 4;\n  }\n}\n"
	out := map[string]*protoMessage{}
	parseMessages(proto, out)
	m := out["Settled"]
	if m == nil || m.comment != "Settled is a thing that ended." {
		t.Fatalf("message = %#v", m)
	}
	want := []protoField{{"id", "string", "The id."}, {"counts", "repeated int64", "The counts."}, {"either", "bool", "Either."}}
	if len(m.fields) != len(want) {
		t.Fatalf("fields = %#v, want %#v", m.fields, want)
	}
	for i, f := range want {
		if m.fields[i] != f {
			t.Errorf("field %d = %#v, want %#v", i, m.fields[i], f)
		}
	}
}

// TestEventsPageNamesEachPayloadField guards the generated events page
// against the real contract: every event type links to its payload message,
// and a payload's fields carry the contract's comment.
func TestEventsPageNamesEachPayloadField(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..", "..")
	page, err := renderEvents(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"| `STUDY_SETTLED` | 23 | [StudySettled](#studysettled) |", "### StudySettled", "| `first_arrival` | `bool` | Whether it is the study's first arrival at the tenant. |"} {
		if !strings.Contains(page, want) {
			t.Errorf("the events page lacks %q", want)
		}
	}
}

// TestCheckNamesTheDifferingPage guards the gate: written pages pass the
// check, and a page edited by hand fails it, named, with nothing rewritten.
func TestCheckNamesTheDifferingPage(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ps := []page{
		{"settings.md", "One", "a test", "a summary", func(string) (string, error) { return "first\n", nil }},
		{"errors.md", "Two", "a test", "a summary", func(string) (string, error) { return "second\n", nil }},
	}
	var out, errs bytes.Buffer
	if code := generate(root, ps, false, &out, &errs); code != 0 {
		t.Fatalf("write exited %d: %s", code, errs.String())
	}
	out.Reset()
	if code := generate(root, ps, true, &out, &errs); code != 0 || !strings.Contains(out.String(), "matches the code") {
		t.Fatalf("check of fresh pages exited %d: %s%s", code, out.String(), errs.String())
	}
	two := filepath.Join(root, "docs", "reference", "errors.md")
	edited := []byte("> Generated by hand\n")
	if err := os.WriteFile(two, edited, 0o644); err != nil { //nolint:gosec // G306: a page of documentation in a test's own directory.
		t.Fatal(err)
	}
	errs.Reset()
	if code := generate(root, ps, true, &out, &errs); code != 1 {
		t.Fatalf("check of an edited page exited %d, want 1", code)
	}
	if !strings.Contains(errs.String(), "docs/reference/errors.md differs") || strings.Contains(errs.String(), "settings.md") {
		t.Fatalf("the check named the wrong pages: %q", errs.String())
	}
	if got, _ := os.ReadFile(two); !bytes.Equal(got, edited) {
		t.Fatal("the check rewrote the page")
	}
	first, _ := os.ReadFile(filepath.Join(root, "docs", "reference", "settings.md"))
	if !strings.HasPrefix(string(first), "> Generated by `make docs` from a test.") {
		t.Fatalf("a page does not start by saying it is generated: %q", first)
	}
}

// TestScreensPageHasARowForEveryPlace guards the screens page against dropping
// a place: each place of the program is a row under its path, with a command
// or "none", and who may open it.
func TestScreensPageHasARowForEveryPlace(t *testing.T) {
	t.Parallel()
	text, err := renderScreens("")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range tui.Places() {
		i := strings.Index(text, "(`"+p.ID+"`) |")
		if i < 0 {
			t.Errorf("%s has no row", p.ID)
			continue
		}
		line, _, _ := strings.Cut(text[i:], "\n")
		if !strings.Contains(line, "| "+p.Audience()+" |") {
			t.Errorf("%s: the row does not say who may open it (%s): %s", p.ID, p.Audience(), line)
		}
		for _, a := range p.Actions {
			if !strings.Contains(line, strings.ReplaceAll(a, "|", `\|`)) {
				t.Errorf("%s: the row does not list the action %q: %s", p.ID, a, line)
			}
		}
		if got := strings.Count(line, " | ") + 1; got != 8 {
			t.Errorf("%s: the row has %d cells, want 8: %s", p.ID, got, line)
		}
	}
}

// TestEveryPageHasASearchSummary guards the line a search engine shows under
// each reference page's link: present on every page and short enough that a
// search engine shows it whole.
func TestEveryPageHasASearchSummary(t *testing.T) {
	t.Parallel()
	for _, p := range pages() {
		if p.summary == "" || len(p.summary) > 160 || strings.Contains(p.summary, "-->") {
			t.Errorf("%s: summary %q is empty, over 160 characters, or closes its comment", p.file, p.summary)
		}
	}
}
