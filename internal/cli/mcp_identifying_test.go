// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestMCPIdentifyingLabelsNeedTheirOwnFlag guards that the assistant cannot
// keep a naming rule whose labels name a person without asking for it: the
// person's approval of a change adds no flag that allows it, so such a change
// is refused at its confirm step, and only a call that carries
// allow-identifying-labels goes through, with the flag on the command line
// the person approves.
func TestMCPIdentifyingLabelsNeedTheirOwnFlag(t *testing.T) {
	r := changeRig(t)
	r.fake.SetCallerMasked(false)
	m := startMCP(t, r.env)

	quiet := `{"action":"receiver update","args":["lab1","scanner1"],"flags":{"quiet-period":"2m"}}`
	if p := m.toolDoc("manage_receivers", quiet); strings.Contains(fmt.Sprint(p["commandLine"]), "allow-identifying-labels") {
		t.Errorf("a change of the quiet period allows identifying labels: %v", p["commandLine"])
	}

	plain := `{"action":"receiver update","args":["lab1","scanner1"],"flags":{"naming-patient":"sub-{PatientID}","naming-study":"stu-{#StudyInstanceUID}","naming-series":"ser-{#SeriesInstanceUID}"}}`
	p := m.toolDoc("manage_receivers", plain)
	if text, isErr := m.tool("manage_receivers", withToken(plain, p["confirmToken"].(string))); !isErr ||
		!strings.Contains(text, "PatientID") || !strings.Contains(text, "allow_identifying_labels") {
		t.Errorf("a plain rule confirmed without the flag: %v %s", isErr, text)
	}
	if show := r.run("receiver", "show", "lab1", "scanner1"); strings.Contains(show.stdout, "sub-{PatientID}") {
		t.Fatalf("the refused rule was stored: %s", show.stdout)
	}

	allowed := strings.Replace(plain, `"flags":{`, `"flags":{"allow-identifying-labels":true,`, 1)
	p = m.toolDoc("manage_receivers", allowed)
	if !strings.Contains(fmt.Sprint(p["commandLine"]), "--allow-identifying-labels") {
		t.Errorf("the preview does not show the flag the person approves: %v", p["commandLine"])
	}
	if done := m.toolDoc("manage_receivers", withToken(allowed, p["confirmToken"].(string))); done["done"] != true {
		t.Errorf("the change with the flag: %v", done)
	}
	if show := r.run("receiver", "show", "lab1", "scanner1"); !strings.Contains(show.stdout, "patient sub-{PatientID}") {
		t.Errorf("the rule was not stored: %s", show.stdout)
	}
	if code := m.close(); code != 0 {
		t.Errorf("exit %d", code)
	}
}
