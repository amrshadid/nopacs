// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// hintLetters are the single letters a text names as keys: a word of one
// letter, as "r builds one" or "(x)" names a key, apart from the article "a"
// and the pronoun "I". A word wrapped in brackets is a mark drawn in a table,
// not a key, and a command line is not read: its single letters are
// placeholders for values.
func hintLetters(text string) []string {
	if strings.Contains(text, "--") || strings.HasPrefix(strings.TrimSpace(text), "$ ") || strings.HasPrefix(text, "nopacs ") {
		return nil
	}
	words := strings.Fields(text)
	if len(words) < 2 {
		return nil // a lone letter is a key's own name in a table or a switch, not a hint
	}
	var out []string
	for _, w := range words {
		if strings.HasPrefix(w, "[") || (strings.HasPrefix(w, "(") && strings.HasSuffix(w, ")")) {
			continue
		}
		w = strings.TrimLeft(strings.TrimRight(w, ",;:.)"), "(")
		r := []rune(w)
		if len(r) != 1 || !unicode.IsLetter(r[0]) || w == "a" || w == "A" || w == "I" {
			continue
		}
		out = append(out, w)
	}
	return out
}

// actingLetters are the letters that act on every screen that offers them:
// the shared ones and q, which leaves the program.
func actingLetters(l string) bool { return sharedLetters[l] || l == "q" }

// ownLetters are the letters a few screens read for themselves, by the file
// that draws the screen: the switch's status is read again with r, and the
// screen that shows a secret once asks y before it lets go of it.
var ownLetters = map[string]string{"screens_switch.go": "r", "secret.go": "y"}

// notKeyPhrases are the texts in which a single letter is not a key: a
// placeholder or a name from a standard, written the way the standard does.
var notKeyPhrases = []string{
	"Annex E", "Annex K", // the standard's annexes
	"key for X", "between X and Y", "X is the distance", // placeholders in an example
	"s, m, h, d or w",     // the units of a time written 30s
	"x, y, width, height", // a rectangle's coordinates
}

// isNotKeyText says whether the text is one of the places a single letter is
// not a key.
func isNotKeyText(text string) bool {
	for _, p := range notKeyPhrases {
		if strings.Contains(text, p) {
			return true
		}
	}
	return false
}

// TestHintsInSourceNameOnlyKeysThatAct guards every text the program can draw
// (footers, panes, notes, status lines and help pages are all string literals
// of the package): none names a single letter as a key unless the letter acts
// everywhere (add, change, remove, test, undo, quit) or the screen that draws
// it reads it itself. Every other action is reached by the arrows, tab and
// enter by its words, so a hint that named a letter would tell a person to
// press a key the program ignores.
func TestHintsInSourceNameOnlyKeysThatAct(t *testing.T) {
	fset := token.NewFileSet()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, name := range paths {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			seen++
			if isNotKeyText(text) {
				return true
			}
			for _, l := range hintLetters(text) {
				if actingLetters(l) || ownLetters[name] == l {
					continue
				}
				t.Errorf("%s: %q names the key %q, which does nothing there; say how the action is reached (tab, then its words; or enter)",
					fset.Position(lit.Pos()), text, l)
			}
			return true
		})
	}
	if seen < 2000 {
		t.Errorf("only %d string literals were read; the parser did not read the package", seen)
	}
}

// TestHelpTextNamesOnlyKeysThatAct guards the words of every help page, the
// part the entry-key test cannot read: what a feature is and what each key
// does are sentences, and one that named a letter outside the acting ones
// would teach a key that does nothing.
func TestHelpTextNamesOnlyKeysThatAct(t *testing.T) {
	for tp, page := range helpPages {
		texts := append([]string{}, page.what...)
		for _, k := range append(append([]keyHelp{}, page.keys...), page.cmds...) {
			texts = append(texts, k.what)
		}
		for _, text := range texts {
			if isNotKeyText(text) {
				continue
			}
			for _, l := range hintLetters(text) {
				if !actingLetters(l) {
					t.Errorf("the help page of %s names the key %q, which does nothing: %q", tp, l, text)
				}
			}
		}
	}
}

// scene is a screen a person is told to use keys on, as the program draws it.
type scene struct {
	name  string
	setup func(*fakeserver.Server)
	// open reaches the screen, and each step after it draws a further frame of
	// it (a row selected, a second screen opened).
	open  func(r *rig)
	steps []func(r *rig)
}

// reach opens the scene and does its first n steps.
func (sc scene) reach(r *rig, n int) {
	sc.open(r)
	for _, step := range sc.steps[:n] {
		step(r)
	}
}

// frames are what the screen on top draws, as it stands and in whole when it
// draws lines of its own.
func frames(r *rig) []string {
	out := []string{r.screen()}
	if _, ok := r.m.top().(interface{ lines(*ctx) []string }); ok {
		out = append(out, r.whole())
	}
	return out
}

// TestScreensDrawNoKeyThatDoesNothing guards the screens a person is told
// to use keys on, as the program draws them: the held-file list and its
// panel, the DICOM nodes and their panes, and the search builder with its
// condition form and examples. Every single letter any frame of them names as
// a key is pressed on a fresh copy of the screen it was read from, and must do
// something: a letter that changes nothing is a hint for a key the program
// ignores.
func TestScreensDrawNoKeyThatDoesNothing(t *testing.T) {
	scenes := []scene{
		{"held files", heldSetup, func(r *rig) { r.key("1", "enter", "h") }, []func(r *rig){
			func(r *rig) { r.key("down") },
			func(r *rig) { r.key("enter") },
		}},
		{"a held file", heldSetup, func(r *rig) { openHeld(r, "q-0002") }, nil},
		{"nodes", addPullNodes, func(r *rig) { r.key("1", "enter", "N") }, []func(r *rig){
			func(r *rig) { r.key("down") },
			func(r *rig) { r.key("down") },
			func(r *rig) { r.key("down") },
			func(r *rig) { r.key("enter") },
		}},
		{"search", searchSetup, func(r *rig) { r.key("enter", "enter", "m") }, []func(r *rig){
			func(r *rig) { r.key("enter") },
			func(r *rig) { r.key("esc", "w") },
			func(r *rig) { r.key("enter") },
			func(r *rig) { r.key("r", "esc") },
		}},
	}
	for _, sc := range scenes {
		t.Run(sc.name, func(t *testing.T) {
			forSizes2(t, func(t *testing.T, w, h int) {
				read := newRig(t, w, h, sc.setup)
				sc.open(read)
				// named maps a letter to the first step after which a frame names it.
				named := map[string]int{}
				note := func(step int) {
					// A frame is read a line at a time with its panel borders
					// blanked: a command line on one line must not hide a hint on
					// another.
					for _, fr := range frames(read) {
						for _, line := range strings.Split(strings.ReplaceAll(fr, "│", " "), "\n") {
							for _, l := range hintLetters(line) {
								if _, ok := named[l]; !ok && !actingLetters(l) {
									named[l] = step
								}
							}
						}
					}
				}
				note(0)
				for i, step := range sc.steps {
					step(read)
					note(i + 1)
				}
				for l, at := range named {
					r := newRig(t, w, h, sc.setup)
					sc.reach(r, at)
					before, depth, id := r.screen(), len(r.m.stack), r.m.top().sid()
					r.send(keyMsg(l))
					if r.screen() == before && len(r.m.stack) == depth && r.m.top().sid() == id {
						t.Errorf("a frame of %s names the key %q, and pressing it on the screen does nothing", sc.name, l)
					}
				}
			})
		})
	}
}

// TestNoKeySwitchPairsAnArrowWithALetter guards the one rule of movement: a
// switch case that names an arrow ("up", "down", "left", "right") names no
// letter beside it, so no widget moves on j, k, h or l.
func TestNoKeySwitchPairsAnArrowWithALetter(t *testing.T) {
	fset := token.NewFileSet()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	arrows := map[string]bool{"up": true, "down": true, "left": true, "right": true}
	for _, name := range paths {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			cc, ok := n.(*ast.CaseClause)
			if !ok {
				return true
			}
			var words []string
			for _, e := range cc.List {
				if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if s, err := strconv.Unquote(lit.Value); err == nil {
						words = append(words, s)
					}
				}
			}
			hasArrow, letter := false, ""
			for _, w := range words {
				if arrows[w] {
					hasArrow = true
				}
				if len(w) == 1 && unicode.IsLetter(rune(w[0])) {
					letter = w
				}
			}
			if hasArrow && letter != "" {
				t.Errorf("%s: a case pairs an arrow with the letter %q", fset.Position(cc.Pos()), letter)
			}
			return true
		})
	}
}
