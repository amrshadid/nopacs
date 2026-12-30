// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// literalText is the text an expression of string constants and values joined
// by + makes, with X where a value stands; ok is false for anything else.
func literalText(e ast.Expr) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(x.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return "", false
		}
		l, lok := literalText(x.X)
		r, rok := literalText(x.Y)
		if !lok && !rok {
			return "", false
		}
		if !lok {
			l = "X"
		}
		if !rok {
			r = "X"
			if l != "" && l[len(l)-1] >= 'a' && l[len(l)-1] <= 'z' {
				r = " X" // a value that brings its own space, such as " --tenant lab1"
			}
		}
		return l + r, true
	}
	return "", false
}

// shownCommand finds each command of the program in a text: "nopacs", its
// words and what follows, to the end or to a mark that ends a command in a
// sentence.
var shownCommand = regexp.MustCompile(`nopacs( [^,;:"\n]+)`)

// shownFlag is a flag as a command is written with it.
var shownFlag = regexp.MustCompile(`--([a-z][a-z0-9-]*)`)

// commandWord is a word a command is named by.
var commandWord = regexp.MustCompile(`^[a-z][a-z-]+$`)

// TestScreensShowRealCommands guards every command line the interactive program
// writes on a screen, in a help page or as the way to undo a change: the
// command exists and takes each flag shown with it. A person copies these, and
// several once named a command or a flag that never existed.
func TestScreensShowRealCommands(t *testing.T) {
	root := Command(Env{})
	files, err := filepath.Glob("../tui/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources of the interactive program: %v", err)
	}
	checked := 0
	check := func(where, text string) {
		for _, m := range shownCommand.FindAllStringSubmatch(strings.ReplaceAll(text, " | nopacs", "\nnopacs"), -1) {
			words := strings.Fields(m[1])
			if words[0] == "X" || strings.HasPrefix(words[0], "--") {
				continue // a command named by a value, or the program itself with a flag of its own
			}
			cmd, _, err := root.Find(words)
			if err != nil || cmd == root {
				if strings.Contains(m[1], "--") {
					t.Errorf("%s: %q names no command", where, m[0])
				}
				continue
			}
			checked++
			if cmd.HasSubCommands() && len(words) > strings.Count(cmd.CommandPath(), " ") {
				next := words[strings.Count(cmd.CommandPath(), " ")]
				if commandWord.MatchString(next) && strings.Contains(m[1], "--") {
					t.Errorf("%s: %q: %q has no command %q", where, m[0], cmd.CommandPath(), next)
				}
			}
			for _, f := range shownFlag.FindAllStringSubmatch(m[1], -1) {
				if cmd.Flags().Lookup(f[1]) == nil && cmd.InheritedFlags().Lookup(f[1]) == nil {
					t.Errorf("%s: %q: %q takes no --%s", where, m[0], cmd.CommandPath(), f[1])
				}
			}
		}
	}
	for _, name := range files {
		// audit_words.go holds the methods an audit entry was written with, some
		// of them the server program's; it shows no command.
		if strings.HasSuffix(name, "_test.go") || filepath.Base(name) == "audit_words.go" {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			e, ok := n.(ast.Expr)
			if !ok {
				return true
			}
			text, ok := literalText(e)
			if !ok {
				return true
			}
			check(fset.Position(e.Pos()).String(), text)
			return false
		})
	}
	if checked < 200 {
		t.Errorf("only %d commands were found in the screens; the search for them is broken", checked)
	}
}
