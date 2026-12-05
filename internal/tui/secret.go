// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"path/filepath"
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// secretScreen shows a new key, once, alone. The key is drawn here and in no
// other view; it is never written to a log, a file or an error; leaving the
// screen asks once, and then zeroes it. The server keeps only a hash and cannot
// show it again, so a person who leaves without storing it must make another
// key, and the screen says so before it lets go.
type secretScreen struct {
	base
	key    *v1.Key
	secret secret
	// noun, heading and facts describe a secret that is not a key's, such as a
	// webhook's signing secret: what it is called, the screen's title, and
	// the lines shown above it. Empty for a key.
	noun, heading string
	facts         []pair
	topic         topic
	// asking is true after the first press of a leaving key: the screen has
	// asked whether to leave and waits for the answer.
	asking bool
	// thenQuit says the question was asked by a key that quits the program.
	thenQuit bool
	// land, when set, opens the screen of the thing the secret belongs to once
	// the secret is left; pop is how many screens (this one included) are left
	// first.
	land func(c *ctx) tea.Cmd
	pop  int
	// savedTo is the file the secret was written to from this screen, empty
	// until it was.
	savedTo string
}

// guarded says this screen handles the quit keys itself.
func (secretScreen) guarded() bool { return true }

// newSecretScreen makes the screen for a key just made.
func newSecretScreen(c *ctx, k *v1.Key, s secret) secretScreen {
	return secretScreen{base: base{c.newID()}, key: k, secret: s}
}

// newOtherSecretScreen makes the screen for a secret that is not a key's: a
// webhook's, which the server keeps sealed and shows once.
func newOtherSecretScreen(c *ctx, heading, noun string, facts []pair, s secret, t topic) secretScreen {
	return secretScreen{base: base{c.newID()}, secret: s, noun: noun, heading: heading, facts: facts, topic: t}
}

// what is what the secret is called in the screen's sentences.
func (s secretScreen) what() string {
	if s.noun != "" {
		return s.noun
	}
	return "key"
}

// update applies a message. The leaving keys ask once; y leaves.
func (s secretScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	if saved, ok := msg.(secretSavedMsg); ok {
		s.savedTo = saved.path
		return s, nil
	}
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return s, nil
	}
	name := k.String()
	if s.asking {
		if name != "y" {
			s.asking, s.thenQuit = false, false
			return s, nil
		}
		s.secret.wipe()
		s.secret = secret{}
		if s.thenQuit {
			return s, tea.Quit
		}
		note := "the " + s.what() + " was shown once and is gone from this screen"
		if s.land != nil {
			return s, backThen(max(s.pop, 1), note, s.land(c))
		}
		return s, back(true, note)
	}
	switch name {
	case "tab":
		return s, push(newSaveSecretForm(c, s), nil)
	case "enter", "esc":
		s.asking = true
	case "q", "ctrl+c":
		s.asking, s.thenQuit = true, true
	}
	return s, nil
}

// view draws the key, with the words that it will not be shown again, or the
// question about leaving.
func (s secretScreen) view(c *ctx) []string {
	var lines []string
	add := func(t string) { lines = append(lines, trunc(t, c.w)) }
	add("")
	if s.key != nil {
		add("  Holder   " + clean(s.key.GetHolder()))
		add("  Key id   " + clean(s.key.GetId()))
		expires := "never"
		if s.key.GetExpireTime() != nil {
			expires = output.Time(s.key.GetExpireTime(), c.loc)
		}
		add("  Expires  " + expires)
	}
	labelW := 0
	for _, p := range s.facts {
		labelW = max(labelW, width(p.label))
	}
	for _, p := range s.facts {
		add("  " + padRight(clean(p.label), labelW) + "  " + clean(p.value))
	}
	add("")
	text := s.secret.reveal()
	what := s.what()
	if width(text)+4 > c.w {
		// A secret cut or wrapped would be copied wrong and never work, so it
		// is not drawn at all when the terminal is too narrow to hold it.
		add(c.st.bad("  The terminal is too narrow to show the " + what + " on one line."))
		add("  Make it at least " + strconv.Itoa(width(text)+4) + " columns wide; the " + what + " is kept until you leave.")
	} else {
		add("  " + c.st.bold(text))
	}
	add("")
	add("  " + c.st.bad("This is the only time the "+what+" is shown. It will not be shown again."))
	if s.key != nil {
		add("  The server keeps only a hash of it and cannot show it a second time.")
		add("  Copy it now and store it in a file only its holder can read.")
	} else {
		add("  The server keeps it sealed and never shows it again.")
		add("  Give it to the platform now, which verifies each delivery with it.")
	}
	add("")
	switch {
	case s.asking && s.savedTo != "":
		add("  " + c.st.bad("Leave? The "+what+" is saved in "+clean(s.savedTo)+".") + "  y leaves, any other key stays")
	case s.asking:
		add("  " + c.st.bad("Leave? The "+what+" will be gone for good.") + "  y leaves, any other key stays")
	case s.savedTo != "":
		add("  Saved in " + clean(s.savedTo) + ", readable only by you. Press enter to leave.")
	default:
		add("  Press tab to save it to a file, or enter when it is stored.")
	}
	return lines
}

// title is the heading.
func (s secretScreen) title(*ctx) string {
	if s.heading != "" {
		return s.heading
	}
	return "New key"
}

// helpTopic is the help page of what the secret is for.
func (s secretScreen) helpTopic() topic {
	if s.topic != "" {
		return s.topic
	}
	return topicKeys
}

// editing is false: the screen takes no text.
func (secretScreen) editing() bool { return false }

// keys lists the keys of the screen.
func (s secretScreen) keys() []keyHelp {
	if s.asking {
		return []keyHelp{{"y", "leave, the " + s.what() + " is lost"}, {"any other", "stay"}}
	}
	return []keyHelp{{"tab", "save it to a file"}, {"enter", "leave (asks once)"}}
}

// secretSavedMsg tells the screen that shows a secret that it was written to a
// file.
type secretSavedMsg struct{ path string }

// lblSecretFile is the label of the save form's one field.
const lblSecretFile = "File"

// newSaveSecretForm asks for a new file to write the secret on screen to, the
// way "key create --out" does: a file only its owner can read, written whole
// or not at all, never over a file that is there. The form holds the secret's
// holder, which the screen wipes when it is left.
func newSaveSecretForm(c *ctx, s secretScreen) screen {
	what := s.what()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Save the " + what + " to a file",
		intro: []string{
			"The " + what + " is written, alone on one line, to a new file that only you can read. A file that is already there is never replaced.",
			"This is the only copy: the server keeps only a hash of it. To undo, delete the file; the " + what + " itself stays valid until it is revoked or replaced.",
		},
		fields:  []formField{{label: lblSecretFile, hint: "a new file, such as ~/.nopacs/lab1.key"}},
		verb:    "save",
		refusal: true,
		topic:   s.helpTopic(),
	}
	if s.key != nil {
		f.cmd = "nopacs key create --out FILE"
	}
	sec := s.secret
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		path := expandHome(c.getenv, f.valueOf(lblSecretFile))
		if path == "" {
			return nil, fault.New(fault.Invalid, "name the file to write the "+what+" to")
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, fault.Wrap(fault.Invalid, err, "cannot use the path "+clean(path))
		}
		if err := newfile.Absent(abs, "key"); err != nil {
			return nil, err
		}
		return c.call(f.id, func(context.Context) tea.Msg {
			if err := newfile.WriteKey(sec.reveal(), abs, false); err != nil {
				return failMsg{err}
			}
			return secretSavedMsg{path: abs}
		}), nil
	}
	owner := s.id
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		saved, ok := msg.(secretSavedMsg)
		if !ok {
			return f, nil, false
		}
		return f, tea.Batch(back(false, "the "+what+" is saved in "+clean(saved.path)+", readable only by you"),
			func() tea.Msg { return deliverMsg{to: owner, msg: saved} }), true
	}
	return f
}
