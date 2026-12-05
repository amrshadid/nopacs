// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/randid"
)

// This file is the flow that makes a key: its holder, how long it works, the
// roles it is made with and where, then a summary in words, and only then the
// one request that makes the key with its grants together. The secret comes
// back once, on the screen made to show it, and leaving that screen lands on
// the key (or, when the flow began on a tenant, on the tenant's grants with
// the new key selected).

// The labels of the key form's fields.
const (
	lblKeyHolder   = "Holder"
	lblKeyExpires  = "Expires"
	lblKeyDate     = "Date"
	lblKeyMasked   = "Masked"
	lblKeyRole     = "Role"
	lblKeyWhere    = "Where"
	lblKeyNetworks = "Networks"
	lblKeyCert     = "Client cert"
)

// roleNone is the choice of a key made with no grant yet.
const roleNone = "none yet"

// keyRoles are the roles a new key may be made with: none yet, or one the
// caller may give (never admin from a masked key, which the server refuses).
func keyRoles(c *ctx) []string { return append([]string{roleNone}, grantRoles(c)...) }

// keyGrantDraft is one grant a key is made with.
type keyGrantDraft struct {
	scope *v1.Scope
	role  v1.Role
}

// words says a grant as the summary does: "reader on lab1".
func (g keyGrantDraft) words() string {
	return output.Role(g.role) + " on " + scopeWords(g.scope)
}

// scopeWords says where a grant applies: the installation, or a tenant's name.
func scopeWords(sc *v1.Scope) string {
	if t := sc.GetTenant(); t != "" {
		return clean(t)
	}
	return "the installation"
}

// keyDraft is the key being made, held by the flow's screens as they go.
type keyDraft struct {
	holder   string
	words    string // when it stops, as the summary says it
	flag     string // the command's --expires, or "--no-expiry"
	expiry   func(*v1.CreateKeyRequest)
	masked   bool
	networks []string
	cert     string
	grants   []keyGrantDraft
	idemKey  string
}

// expiryOption is one length of life the form offers.
type expiryOption struct {
	words string
	span  time.Duration // zero for a date or never
	date  bool
	never bool
}

// expiryOptions are the lengths a new key may be made for, each worded as the
// date it ends on and how far away that is, so an expiry is read at a glance;
// the lengths past the installation's longest key lifetime are not offered.
func expiryOptions(now time.Time, loc *time.Location, most time.Duration) []expiryOption {
	var out []expiryOption
	for _, o := range []struct {
		words string
		span  time.Duration
	}{{"30 days", 30 * 24 * time.Hour}, {"90 days", 90 * 24 * time.Hour}, {"a year", 365 * 24 * time.Hour}} {
		if most > 0 && o.span > most {
			continue
		}
		end := now.Add(o.span)
		out = append(out, expiryOption{words: o.words + ": until " + end.In(loc).Format("2006-01-02") + ", " + relTime(end, now), span: o.span})
	}
	out = append(out, expiryOption{words: "a date: typed next", date: true})
	// The server refuses a key without an end while key.max-lifetime is
	// below its built-in maximum, so the form does not offer one.
	if most > 0 && most < settings.MaxKeyLifetime {
		return out
	}
	return append(out, expiryOption{words: "never: it works until it is revoked", never: true})
}

// maxKeyLifetime is the installation's longest key lifetime as the settings
// the form read say it; zero when they do not.
func maxKeyLifetime(set choiceSet) time.Duration {
	for _, d := range set.defs {
		if d.GetName() == settings.KeyMaxLifetime {
			v, _ := output.SettingApplies(d)
			if span, err := settings.ParseDuration(v); err == nil {
				return span
			}
		}
	}
	return 0
}

// keyFlow is what the screens of one key's making share.
type keyFlow struct {
	// tenant is the tenant the flow began on, or empty.
	tenant string
	set    choiceSet
	draft  *keyDraft
	opts   []expiryOption
	// dateSpan is the span worked out from the date typed, kept with that date
	// from the first summary: a retry after a lost answer must send the same
	// request, or the server refuses the key as a reused one.
	dateSpan struct {
		day  string
		span time.Duration
	}
}

// newKeyFlow reads the tenants the caller may grant on and the installation's
// longest key lifetime, then opens the form that makes a key. From a tenant,
// the role is offered on that tenant.
func newKeyFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, "", "New key", keyCommand(&keyDraft{}), choiceWant{tenantsFor: v1.Role_ROLE_ADMIN, settingDefs: true},
		func(c *ctx, set choiceSet) screen {
			fl := &keyFlow{tenant: tenant, set: set, draft: &keyDraft{idemKey: randid.Base32(10)}}
			return fl.details(c)
		})
}

// where are the places a role may be given: the installation, and the
// tenants the caller may grant on, each with what it is.
func (fl *keyFlow) where(c *ctx) []pickItem {
	var out []pickItem
	if c.acc.onInstallation(v1.Role_ROLE_ADMIN) {
		out = append(out, pickItem{word: "installation", desc: "every tenant, and the installation's own configuration"})
	}
	for _, t := range fl.set.picks[pickTenant] {
		t.desc = "tenant, " + t.desc
		out = append(out, t)
	}
	return out
}

// details is the form of the key's holder, life, rules and first role.
func (fl *keyFlow) details(c *ctx) formScreen {
	fl.opts = expiryOptions(c.now(), c.loc, maxKeyLifetime(fl.set))
	words := make([]string, len(fl.opts))
	for i, o := range fl.opts {
		words[i] = o.words
	}
	expires := formField{label: lblKeyExpires, choices: words}
	if i := slices.IndexFunc(fl.opts, func(o expiryOption) bool { return strings.HasPrefix(o.words, "90 days") }); i >= 0 {
		expires.sel = i
	} else {
		// With a short longest lifetime only "a date" and "never" remain: the
		// date is the safe default, since "never" would be refused anyway.
		expires.sel = max(slices.IndexFunc(fl.opts, func(o expiryOption) bool { return o.date }), 0)
	}
	masked := formField{label: lblKeyMasked, choices: maskedChoices}
	// The server refuses a masked caller a plain key (the secret of one would
	// let it read what its own key is refused), so the choice is not offered.
	if c.acc.maskedKey() {
		masked.choices = []string{"yes: a masked key makes only masked keys"}
	}
	role := formField{label: lblKeyRole, choices: keyRoles(c),
		hint: "the role the key is made with; more can be added on the next screen"}
	where := pickerField(lblKeyWhere, "the installation, or the tenant the role is on", "place", fl.where(c), fl.tenant)
	if fl.tenant != "" {
		role.sel = 1
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "New key",
		intro: []string{
			"A key is a credential for a person or a system. It has no rights until it is given a grant; the role below is made with it, and a summary follows before anything is made. The key is shown once, when it is made.",
			"A masked key is for an outside model or tool: it is refused what writes into archived files, deletes in bulk, chooses where data goes, and every value it reads is withheld.",
		},
		fields: []formField{
			{label: lblKeyHolder, hint: "who holds the key: a person or a system"},
			expires,
			{label: lblKeyDate, hint: "only for \"a date\": the day it stops, such as 2027-01-31"},
			masked,
			role,
			where,
			{label: lblKeyNetworks, hint: "optional: the address ranges its requests may come from, such as 10.20.0.0/16,192.0.2.7/32"},
			{label: lblKeyCert, hint: "optional: the SHA-256 of the TLS client certificate it must come with"},
		},
		verb:  "go on to the summary",
		topic: topicKeys,
	}
	f.cmdOf = func(f formScreen) string {
		d, _ := fl.read(c, f, false)
		return keyCommand(&d)
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		d, err := fl.read(c, f, true)
		if err != nil {
			return nil, err
		}
		*fl.draft = d
		return overForm(f.id, fl.pushSummary(c)), nil
	}
	return f
}

// read makes a draft of the form's values; with check it refuses what the
// server would, in the words a person fixes it by.
func (fl *keyFlow) read(c *ctx, f formScreen, check bool) (keyDraft, error) {
	d := keyDraft{holder: f.valueOf(lblKeyHolder), masked: c.acc.maskedKey() || f.fields[f.index(lblKeyMasked)].sel == 1,
		networks: commaList(f.valueOf(lblKeyNetworks)), idemKey: fl.draft.idemKey, grants: slices.Clone(fl.draft.grants)}
	if check && (d.holder == "" || len(d.holder) > 256) {
		return d, fault.New(fault.Invalid, "the holder is required and at most 256 bytes")
	}
	cert, err := parseCert(f.valueOf(lblKeyCert))
	if check && err != nil {
		return d, err
	}
	d.cert = cert
	pick := f.fields[f.index(lblKeyExpires)].sel
	if pick < 0 || pick >= len(fl.opts) {
		pick = max(slices.IndexFunc(fl.opts, func(o expiryOption) bool { return o.date }), 0)
	}
	opt := fl.opts[pick]
	now := c.now()
	switch {
	case opt.never:
		d.words, d.flag = "never", "--no-expiry"
		d.expiry = func(r *v1.CreateKeyRequest) { r.Expiry = &v1.CreateKeyRequest_NeverExpire{NeverExpire: true} }
	case opt.date:
		d.flag = "--expires DAYS"
		day, err := time.ParseInLocation("2006-01-02", f.valueOf(lblKeyDate), c.loc)
		if err != nil {
			if check {
				return d, fault.New(fault.Invalid, "the date is not a date: write it like 2027-01-31, or choose a length")
			}
			break
		}
		// The key lasts through the day it names, in whole days so that the
		// command shown and the request sent say the same span; the span is
		// kept while the typed date is the same.
		left := fl.dateSpan.span
		if typed := day.Format("2006-01-02"); fl.dateSpan.day != typed {
			left = day.Add(24 * time.Hour).Sub(now)
			if left > 0 {
				left = (left + 24*time.Hour - 1) / (24 * time.Hour) * (24 * time.Hour)
			}
			if check && left > 0 {
				fl.dateSpan.day, fl.dateSpan.span = typed, left
			}
		}
		if check && left <= 0 {
			return d, fault.New(fault.Invalid, "the date is in the past: choose a day to come")
		}
		if most := maxKeyLifetime(fl.set); check && most > 0 && left > most {
			return d, fault.New(fault.Invalid, "the date is past the installation's longest key lifetime ("+spanWords(most)+"): choose an earlier day")
		}
		d.words = day.Format("2006-01-02") + ", " + relTime(now.Add(left), now)
		d.flag = "--expires " + itoa(int64(max(left/(24*time.Hour), 1))) + "d"
		d.expiry = func(r *v1.CreateKeyRequest) {
			r.Expiry = &v1.CreateKeyRequest_ExpireAfter{ExpireAfter: durationpb.New(left)}
		}
	default:
		end := now.Add(opt.span)
		d.words = end.In(c.loc).Format("2006-01-02") + ", " + relTime(end, now)
		d.flag = "--expires " + itoa(int64(opt.span/(24*time.Hour))) + "d"
		d.expiry = func(r *v1.CreateKeyRequest) {
			r.Expiry = &v1.CreateKeyRequest_ExpireAfter{ExpireAfter: durationpb.New(opt.span)}
		}
	}
	if role := f.valueOf(lblKeyRole); role != roleNone && role != "" {
		where := f.valueOf(lblKeyWhere)
		if where == "" {
			if check {
				return d, fault.New(fault.Invalid, "pick where the role applies: enter on it opens the list")
			}
		} else {
			g := keyGrantDraft{scope: scopeFromText(where), role: roleFromChoice(role)}
			if err := checkKeyGrant(g); check && err != nil {
				return d, err
			}
			d.grants = append(slices.DeleteFunc(d.grants, func(o keyGrantDraft) bool { return scopeText(o.scope) == scopeText(g.scope) }), g)
		}
	}
	return d, nil
}

// scopeText is a scope as one word, for comparing.
func scopeText(sc *v1.Scope) string {
	if t := sc.GetTenant(); t != "" {
		return "tenant:" + t
	}
	return "installation"
}

// checkKeyGrant refuses a grant the server refuses: writer is given on a
// tenant only.
func checkKeyGrant(g keyGrantDraft) error {
	if g.scope.GetTenant() == "" && g.role == v1.Role_ROLE_WRITER {
		return fault.New(fault.Invalid, "writer is given on a tenant only: choose reader, operator or admin on the installation")
	}
	return nil
}

// keyCommand is the command that makes the key as far as it is described:
// the holder and expiry given so far, each grant as its --role and --tenant,
// never a secret.
func keyCommand(d *keyDraft) string {
	words := []string{"nopacs key create --holder", shellArg(orWords(d.holder, "TEXT"))}
	if d.flag != "" {
		words = append(words, d.flag)
	}
	for _, g := range d.grants {
		if t := g.scope.GetTenant(); t != "" {
			words = append(words, "--role", output.Role(g.role), "--tenant", clean(t))
		} else {
			words = append(words, "--installation-role", output.Role(g.role))
		}
	}
	if d.masked {
		words = append(words, "--masked")
	}
	for _, n := range d.networks {
		words = append(words, "--network", clean(n))
	}
	if d.cert != "" {
		words = append(words, "--client-cert-sha256", d.cert)
	}
	return strings.Join(words, " ")
}

// The choices of the summary of a key.
const (
	keyMake      = "Make the key"
	keyAddGrant  = "Add a role"
	keyDropGrant = "Remove the last role"
	keyDetails   = "Change the details"
	keyLeave     = "Cancel"
)

// pushSummary opens the summary of the key as the draft describes it.
func (fl *keyFlow) pushSummary(c *ctx) tea.Cmd {
	d := fl.draft
	s := summaryScreen{base: base{c.newID()}, heading: "New key: summary", topic: topicKeys}
	s.cmd = func() string { return keyCommand(d) }
	s.lines = func(c *ctx) []string { return fl.summaryLines(c) }
	s.items = func() []stepChoice {
		items := []stepChoice{{keyMake, "make the key now: one request, its roles with it"}, {keyAddGrant, "give the key another role, on another place"}}
		if len(d.grants) > 0 {
			items = append(items, stepChoice{keyDropGrant, "take the last role out before the key is made"})
		}
		return append(items, stepChoice{keyDetails, "back to the form, every value kept"}, stepChoice{keyLeave, "leave, making nothing"})
	}
	s.choose = func(c *ctx, s summaryScreen, label string) (screen, tea.Cmd) {
		switch label {
		case keyAddGrant:
			return s, push(fl.grantForm(c, s.id), nil)
		case keyDropGrant:
			d.grants = d.grants[:len(d.grants)-1]
			return s, nil
		case keyDetails:
			return s, back(false, "")
		case keyLeave:
			return s, func() tea.Msg { return backMsg{n: 2} }
		}
		req := fl.request()
		s.busy, s.msg = true, ""
		return s, createKey(c, s.id, req)
	}
	s.answer = func(c *ctx, s summaryScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		made, ok := msg.(keyCreatedMsg)
		if !ok {
			return s, nil, false
		}
		secretScreen := fl.shown(c, made)
		return s, func() tea.Msg { return replaceMsg{s: secretScreen} }, true
	}
	return push(s, nil)
}

// summaryLines say what making the key will do: who holds it, what it may do,
// when it stops and what limits it.
func (fl *keyFlow) summaryLines(c *ctx) []string {
	d := fl.draft
	lines := []string{"Nothing is made yet. Choose Make the key to make it:", ""}
	roles := "no role: it can do nothing until a grant is set"
	if len(d.grants) > 0 {
		parts := make([]string, len(d.grants))
		for i, g := range d.grants {
			parts[i] = g.words()
		}
		roles = strings.Join(parts, ", ")
	}
	lines = append(lines, "key for "+clean(d.holder)+", "+roles+", expires "+orWords(d.words, "as the server decides"))
	if d.masked {
		lines = append(lines, "masked: for an outside model or tool; it can never be changed to a plain key")
	}
	if len(d.networks) > 0 {
		lines = append(lines, "only from "+clean(strings.Join(d.networks, ", ")))
	}
	if d.cert != "" {
		lines = append(lines, "only with the TLS client certificate "+d.cert[:12]+"...")
	}
	return append(lines, "", "The secret is shown once, on the next screen.")
}

// grantForm asks for one more role of the key: the role and where it applies,
// picked from the places the caller may grant on. The answer joins the draft
// and the summary draws it.
func (fl *keyFlow) grantForm(c *ctx, summaryID int) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Another role for the new key",
		intro:   []string{"Pick the role and where it applies; a role given twice on one place is the last one chosen."},
		fields: []formField{
			{label: lblKeyRole, choices: grantRoles(c)},
			pickerField(lblKeyWhere, "the installation, or the tenant the role is on", "place", fl.where(c), ""),
		},
		verb:  "add the role",
		topic: topicKeys,
	}
	f.cmdOf = func(f formScreen) string { return keyCommand(fl.draft) }
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		where := f.valueOf(lblKeyWhere)
		if where == "" {
			return nil, fault.New(fault.Invalid, "pick where the role applies: enter on it opens the list")
		}
		g := keyGrantDraft{scope: scopeFromText(where), role: roleFromChoice(f.valueOf(lblKeyRole))}
		if err := checkKeyGrant(g); err != nil {
			return nil, err
		}
		fl.draft.grants = append(slices.DeleteFunc(fl.draft.grants, func(o keyGrantDraft) bool { return scopeText(o.scope) == scopeText(g.scope) }), g)
		return back(false, ""), nil
	}
	return f
}

// request is the one request that makes the key with its roles.
func (fl *keyFlow) request() *v1.CreateKeyRequest {
	d := fl.draft
	req := &v1.CreateKeyRequest{Holder: d.holder, Masked: d.masked, Networks: d.networks, ClientCertSha256: d.cert, IdempotencyKey: d.idemKey}
	if d.expiry != nil {
		d.expiry(req)
	}
	for _, g := range d.grants {
		req.Grants = append(req.Grants, &v1.Grant{Scope: g.scope, Role: g.role})
	}
	return req
}

// shown is the screen that shows the new key's secret once. Leaving it lands
// on the key, or on the tenant's grants with the key selected when the flow
// began on a tenant; a key whose secret was lost with an earlier answer
// (the same request sent again) lands the same way with a note saying so.
func (fl *keyFlow) shown(c *ctx, made keyCreatedMsg) screen {
	id := made.key.GetId()
	land := func(c *ctx) tea.Cmd {
		if fl.tenant != "" {
			s, cmd := newGrantList(c, grantFilter{scope: tenantScope(fl.tenant)})
			if l, ok := s.(listScreen); ok {
				l.seek = id
				s = l
			}
			return push(s, cmd)
		}
		s, cmd := newKeyDetail(c, made.key, true)
		return push(s, cmd)
	}
	s := newSecretScreen(c, made.key, made.secret)
	// From a tenant's grants the flow leaves them too, since the list it lands
	// on is made again with the new key selected, and one copy stays.
	s.land, s.pop = land, 2
	if fl.tenant != "" {
		s.pop = 3
	}
	if made.secret.reveal() == "" {
		return noticeScreen{base: base{c.newID()}, heading: "New key",
			lines: []string{"The key " + clean(id) + " was made by an earlier try of this request, whose answer was lost. Its secret was shown once and cannot be shown again: revoke the key and make a new one."}}
	}
	return s
}
