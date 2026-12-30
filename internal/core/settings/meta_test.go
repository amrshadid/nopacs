// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"slices"
	"testing"
)

// TestEveryBuiltinSaysWhatItIs guards meta.go: every built-in setting has a
// form and a line of meaning, a range only beside a form that has one, and
// every meta names a setting the server knows, so a setting is never added
// or removed without saying what it is. New, run by MustBuiltin, holds the
// range, the choices and the off value to the setting's own rule.
func TestEveryBuiltinSaysWhatItIs(t *testing.T) {
	defs := Builtin()
	known := map[string]bool{}
	for _, d := range defs {
		known[d.Name] = true
		if d.Form == 0 || d.Meaning == "" {
			t.Errorf("%s has no form or meaning", d.Name)
		}
		if (d.Min != "" || d.Max != "") && !slices.Contains([]Form{FormDuration, FormSize, FormCount, FormPercent}, d.Form) {
			t.Errorf("%s has a range but its form is %s", d.Name, d.Form)
		}
	}
	for name := range metas {
		if !known[name] {
			t.Errorf("meta.go describes %s, which the server does not know", name)
		}
	}
	MustBuiltin()
}

// TestSecretSettings guards the one list of settings whose value no audit
// entry may hold: the paths of the installation's own disks, and only
// they.
func TestSecretSettings(t *testing.T) {
	var secret []string
	for _, d := range Builtin() {
		if d.Secret {
			secret = append(secret, d.Name)
		}
	}
	slices.Sort(secret)
	if want := []string{BackupDirectory, ImportRoots, StorageDirectoryRoots}; !slices.Equal(secret, want) {
		t.Errorf("secret settings %v, want %v", secret, want)
	}
}

// TestNewRefusesWhatARuleRefuses guards New against a definition that says
// it accepts a value its own rule refuses, and a choice with no choices.
func TestNewRefusesWhatARuleRefuses(t *testing.T) {
	period := func(v string) error { _, err := ParseDuration(v); return err }
	for _, d := range []Definition{
		{Name: "a.min", Default: "1h", Min: "soon", Validate: period},
		{Name: "a.off", Default: "1h", Off: "never", OffMeans: "never", Validate: period},
		{Name: "a.choice", Default: "1h", Form: FormChoice, Validate: period},
	} {
		if _, err := New(d); err == nil {
			t.Errorf("%s was taken", d.Name)
		}
	}
}
