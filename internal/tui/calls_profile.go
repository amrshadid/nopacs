package tui

import (
	"context"
	"io"
	"os"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the calls of the profile trial screens: running a stored
// profile version over a file on this machine, explaining which rule decides
// each element of it, and comparing two versions. The names given to
// client.Call are the commands' own.

// The bounds of the file a trial sends, the server's (TryProfile): checked here
// first, so a person hears that a file is too large before anything is sent.
const (
	minTrialFileBytes = 1
	maxTrialFileBytes = 3 << 20
)

// trialMsg is the answer of a trial run, with whether values were asked for:
// they are drawn only then, whatever the answer holds.
type trialMsg struct {
	res  *v1.TryProfileResponse
	show bool
}

// profileExplainMsg is the answer of an explanation of a profile over a file.
type profileExplainMsg struct{ res *v1.ExplainProfileResponse }

// profileDiffMsg is the answer of a comparison of two profile versions.
type profileDiffMsg struct {
	res *v1.DiffProfileVersionsResponse
}

// readTrialFile reads the file a trial sends: a regular file of 1 byte to 3 MiB,
// no more than its information said, so a file that grew since is refused and
// never read past the bound.
func readTrialFile(path string) (*v1.TrialFile, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read "+clean(path))
	}
	if !info.Mode().IsRegular() || info.Size() < minTrialFileBytes || info.Size() > maxTrialFileBytes {
		return nil, fault.New(fault.Invalid, clean(path)+" is not a file of 1 byte to 3MiB, which a trial run takes")
	}
	f, err := output.OpenRegular(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read "+clean(path))
	}
	if int64(len(b)) != info.Size() {
		return nil, fault.New(fault.Invalid, clean(path)+" changed while it was read")
	}
	return &v1.TrialFile{Name: path, Content: b}, nil
}

// profileRef reads NAME or NAME@VERSION, as the commands take a profile
// version; without @VERSION it is the latest.
func profileRef(s string) (profile.Ref, error) {
	ref, err := profile.ParseRef(s)
	if err != nil || s == "" {
		return ref, fault.New(fault.Invalid, "a profile version is NAME or NAME@VERSION, such as research or research@3")
	}
	return ref, nil
}

// trialProfileOf is the stored version a trial runs.
func trialProfileOf(ref profile.Ref) *v1.TrialProfile {
	return &v1.TrialProfile{Kind: &v1.TrialProfile_Version{Version: &v1.ProfileVersionName{Name: ref.Name, Version: ref.Version}}}
}

// tryProfile runs a stored profile version over one file, storing nothing. The
// file is read here, in the command, never in the screen's update.
func tryProfile(c *ctx, owner int, tenant string, ref profile.Ref, path string, reception *v1.TrialReception, show bool) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		file, err := readTrialFile(path)
		if err != nil {
			return failMsg{err}
		}
		res, err := client.Call(ctx, cl, "profile try", func(ctx context.Context) (*v1.TryProfileResponse, error) {
			return cl.Profiles.TryProfile(ctx, &v1.TryProfileRequest{Tenant: tenant, Profile: trialProfileOf(ref), Files: []*v1.TrialFile{file},
				Reception: reception, ShowValues: show})
		})
		return answer(res, err, func(r *v1.TryProfileResponse) tea.Msg { return trialMsg{res: r, show: show} })
	})
}

// explainProfile asks which rule decides each element of one file.
func explainProfile(c *ctx, owner int, tenant string, ref profile.Ref, path string, reception *v1.TrialReception) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		file, err := readTrialFile(path)
		if err != nil {
			return failMsg{err}
		}
		res, err := client.Call(ctx, cl, "profile explain", func(ctx context.Context) (*v1.ExplainProfileResponse, error) {
			return cl.Profiles.ExplainProfile(ctx, &v1.ExplainProfileRequest{Tenant: tenant, Profile: trialProfileOf(ref), File: file, Reception: reception})
		})
		return answer(res, err, func(r *v1.ExplainProfileResponse) tea.Msg { return profileExplainMsg{res: r} })
	})
}

// diffProfiles compares two stored versions, either of which may be of another
// profile; a name that is not the first's is sent as to_name, as the command
// sends it.
func diffProfiles(c *ctx, owner int, tenant string, from, to profile.Ref) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		req := &v1.DiffProfileVersionsRequest{Tenant: tenant, Name: from.Name, FromVersion: from.Version, ToVersion: to.Version}
		if to.Name != from.Name {
			req.ToName = to.Name
		}
		res, err := client.Call(ctx, cl, "profile diff", func(ctx context.Context) (*v1.DiffProfileVersionsResponse, error) {
			return cl.Profiles.DiffProfileVersions(ctx, req)
		})
		return answer(res, err, func(r *v1.DiffProfileVersionsResponse) tea.Msg { return profileDiffMsg{res: r} })
	})
}

// trialLines are the labeled lines of a trial run: the profile, then for each
// file its verdict and the elements it changed, and the summary. Values are
// drawn only when they were asked for. The elements a file kept as they were
// are counted, not listed.
func trialLines(c *ctx, ref any) []pair {
	m, _ := ref.(trialMsg)
	res := m.res
	name := "unsaved document"
	if v := res.GetVersion(); v != nil {
		name = v.GetName() + "@" + strconv.Itoa(int(v.GetVersion()))
	}
	ps := []pair{{"Profile", name}, {"Checksum", res.GetChecksum()}}
	if r := res.GetReceptionRefusal(); r != "" {
		ps = append(ps, pair{"A receiver refuses it", r})
	}
	for _, r := range res.GetResults() {
		file := r.GetName()
		if r.GetQuarantineRecord() != "" {
			file = "record " + r.GetQuarantineRecord()
		}
		verdict := "passed: it would be archived"
		switch {
		case r.GetVerdict() == v1.TrialVerdict_TRIAL_VERDICT_UNDECIDED:
			verdict = "undecided: depends on a lookup table the trial does not read"
		case r.GetVerdict() == v1.TrialVerdict_TRIAL_VERDICT_HELD:
			verdict = "REFUSED, held in quarantine: " + r.GetReason() + " (" + r.GetCause()
			if r.GetPath() != "" {
				verdict += " at " + r.GetPath()
			}
			if r.GetRule() != "" {
				verdict += ", rule " + r.GetRule()
			}
			verdict += ")"
		case r.GetDeidentificationOnly():
			verdict += " (de-identification only: no receiver's checks ran)"
		case r.GetReceiver() != "":
			verdict += " at receiver " + r.GetReceiver()
		}
		ps = append(ps, pair{"File " + file, verdict})
		held := r.GetVerdict() == v1.TrialVerdict_TRIAL_VERDICT_HELD
		kept := 0
		for _, e := range r.GetElements() {
			if !e.GetChanged() {
				kept++
				continue
			}
			ps = append(ps, pair{"  " + e.GetPath() + " " + output.Dash(e.GetKeyword()), trialElementText(e, held, m.show)})
		}
		if kept > 0 {
			ps = append(ps, pair{"  Unchanged", itoa(int64(kept)) + " elements kept as they were"})
		}
		if n := r.GetElementsOmitted(); n > 0 {
			ps = append(ps, pair{"  Omitted", itoa(int64(n)) + " more elements not shown: the answer is bounded"})
		}
		if n := r.GetLookupsUnassigned(); n > 0 {
			ps = append(ps, pair{"  Lookups", itoa(int64(n)) + " unassigned: a receiver would assign the table's next code"})
		}
	}
	s := res.GetSummary()
	ps = append(ps, pair{"Summary", itoa(int64(s.GetFiles())) + " file(s): " + itoa(int64(s.GetPassed())) + " passed, " + itoa(int64(s.GetHeld())) + " held, " +
		itoa(int64(s.GetUndecided())) + " undecided"})
	for _, k := range s.GetByReason() {
		ps = append(ps, pair{"  Held for", k.GetKey() + ": " + itoa(int64(k.GetCount()))})
	}
	return append(ps, pair{"Keys", "remapped UIDs, hashes, shifted dates and codes come from keys made for this trial, never the archive's"})
}

// trialElementText words what happened to one element: its action, the lengths
// of its value before and after, the rule that decided it and, only when asked
// for, the values.
func trialElementText(e *v1.TrialElement, held, show bool) string {
	// The lengths are the server's; a value the answer carries gives them when
	// the server left them out, as the command line reads them.
	beforeLen, afterLen := e.GetBeforeLength(), e.GetAfterLength()
	if beforeLen == 0 {
		beforeLen = int32(len(e.GetBefore())) //nolint:gosec // G115: a value is far below 2 GiB.
	}
	if afterLen == 0 {
		afterLen = int32(len(e.GetAfter())) //nolint:gosec // G115: as above.
	}
	after := strconv.Itoa(int(afterLen))
	switch {
	case held:
		after = "-"
	case !e.GetPresentAfter():
		after = "absent"
	}
	text := e.GetAction() + ", length " + strconv.Itoa(int(beforeLen)) + " -> " + after + ", " + output.RuleText(e.GetRule(), e.GetRuleName(), e.GetOrigin())
	if show {
		text += ", before " + output.Dash(e.GetBefore()) + ", after " + output.Dash(e.GetAfter())
	}
	return text
}

// profileExplainLines are the labeled lines of an explanation: for each
// element the rule that decides it, how that rule selected it, and the rules
// that match it and do not decide. No value of the file is in the answer.
func profileExplainLines(c *ctx, ref any) []pair {
	m, _ := ref.(profileExplainMsg)
	var ps []pair
	if r := m.res.GetRefusal(); r != "" {
		ps = append(ps, pair{"The engine refuses the file", r + " " + m.res.GetRefusalPath()})
	}
	for _, e := range m.res.GetElements() {
		text := e.GetAction() + ", decided by " + output.RuleText(e.GetRule(), e.GetRuleName(), e.GetOrigin()) + ", selected by " + output.Dash(e.GetSelectedBy())
		if e.GetReason() != "" {
			text += ", " + e.GetReason()
		}
		var others []string
		for _, o := range e.GetOthers() {
			others = append(others, output.RuleText(o.GetRule(), o.GetRuleName(), o.GetOrigin())+": "+o.GetWhyNot())
		}
		if n := e.GetOthersOmitted(); n > 0 {
			others = append(others, "+"+strconv.Itoa(int(n))+" more")
		}
		if len(others) > 0 {
			text += "; not deciding: " + strings.Join(others, "; ")
		}
		ps = append(ps, pair{e.GetPath() + " " + output.Dash(e.GetKeyword()), text})
	}
	if n := m.res.GetElementsOmitted(); n > 0 {
		ps = append(ps, pair{"Omitted", itoa(int64(n)) + " more elements not shown: the answer is bounded"})
	}
	if len(ps) == 0 {
		ps = append(ps, pair{"Elements", "none"})
	}
	return ps
}

// profileDiffLines are the labeled lines of a comparison of two versions: what
// is added, removed and changed, and the effect on what a file is left with.
func profileDiffLines(c *ctx, ref any) []pair {
	m, _ := ref.(profileDiffMsg)
	res := m.res
	name := func(v *v1.ProfileVersion) string {
		sum := v.GetChecksum()
		return v.GetName() + "@" + strconv.Itoa(int(v.GetVersion())) + " (" + sum[:min(12, len(sum))] + ")"
	}
	same := "no"
	if res.GetSameEffect() {
		same = "yes: every file is treated alike"
	}
	ps := []pair{{"From", name(res.GetFrom())}, {"To", name(res.GetTo())}, {"Same effect", same},
		{"Bases added", output.Dash(strings.Join(res.GetBasesAdded(), ", "))}, {"Bases removed", output.Dash(strings.Join(res.GetBasesRemoved(), ", "))}}
	if res.GetDateShiftDaysFrom() != res.GetDateShiftDaysTo() {
		ps = append(ps, pair{"Largest date shift", strconv.Itoa(int(res.GetDateShiftDaysFrom())) + " -> " + strconv.Itoa(int(res.GetDateShiftDaysTo())) + " days"})
	}
	if res.GetBasesReordered() {
		ps = append(ps, pair{"Bases reordered", "yes: a later base's rule wins over an earlier's"})
	}
	if res.GetUnlistedChange() {
		ps = append(ps, pair{"Unlisted change", "yes: the versions differ in what this comparison does not itemize; try them on files"})
	}
	if n := res.GetPixelRulesChanged(); n > 0 {
		ps = append(ps, pair{"Pixel rules changed", strconv.Itoa(int(n))})
	}
	for _, l := range res.GetTextLists() {
		ps = append(ps, pair{"Text list " + l.GetName(), strings.ToLower(strings.TrimPrefix(l.GetChange().String(), "PROFILE_CHANGE_")) + " (terms are never shown)"})
	}
	for _, r := range res.GetRules() {
		rule := r.GetTo()
		if rule == nil {
			rule = r.GetFrom()
		}
		origin := r.GetOrigin()
		if origin == "" {
			origin = "own"
		}
		ps = append(ps, pair{"Rule " + output.Dash(rule.GetName()), strings.ToLower(strings.TrimPrefix(r.GetChange().String(), "PROFILE_CHANGE_")) + " (" + origin + "): " +
			output.ProfileOneof(rule.GetSelector()) + ", " + ruleActionText(r.GetFrom()) + " -> " + ruleActionText(r.GetTo())})
	}
	if n := res.GetRulesOmitted(); n > 0 {
		ps = append(ps, pair{"More rules", itoa(int64(n)) + " not shown"})
	}
	for _, e := range res.GetEffects() {
		from, to := "-", "-"
		if e.GetOrderChanged() {
			from, to = "rules of different conditions", "win in another order"
		}
		if e.GetFrom() != nil {
			from = output.ProfileOneof(e.GetFrom())
		}
		if e.GetTo() != nil {
			to = output.ProfileOneof(e.GetTo())
		}
		sel := output.ProfileOneof(e.GetSelector())
		if n := len(e.GetWhen()); n > 0 {
			sel += " when " + strconv.Itoa(n) + " condition(s)"
		}
		ps = append(ps, pair{"Effect " + sel, from + " -> " + to})
	}
	if n := res.GetEffectsOmitted(); n > 0 {
		ps = append(ps, pair{"More effects", itoa(int64(n)) + " not shown"})
	}
	return ps
}

// ruleActionText writes a rule's action, or a dash for no rule.
func ruleActionText(r *v1.ProfileRule) string {
	if r == nil {
		return "-"
	}
	return output.ProfileOneof(r.GetAction())
}
