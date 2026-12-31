// SPDX-License-Identifier: Apache-2.0

package tui

import "strings"

// reservedLetters are the letters that mean one verb on every screen, so a
// person who learned them on one screen is never surprised on another: a
// adds, e changes, d removes (and asks first), t tests, u undoes. A reserved
// letter never opens a place; every other letter is a shortcut of the screen
// it is drawn on, beside the arrow list that reaches the same.
var reservedLetters = map[string]string{
	"a": "add",
	"e": "change",
	"d": "remove",
	"t": "test",
	"u": "undo",
}

// reservedWords are the words a reserved letter's help may begin with: its
// verb, or the word a screen uses for that verb on what it shows (a step is
// scheduled, a webhook deleted, headers edited).
var reservedWords = map[string][]string{
	"a": {"add", "new", "make", "schedule", "place", "attach", "prepare"},
	"e": {"change", "edit"},
	"d": {"remove", "delete", "reject", "discard", "detach"},
	"t": {"test", "try"},
	"u": {"undo"},
}

// keepsReserved says whether a key's words keep its letter's verb: a
// reserved letter's help begins with one of its words ("a add a rule"), and
// any other letter is free.
func keepsReserved(k keyHelp) bool {
	words, ok := reservedWords[k.key]
	if !ok {
		return true
	}
	for _, w := range words {
		if k.what == w || strings.HasPrefix(k.what, w+" ") {
			return true
		}
	}
	return false
}
