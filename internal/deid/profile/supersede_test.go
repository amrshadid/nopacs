// SPDX-License-Identifier: Apache-2.0

package profile_test

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// TestSupersedeTakesLongerListsAlone guards what a newer version may be run
// over an older one's files with: a list with more terms, or a clean or
// redact that names more lists, lets through less and is taken; a list that
// lost a term, a rule that names fewer lists and a redact that cuts
// otherwise are refused with their codes, and so is a list gone whose terms no
// list of the newer version has. Two layers in force together
// (Stack) still refuse a list of one name with other terms, which a rule of
// the layer below names.
func TestSupersedeTakesLongerListsAlone(t *testing.T) {
	cleans := func(names ...string) *v1.ProfileAction {
		return &v1.ProfileAction{Kind: &v1.ProfileAction_Clean{Clean: &v1.CleanAction{Lists: names}}}
	}
	redacts := func(replacement string, names ...string) *v1.ProfileAction {
		return &v1.ProfileAction{Kind: &v1.ProfileAction_Redact{Redact: &v1.RedactAction{Pattern: "MRN[0-9]+", Replacement: replacement, Lists: names}}}
	}
	version := func(kind profile.LayerKind, a *v1.ProfileAction, staff ...string) profile.Layer {
		d := rules(rl("text", kw("StudyDescription"), a))
		d.TextLists = []*v1.TextList{{Name: "staff", Version: int32(len(staff)), Terms: staff}, {Name: "places", Version: 1, Terms: []string{"Elm Street"}}} //nolint:gosec // G115: a few terms.
		return layer(t, kind, "v", d)
	}
	for _, c := range []struct {
		name         string
		older, newer *v1.ProfileAction
		had, has     []string
		want         profile.Code
	}{
		{"a term added", cleans("staff"), cleans("staff"), []string{"Vandersloot"}, []string{"Oyelaran", "VANDERSLOOT"}, ""},
		{"a term lost", cleans("staff"), cleans("staff"), []string{"Vandersloot", "Oyelaran"}, []string{"Oyelaran", "Marsh"}, profile.CodeLoosensLowerLayer},
		{"a list more", cleans("staff"), cleans("staff", "places"), []string{"Vandersloot"}, []string{"Vandersloot"}, ""},
		{"a list fewer", cleans("staff", "places"), cleans("staff"), []string{"Vandersloot"}, []string{"Vandersloot"}, profile.CodeIncomparableActions},
		{"a redact's list more", redacts("X"), redacts("X", "staff"), []string{"Vandersloot"}, []string{"Vandersloot"}, ""},
		{"a redact that writes otherwise", redacts("X"), redacts("Y", "staff"), []string{"Vandersloot"}, []string{"Vandersloot"}, profile.CodeIncomparableActions},
		{"kept", cleans("staff"), keep(), []string{"Vandersloot"}, []string{"Vandersloot"}, profile.CodeLoosensLowerLayer},
	} {
		t.Run(c.name, func(t *testing.T) {
			older, newer := version(profile.LayerTenant, c.older, c.had...), version(profile.LayerReceiver, c.newer, c.has...)
			problems := profile.Supersede(older, newer)
			if c.want == "" && len(problems) != 0 || c.want != "" && (len(problems) == 0 || problems[0].Code != c.want) {
				t.Errorf("problems %v, want %q", problems, c.want)
			}
		})
	}
	// A list gone is one whose terms nothing looks for any more, unless
	// another list of the newer version has them all.
	named := func(kind profile.LayerKind, lists ...*v1.TextList) profile.Layer {
		d := rules(rl("text", kw("StudyDescription"), remove()))
		d.TextLists = lists
		return layer(t, kind, "v", d)
	}
	staff := &v1.TextList{Name: "staff", Version: 1, Terms: []string{"Vandersloot", "Oyelaran"}}
	for name, c := range map[string]struct {
		lists []*v1.TextList
		want  profile.Code
	}{
		"dropped":                  {nil, profile.CodeLoosensLowerLayer},
		"renamed":                  {[]*v1.TextList{{Name: "people", Version: 1, Terms: []string{"Oyelaran", "VANDERSLOOT", "Marsh"}}}, ""},
		"renamed with fewer terms": {[]*v1.TextList{{Name: "people", Version: 1, Terms: []string{"Oyelaran"}}}, profile.CodeLoosensLowerLayer},
	} {
		problems := profile.Supersede(named(profile.LayerTenant, staff), named(profile.LayerReceiver, c.lists...))
		if c.want == "" && len(problems) != 0 || c.want != "" && (len(problems) == 0 || problems[0].Code != c.want) {
			t.Errorf("a list %s: problems %v, want %q", name, problems, c.want)
		}
	}
	older, newer := version(profile.LayerTenant, cleans("staff"), "Vandersloot"), version(profile.LayerReceiver, cleans("staff"), "Vandersloot", "Oyelaran")
	if _, problems := profile.Stack(older, newer); len(problems) == 0 || problems[0].Code != profile.CodeDuplicateName {
		t.Errorf("a stack of a list's two forms: %v, want %s", problems, profile.CodeDuplicateName)
	}
}
