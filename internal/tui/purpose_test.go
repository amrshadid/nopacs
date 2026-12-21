// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"strings"
	"testing"
)

// purposeGaps are the places that do not yet say what they are for, with why.
// It only shrinks: the test fails on a place that is not listed, and on a
// listed place that has started to pass.
var purposeGaps = map[string]string{}

// squash is text with every run of white space made one space, so a sentence
// folded over lines reads as it was written.
func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

// purposeProblems opens a place at a size and says what is missing: its
// purpose line, its command, its help page.
func purposeProblems(t *testing.T, p Place, w, h int) []string {
	t.Helper()
	r := newRig(t, w, h, placeFixture)
	a := argsFor(p)
	r.exec(openPlace(r.m.c, p, a))
	r.record()
	top := r.m.top()
	frame := squash(r.screen())
	var bad []string

	// What the screen is for: a form says it in its introduction, any other
	// screen in the line its place gives, drawn under the title.
	var want string
	switch s := top.(type) {
	case formScreen:
		if len(s.intro) > 0 {
			want = squash(clean(s.intro[0]))
		}
	default:
		want = squash(clean(fill(p.Purpose, a)))
	}
	switch {
	case want == "":
		bad = append(bad, fmt.Sprintf("%T says nothing of what it is for", top))
	case h >= purposeMinHeight:
		// A form's introduction may run past the first lines of a short
		// screen: its first words are what is read.
		probe := want
		if _, isForm := top.(formScreen); isForm {
			probe = strings.Join(strings.Fields(want)[:min(5, len(strings.Fields(want)))], " ")
		}
		if !strings.Contains(frame, probe) {
			bad = append(bad, fmt.Sprintf("the purpose %q is not on the screen", probe))
		}
	}

	// Its command, when the place names one.
	if p.Command != "" && r.m.commandOf(top) == "" {
		bad = append(bad, "no command is shown")
	}

	// Its help: a complete page of its own feature, naming every key the
	// screen offers.
	keys := top.keys()
	page := pageFor(topicOf(r.m.stack))
	if top.editing() {
		r.key(helpKey)
	} else {
		r.key("?")
	}
	hs, ok := r.m.top().(helpScreen)
	if !ok {
		return append(bad, "? opens no help")
	}
	if p.Topic == "" {
		bad = append(bad, "the place names no help topic")
	} else if _, own := helpPages[topic(p.Topic)]; !own {
		bad = append(bad, "the help topic "+p.Topic+" has no page")
	}
	if !page.complete() {
		bad = append(bad, "its help page "+page.name+" is not complete")
	}
	if hs.page.name != page.name {
		bad = append(bad, "its help page is "+hs.page.name+", not "+page.name)
	}
	have := map[string]bool{}
	for _, e := range hs.entries {
		have[e.key] = true
	}
	for _, k := range keys {
		if !have[k.key] {
			bad = append(bad, "its help does not explain the key "+k.key)
		}
	}
	return bad
}

// TestEveryPlaceSaysWhatItIsFor guards the rule that no screen of the program
// leaves a person guessing: at 80 by 24 and at 200 by 50 each place shows a
// line of what it is for (a form its introduction), the command that does the
// same, and a help page of its feature that is complete and explains each key
// the screen offers.
func TestEveryPlaceSaysWhatItIsFor(t *testing.T) {
	failing := map[string]bool{}
	for _, s := range sizes {
		for _, p := range registry() {
			bad := purposeProblems(t, p, s.w, s.h)
			_, listed := purposeGaps[p.ID]
			switch {
			case len(bad) > 0 && !listed:
				t.Errorf("%dx%d %s: %s", s.w, s.h, p.ID, strings.Join(bad, "; "))
			case len(bad) > 0:
				failing[p.ID] = true
			}
		}
	}
	for id, why := range purposeGaps {
		if !failing[id] {
			t.Errorf("%s now says what it is for: remove it from the gaps (%s)", id, why)
		}
	}
}

// TestPurposeGapsStayEmpty guards the end of the work: every place says what
// it is for, so the list of exceptions is empty and stays so.
func TestPurposeGapsStayEmpty(t *testing.T) {
	if len(purposeGaps) != 0 {
		t.Fatalf("purposeGaps must stay empty, it lists %d places", len(purposeGaps))
	}
}

// TestEveryPlaceHasAPurposeLine guards the line each place says it is for, the
// one the screens reference page prints for it, whether the screen is a list
// or a form: no place is left with "a form: it explains itself", and each is
// a sentence.
func TestEveryPlaceHasAPurposeLine(t *testing.T) {
	var missing []string
	for _, p := range registry() {
		text := squash(p.Purpose)
		switch {
		case text == "":
			missing = append(missing, p.ID)
		case !strings.HasSuffix(text, "."):
			t.Errorf("%s: its purpose %q is not a sentence", p.ID, text)
		}
	}
	if len(missing) > 0 {
		t.Errorf("%d places say nothing of what they are for: %s", len(missing), strings.Join(missing, ", "))
	}
}
