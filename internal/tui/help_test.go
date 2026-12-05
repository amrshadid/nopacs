// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// sizes2 are the two terminals the second round of screens is tested at: the
// smallest the program is meant for and a roomy one.
var sizes2 = []struct{ w, h int }{{80, 24}, {120, 40}}

// forSizes2 runs a test body at both sizes.
func forSizes2(t *testing.T, body func(t *testing.T, w, h int)) {
	t.Helper()
	for _, s := range sizes2 {
		t.Run(fmt.Sprintf("%dx%d", s.w, s.h), func(t *testing.T) { body(t, s.w, s.h) })
	}
}

// parsedSource parses every non-test Go file of the package.
func parsedSource(t *testing.T) []*ast.File {
	t.Helper()
	fset := token.NewFileSet()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, p, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	return files
}

// declaredTopics are the names of the constants of type topic in the package.
func declaredTopics(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range parsedSource(t) {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, sp := range gd.Specs {
				vs := sp.(*ast.ValueSpec)
				if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "topic" {
					continue
				}
				for i, n := range vs.Names {
					if lit, ok := vs.Values[i].(*ast.BasicLit); ok {
						out[n.Name] = strings.Trim(lit.Value, "\"")
					}
				}
			}
		}
	}
	return out
}

// TestEveryTopicHasACompleteHelpPage guards that a feature cannot be named
// without its help: every topic has a page with what the feature is, the
// commands that do the same and where to read more, and no page exists for a
// topic nobody names.
func TestEveryTopicHasACompleteHelpPage(t *testing.T) {
	topics := declaredTopics(t)
	if len(topics) < 30 {
		t.Fatalf("only %d topics found; the parser did not read them", len(topics))
	}
	have := map[topic]bool{}
	for _, name := range topics {
		tp := topic(name)
		have[tp] = true
		page, ok := helpPages[tp]
		switch {
		case !ok:
			t.Errorf("topic %q has no help page", name)
		case !page.complete():
			t.Errorf("topic %q has an incomplete page: a part of name, what, commands, more is missing", name)
		}
		for _, k := range page.keys {
			if k.what == "" {
				t.Errorf("topic %q: key %q has no description", name, k.key)
			}
		}
		for _, c := range page.cmds {
			if !strings.HasPrefix(c.key, "nopacs ") || c.what == "" {
				t.Errorf("topic %q: command %q is not a nopacs command with a line of what it does", name, c.key)
			}
		}
	}
	var stray []string
	for tp := range helpPages {
		if !have[tp] {
			stray = append(stray, string(tp))
		}
	}
	sort.Strings(stray)
	if len(stray) > 0 {
		t.Errorf("help pages for no topic: %v", stray)
	}
}

// TestEveryListNamesATopicWithAPage guards that no list is made without the
// topic of its help: each call of newList passes a constant of type topic, and
// that constant has a page.
func TestEveryListNamesATopicWithAPage(t *testing.T) {
	topics := declaredTopics(t)
	calls := 0
	for _, f := range parsedSource(t) {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if id, ok := call.Fun.(*ast.Ident); !ok || id.Name != "newList" || len(call.Args) < 2 {
				return true
			}
			// The definition's own parameter list is not a call.
			arg, ok := call.Args[1].(*ast.Ident)
			if !ok {
				t.Errorf("a list is made with something other than a topic constant as its topic")
				return true
			}
			calls++
			name, known := topics[arg.Name]
			if !known {
				t.Errorf("a list names %q, which is not a topic constant", arg.Name)
			} else if _, ok := helpPages[topic(name)]; !ok {
				t.Errorf("a list names the topic %q, which has no page", name)
			}
			return true
		})
	}
	if calls < 35 {
		t.Errorf("only %d lists were found; the parser did not read them", calls)
	}
}

// TestHelpOfEveryScreenReachedFromATenant guards that each screen a tenant's keys
// open has a help page of its own feature, never the general fallback: the
// program walks every key of the tenant screen, presses ? and reads the page.
func TestHelpOfEveryScreenReachedFromATenant(t *testing.T) {
	r := newRig(t, 120, 40, addLab)
	r.key("1", "enter")
	r.expect("Tenant lab1")
	tenantID := r.m.top().sid()
	opened := 0
	defer func() {
		if opened < 15 {
			t.Errorf("only %d screens were reached and read", opened)
		}
	}()
	for _, k := range keyOrder {
		r.key(string(k))
		if r.m.top().sid() == tenantID {
			continue // a key this caller does not have, or one that did not open a screen
		}
		if r.m.top().editing() {
			r.key("esc")
			continue
		}
		r.key("?")
		h, ok := r.m.top().(helpScreen)
		if !ok {
			t.Errorf("key %q: ? did not open the help, the screen on top is %T", string(k), r.m.top())
			r.key("esc")
			continue
		}
		opened++
		if !h.page.complete() || h.page.name == pageFor(topicProgram).name {
			t.Errorf("key %q: the help is the general page, not the feature's: %q", string(k), h.page.name)
		}
		// Any other key closes the help; esc then leaves the screen.
		r.key("x", "esc")
		if r.m.top().sid() != tenantID {
			t.Errorf("key %q: did not come back to the tenant", string(k))
			for r.m.top().sid() != tenantID && len(r.m.stack) > 1 {
				r.key("esc")
			}
		}
	}
}

// TestHelpPageTellsWhatKeysAndCommands guards the page itself at both sizes: the
// four parts are there, in order, with a line of what a key changes, the commands
// of the command line and the page of the docs, no line is wider than the screen,
// and the page scrolls to its end on a small one.
func TestHelpPageTellsWhatKeysAndCommands(t *testing.T) {
	forSizes2(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addLab)
		r.wholeHelp = true
		r.key("1", "enter", "h")
		r.expect("Quarantine of lab1")
		r.key("?")
		r.expect("Help: Quarantine of lab1", "About quarantine")
		parts := []string{"About quarantine", "Keys", "The same on the command line", "Read more"}
		// Page down to the end, collecting what each screenful shows.
		var seen []string
		for i := 0; i < 12; i++ {
			before := r.screen()
			seen = append(seen, before)
			r.key("pgdown")
			if r.screen() == before {
				break
			}
		}
		r.expect("Read more", "docs/use/receiving.md")
		all := strings.Join(seen, "\n")
		last := -1
		for _, p := range parts {
			i := strings.Index(all, p)
			if i < 0 {
				t.Errorf("the page has no %q", p)
				continue
			}
			if i < last {
				t.Errorf("%q is out of order", p)
			}
			last = i
		}
		for _, want := range []string{"nopacs quarantine list <tenant>", "nopacs quarantine release", "asks for a reason", "decide"} {
			if !strings.Contains(all, want) {
				t.Errorf("the page does not say %q:\n%s", want, all)
			}
		}
	})
}

// TestHelpAnyOtherKeyCloses guards the help screen's keys: the movement keys
// scroll and any other key, ? and q included, closes it and leaves the screen
// below as it was.
func TestHelpAnyOtherKeyCloses(t *testing.T) {
	r := newRig(t, 80, 24, addLab)
	r.key("1", "?")
	r.expect("Help: Tenants")
	before := r.m.top().sid()
	r.key("down", "pgdown", "up")
	if r.m.top().sid() != before {
		t.Fatalf("a movement key closed the help")
	}
	r.key("x")
	for _, k := range []string{"?", "q", "x"} {
		r.key("?")
		r.key(k)
		if _, still := r.m.top().(helpScreen); still {
			t.Errorf("key %q did not close the help", k)
		}
		if r.quit {
			t.Fatalf("q on the help quit the program instead of closing it")
		}
		r.expect("Tenants")
	}
}

// TestHelpPagesNameNoLetterThatDoesNothing guards the help pages against a
// letter a person cannot use: an entry about a screen opened from this one is
// drawn as it is written, so one that begins with a letter outside the shared
// add, change, remove, test and undo would tell a person to press a key the
// program ignores, since every other action is reached by the arrows and
// enter by its words.
func TestHelpPagesNameNoLetterThatDoesNothing(t *testing.T) {
	for topic, page := range helpPages {
		for _, k := range page.keys {
			lead, _, opened := strings.Cut(k.key, " (")
			if !opened || len([]rune(lead)) != 1 {
				continue
			}
			if !sharedLetters[lead] {
				t.Errorf("the help page of %s shows %q: the letter %q does nothing; name the action by its words", topic, k.key, lead)
			}
		}
	}
}
