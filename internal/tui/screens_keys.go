// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// relTime says how far a time is from now in the words a person uses: "in 12
// days", "3 hours ago", "just now". Under two days it counts hours, under an hour
// minutes, and above that days.
func relTime(t, now time.Time) string {
	d := t.Sub(now)
	future := d > 0
	if d < 0 {
		d = -d
	}
	var span string
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		span = plural(int(d.Minutes()), "minute")
	case d < 48*time.Hour:
		span = plural(int(d.Hours()), "hour")
	default:
		span = plural(int(d.Hours()/24), "day")
	}
	if future {
		return "in " + span
	}
	return span + " ago"
}

// plural writes a count and its noun, the noun in the plural unless the count
// is one.
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// withArticle puts "a" or "an" before a noun by the sound its first letter
// makes: a vowel sound takes "an" ("an element", "an instance", "an hour"),
// a consonant sound "a" ("a series", "a UID", "a unit"); an acronym is read by
// the name of its first letter ("an SOP class", "a CT").
func withArticle(noun string) string {
	if noun == "" {
		return noun
	}
	lower := strings.ToLower(noun)
	an := false
	switch {
	case isAcronym(strings.Fields(noun)[0]):
		an = strings.ContainsRune("AEFHILMNORSX", rune(noun[0]))
	case strings.HasPrefix(lower, "hour"), strings.HasPrefix(lower, "honest"), strings.HasPrefix(lower, "heir"):
		an = true
	case lower[0] == 'u':
		an = true
		for _, p := range []string{"uni", "use", "usu", "uri", "utf"} {
			if strings.HasPrefix(lower, p) {
				an = false
			}
		}
	default:
		an = strings.ContainsRune("aeio", rune(lower[0]))
	}
	if an {
		return "an " + noun
	}
	return "a " + noun
}

// isAcronym reports whether a word is two or more capital letters, such as
// UID or SOP.
func isAcronym(word string) bool {
	return len(word) > 1 && word == strings.ToUpper(word) && word[0] >= 'A' && word[0] <= 'Z'
}

// expiryText words when a key stops: the date and how far away that is, so an
// expiry is read at a glance; an expired key says so.
func expiryText(k *v1.Key, now time.Time, loc *time.Location) string {
	ts := k.GetExpireTime()
	if ts == nil {
		return "never"
	}
	date := ts.AsTime().In(loc).Format("2006-01-02")
	if !ts.AsTime().After(now) {
		return date + " expired " + relTime(ts.AsTime(), now)
	}
	return date + " " + relTime(ts.AsTime(), now)
}

// lastUseText words when a key was last used: the date and how long ago.
func lastUseText(k *v1.Key, now time.Time, loc *time.Location) string {
	ts := k.GetLastUseTime()
	if ts == nil {
		return "never"
	}
	return ts.AsTime().In(loc).Format("2006-01-02") + " " + relTime(ts.AsTime(), now)
}

// newKeyList makes the list of keys: who holds each, whether it works, when it
// was made, when it stops (a date and how far off) and when it was last used,
// with what the selected key is and what may be done to it under the table.
func newKeyList(c *ctx) (screen, tea.Cmd) {
	l := newList(c, topicKeys, "Keys", []column{{"ID", 12, 14}, {"HOLDER", 12, 40}, {"STATUS", 8, 8}, {"ROLES", 18, 40}, {"EXPIRES", 26, 34}, {"LAST USED", 10, 24}, {"CREATED", 10, 10}},
		"no key yet: a makes one (a key has no rights until it is given a grant)")
	l.cmd = "nopacs key list"
	l.openWhat = "details"
	l.paneRows, l.pane = 9, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		k, _ := sel.ref.(*v1.Key)
		now := c.now()
		return paneCard(c, l.paneRoom(c), output.KeyLabel(k), []pair{
			{"Status", output.KeyStatus(k, now)},
			{"Stops", expiryText(k, now, c.loc)},
			{"Last used", lastUseText(k, now, c.loc)},
			{"Roles", rolesText(k.GetGrants())},
			{"Renew", "from tab: a successor takes over after an overlap you choose"},
			{"Extend", "from tab: it gets more time as it is"},
			{"Revoke", "from tab: it stops at once; the holder then needs a new key"},
		})
	}
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd { return keysPage(c, l.id, l.gen, token) }
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		k, _ := r.ref.(*v1.Key)
		s, cmd := newKeyDetail(c, k, false)
		return push(s, cmd)
	}
	l.actions = []action{
		{key: "a", help: "make a key", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newKeyFlow(c, "")
		}},
		{key: "w", help: "renew", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			k, _ := ref.(*v1.Key)
			if !c.acc.mayChangeKey(k) {
				return say(maskedKeyRefusal)
			}
			s, cmd := newRenewKey(c, k)
			return push(s, cmd)
		}},
		{key: "x", help: "extend", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			k, _ := ref.(*v1.Key)
			if !c.acc.mayChangeKey(k) {
				return say(maskedKeyRefusal)
			}
			return openExtendKey(c, k)
		}},
		{key: "r", help: "revoke", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
			k, _ := ref.(*v1.Key)
			if !c.acc.mayRevokeKey(k) {
				return say(maskedKeyRefusal)
			}
			s, cmd := newRevokeKey(c, k, 1)
			return push(s, cmd)
		}},
	}
	for _, a := range reinstateAction(c) {
		a.needsRow = true
		l.actions = append(l.actions, a)
	}
	l.actions = append(l.actions, keyRequestsAction(c)...)
	l.actions = append(l.actions, blocksAction(c)...)
	nl, cmd := l.start(c)
	return nl, cmd
}

// keyScreen is the screen of one key: who holds it, whether it works, when it
// stops and was last used, and the roles it holds, which come from its grants,
// asked for beside the key itself.
type keyScreen struct {
	detailScreen
	grants []*v1.Grant
	loaded bool
}

// keyGrantsMsg is the answer of the call for a key's grants.
type keyGrantsMsg struct{ grants []*v1.Grant }

// update takes the key's grants when they arrive and leaves the rest to the
// detail screen.
func (s keyScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	if g, ok := msg.(keyGrantsMsg); ok {
		s.grants, s.loaded = g.grants, true
		s.panels = s.keyPanels()
		return s, nil
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// roles words the roles of the key, or that they are being read.
func (s keyScreen) roles() string {
	if !s.loaded {
		return "reading"
	}
	return rolesText(s.grants)
}

// rolesText words the roles a key holds, one grant after another.
func rolesText(grants []*v1.Grant) string {
	if len(grants) == 0 {
		return "none: it has no rights until a grant is set (choose grants)"
	}
	parts := make([]string, len(grants))
	for i, g := range grants {
		parts[i] = output.Role(g.GetRole()) + " on " + output.Scope(g.GetScope())
	}
	return strings.Join(parts, ", ")
}

// newKeyDetail makes the screen of one key, with its grants one key away.
func newKeyDetail(c *ctx, k *v1.Key, fetch bool) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Key " + clean(k.GetId()), ref: k}
	d.crumbText = k.GetId()
	d.cmd = "nopacs key show " + clean(k.GetId())
	s := keyScreen{detailScreen: d}
	s.topic = topicKeys
	s.panels = s.keyPanels()
	s.refetch = func(c *ctx, id int, ref any) tea.Cmd {
		k, _ := ref.(*v1.Key)
		return getKey(c, id, k.GetId())
	}
	s.actions = []action{
		{key: "g", help: "grants", group: "Open", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			k, _ := ref.(*v1.Key)
			s, cmd := newGrantList(c, grantFilter{keyID: k.GetId(), targetMasked: k.GetMasked()})
			return push(s, cmd)
		}},
		{key: "w", help: "renew", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			k, _ := ref.(*v1.Key)
			s, cmd := newRenewKey(c, k)
			return push(s, cmd)
		}},
		{key: "x", help: "extend", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			k, _ := ref.(*v1.Key)
			return openExtendKey(c, k)
		}},
		{key: "r", help: "revoke", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			k, _ := ref.(*v1.Key)
			if keyUnread(k) {
				return say(keyUnreadWords) // whether others were made from it is not known yet
			}
			s, cmd := newRevokeKey(c, k, 1)
			return push(s, cmd)
		}},
		{key: "l", help: "networks and certificate", group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
			k, _ := ref.(*v1.Key)
			if keyUnread(k) {
				return say(keyUnreadWords) // a form with no rules in it would lift those it has
			}
			return push(newKeyRules(c, k), nil)
		}},
	}
	s.actions = append(s.actions, reinstateAction(c)...)
	s.actions = keyActionsFor(c, k, s.actions)
	grants := keyGrants(c, s.id, k.GetId())
	if fetch {
		s.loading = true
		return s, tea.Batch(s.refetch(c, s.id, k), grants)
	}
	return s, grants
}

// keyPanels draws a key's screen with the roles as they stand now: being
// read, or the grants once they came.
func (s keyScreen) keyPanels() func(c *ctx, ref any) []panelSpec {
	roles := s.roles()
	return func(c *ctx, ref any) []panelSpec {
		k, _ := ref.(*v1.Key)
		return keyPanels(c, k, roles)
	}
}

// expiryWords is how far a key's end is: "in 12 days" or "expired 3 days ago".
func expiryWords(k *v1.Key, now time.Time) string {
	t := k.GetExpireTime().AsTime()
	if !t.After(now) {
		return "expired " + relTime(t, now)
	}
	return relTime(t, now)
}

// overlapChoices are how long a renewed key keeps working beside its successor;
// the first is the default.
var overlapChoices = []struct {
	words string
	span  time.Duration
	flag  string // the length as the command's --overlap takes it
}{
	{"1 day", 24 * time.Hour, "24h"},
	{"7 days", 7 * 24 * time.Hour, "7d"},
	{"30 days", 30 * 24 * time.Hour, "30d"},
	{"none", 0, "0s"},
}

// newRenewKey asks how long the old key keeps working and renews it: a
// successor with the same holder and grants takes over, its secret shown once,
// and the old key stops when the overlap ends.
func newRenewKey(c *ctx, k *v1.Key) (screen, tea.Cmd) {
	id := k.GetId()
	words := make([]string, len(overlapChoices))
	for i, o := range overlapChoices {
		words[i] = o.words
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Renew key " + clean(id),
		intro: []string{
			"Renewing key " + output.KeyLabel(k) + " makes a new key with the same holder and the same roles.",
			"The new key is shown once, here. This key keeps working for the overlap below, so its holder can switch, and then stops.",
			"Nothing else changes: the data and the grants stay as they are.",
		},
		fields: []formField{{label: "Overlap", choices: words}},
		verb:   "renew the key",
	}
	f.cmdOf = func(f formScreen) string {
		return "nopacs key rotate " + clean(id) + " --overlap " + overlapChoices[f.fields[0].sel].flag
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return rotateKey(c, f.id, id, overlapChoices[f.fields[0].sel].span), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		made, ok := msg.(keyCreatedMsg)
		if !ok {
			return f, nil, false
		}
		s := newSecretScreen(c, made.key, made.secret)
		return f, func() tea.Msg { return replaceMsg{s: s} }, true
	}
	return f, nil
}

// lblSuccessors is the revoke form's choice of what else is revoked.
const lblSuccessors = "Revoke"

// newRevokeKey asks for the key's id to be typed before it is revoked.
func newRevokeKey(c *ctx, k *v1.Key, pop int) (screen, tea.Cmd) {
	id := k.GetId()
	f := formScreen{
		base:    base{c.newID()},
		heading: "Revoke key " + clean(id),
		intro: []string{
			"Revoke key " + output.KeyLabel(k) + ".",
			"From this moment a request with it is refused, and whoever uses it (last used: " + lastUseText(k, c.now(), c.loc) + ") loses access. There is no way to undo it; make a new key instead.",
			"To replace a key without a gap, renew it instead (esc, then choose renew).",
		},
		fields:   []formField{{label: "Type the key id", hint: id}},
		want:     id,
		confirms: true,
		verb:     "revoke",
		pop:      pop,
	}
	if k.GetSuccessorId() != "" {
		// Ending the old key early, once its holder has switched, is the common
		// case, so the keys made from it are kept unless they are asked for.
		f.intro = append(f.intro, "Key "+clean(k.GetSuccessorId())+" was made from it by renewing and still works on its own. If this key leaked, revoke the ones made from it too.")
		f.fields = append(f.fields, formField{label: lblSuccessors, choices: []string{"only this key", "and every key made from it"}})
	}
	chain := func(f formScreen) bool { i := f.index(lblSuccessors); return i >= 0 && f.fields[i].sel == 1 }
	f.cmdOf = func(f formScreen) string {
		cmd := "nopacs key revoke " + clean(id)
		if chain(f) {
			cmd += " --with-successors"
		}
		return cmd
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return revokeKey(c, f.id, id, chain(f)), nil }
	return f, nil
}

// keyWarnWithin is how long before its expiry a key is shown as about to
// expire: the built-in value of the installation's key.expiry-warning, which
// a client cannot read without more rights than a key lister has.
const keyWarnWithin = 7 * 24 * time.Hour

// keyExpiresSoon says whether a key that works now expires within the
// warning, and in how long, in words.
func keyExpiresSoon(k *v1.Key, now time.Time) (string, bool) {
	if k.GetRevokeTime() != nil || k.GetExpireTime() == nil {
		return "", false
	}
	left := k.GetExpireTime().AsTime().Sub(now)
	if left <= 0 || left > keyWarnWithin {
		return "", false
	}
	if left < 48*time.Hour {
		return fmt.Sprintf("%d hours", int(left.Hours())), true
	}
	return fmt.Sprintf("%d days", int(left.Hours()/24)), true
}

// keyStatusWord is a key's status for a list: expiring while it works but is
// about to stop.
func keyStatusWord(k *v1.Key, now time.Time) string {
	st := output.KeyStatus(k, now)
	if _, soon := keyExpiresSoon(k, now); soon && st == "active" {
		return "expiring"
	}
	return st
}

// rolesCell words a key's roles for a list, each role once with the places it
// holds there ("reader lab1, neuro · admin lab1"), so a key with several grants
// still reads in a narrow column; a dash for a key that holds none.
func rolesCell(gs []*v1.Grant) string {
	if len(gs) == 0 {
		return "-"
	}
	var order []string
	where := map[string][]string{}
	for _, g := range gs {
		role := output.Role(g.GetRole())
		scope := "installation"
		if t := g.GetScope().GetTenant(); t != "" {
			scope = t
		}
		if _, ok := where[role]; !ok {
			order = append(order, role)
		}
		where[role] = append(where[role], scope)
	}
	parts := make([]string, len(order))
	for i, role := range order {
		parts[i] = role + " " + strings.Join(where[role], ", ")
	}
	return strings.Join(parts, " · ")
}

// sizeText words the size of one file, or a dash for a server that did not say.
func sizeText(n int64) string {
	if n <= 0 {
		return "-"
	}
	return output.Human(n)
}

// extendChoices are the lengths of time a key may be given more, by the words
// the form shows and the length as the command writes it; the last is a date
// of the person's own.
var extendChoices = []struct {
	words string
	by    string
	span  time.Duration
}{
	{"30 days", "30d", 30 * 24 * time.Hour},
	{"90 days", "90d", 90 * 24 * time.Hour},
	{"1 year", "365d", 365 * 24 * time.Hour},
	{words: "until a date"},
}

// The labels of the extend form's fields.
const (
	lblExtendBy   = "Add"
	lblExtendDate = "Date"
)

// newExtendKey asks how long to add to a key's end and does it in place: the key
// keeps its id and secret, so its holder changes nothing.
func newExtendKey(c *ctx, k *v1.Key) screen {
	id := k.GetId()
	words := make([]string, len(extendChoices))
	for i, e := range extendChoices {
		words[i] = e.words
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Extend key " + clean(id),
		intro: []string{
			"Key " + output.KeyLabel(k) + " stops " + expiryText(k, c.now(), c.loc) + ".",
			"Extending moves its end later, in place: its secret, roles and rules stay, so its holder does nothing. To hand the holder a new secret, renew it (esc, then choose renew).",
			"The server refuses an end past its longest key lifetime. A key that has an end cannot be made to never expire: for that, make a new key and choose never.",
		},
		fields: []formField{
			{label: lblExtendBy, choices: words},
			{label: lblExtendDate, hint: "only for \"until a date\": the day it stops, such as 2027-01-31"},
		},
		verb:    "extend the key",
		refusal: true,
	}
	f.cmdOf = func(f formScreen) string {
		cmd := "nopacs key extend " + clean(id)
		if e := extendChoices[f.fields[0].sel]; e.span > 0 {
			return cmd + " --by " + e.by
		}
		return cmd + " --until " + orWords(clean(f.valueOf(lblExtendDate)), "DATE")
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if e := extendChoices[f.fields[0].sel]; e.span > 0 {
			return extendKey(c, f.id, id, k.GetExpireTime().AsTime().Add(e.span)), nil
		}
		// Midnight as the day begins, as --until reads a date.
		ends, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(f.valueOf(lblExtendDate)), c.loc)
		if err != nil {
			return nil, fault.New(fault.Invalid, "the date is not a date: write it like 2027-01-31, or choose a length")
		}
		if !ends.After(k.GetExpireTime().AsTime()) {
			return nil, fault.New(fault.Invalid, "the key already works until "+output.Time(k.GetExpireTime(), c.loc)+": choose a later day")
		}
		return extendKey(c, f.id, id, ends), nil
	}
	return f
}

// keyUnread says whether only the id of a key is held yet: its screen, opened
// from a grant or an audit entry, shows before the server has answered.
func keyUnread(k *v1.Key) bool { return k.GetCreateTime() == nil }

const keyUnreadWords = "the key is still being read: try again in a moment"

// openExtendKey opens the form that extends a key, or says why the key has
// nothing to extend.
func openExtendKey(c *ctx, k *v1.Key) tea.Cmd {
	if keyUnread(k) {
		return say(keyUnreadWords)
	}
	if k.GetExpireTime() == nil {
		return say("key " + clean(k.GetId()) + " never expires, so it has no end to extend")
	}
	return push(newExtendKey(c, k), nil)
}

// keyPanels are the panels of a key: who holds it and what it may do, its
// lifetime as a bar against its expiry, and the limits on where it is used.
// roles is the words of its grants, or that they are being read.
func keyPanels(c *ctx, k *v1.Key, roles string) []panelSpec {
	now := c.now()
	last := "never"
	if k.GetLastUseTime() != nil {
		last = whenText(c, k.GetLastUseTime())
		if addr := k.GetLastUseAddress(); addr != "" {
			last += " from " + addr
		}
	}
	expires := "never: it works until it is revoked"
	var meters []meter
	if k.GetExpireTime() != nil {
		expires = output.Moment(k.GetExpireTime().AsTime(), c.loc) + " (" + expiryWords(k, now) + ")"
		if k.GetCreateTime() != nil && k.GetRevokeTime() == nil {
			made, end := k.GetCreateTime().AsTime(), k.GetExpireTime().AsTime()
			t := toneNone
			if _, soon := keyExpiresSoon(k, now); soon {
				t = toneWarn
			}
			meters = append(meters, meter{"Lifetime", percentBar(int64(now.Sub(made)), int64(end.Sub(made)), barCells),
				"used of its " + spanWords(end.Sub(made)), t})
		}
	}
	warning := ""
	if left, soon := keyExpiresSoon(k, now); soon {
		warning = "expires in " + left + "; choose renew to renew it before then: a successor takes over and this key stops after an overlap"
	}
	cert := k.GetClientCertSha256()
	if cert != "" {
		cert = "sha256 " + cert
	}
	networks := strings.Join(k.GetNetworks(), ", ")
	dates := []pair{{"Created", whenText(c, k.GetCreateTime())}, {"Expires", expires}, {"Last used", last}, {"Revoked", whenText(c, k.GetRevokeTime())},
		{"Warning", warning}}
	limits := rowsPanel(c, "Where it works", []pair{{"Networks", orWords(networks, "any address")}, {"Client cert", orWords(cert, "none asked")},
		{"Successor", k.GetSuccessorId()}})
	limits.wide = cert != ""
	return []panelSpec{
		rowsPanel(c, "Key", []pair{{"Holder", k.GetHolder()}, {"Status", output.KeyStatus(k, now)}, {"Roles", roles}}),
		rowsPanel(c, "Lifetime", nil, func(inner int) []string { return measureRows(c, meters, dates, inner) }),
		limits,
	}
}
