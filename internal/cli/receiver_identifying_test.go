// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestReceiverIdentifyingLabelsNeedTheirFlag guards a naming rule whose
// labels hold a value identifying a person at a receiver that archives as
// received: without --allow-identifying-labels the server's refusal
// reaches the person with how to mend it and nothing is stored; with it the
// command says on standard error what every reader of the labels will see,
// the rule is kept, and "receiver show" warns of it from then on. A hashed
// rule needs no flag and earns no warning.
func TestReceiverIdentifyingLabelsNeedTheirFlag(t *testing.T) {
	r := newArchiveRig(t)
	rule := []string{"--naming-patient", "sub-{PatientID}", "--naming-study", "{#StudyInstanceUID}", "--naming-series", "{SeriesNumber}"}
	set := append([]string{"receiver", "set", "lab1", "scanner1"}, rule...)
	refused := r.run(set...)
	if refused.code != 5 || !strings.Contains(refused.stderr, "PatientID") || !strings.Contains(refused.stderr, "give --allow-identifying-labels") {
		t.Errorf("without --allow-identifying-labels: %+v", refused)
	}
	if show := r.run("receiver", "show", "lab1", "scanner1"); !strings.Contains(show.stdout, "Naming:            default\n") || strings.Contains(show.stdout, "Warning:") {
		t.Errorf("a refused rule was stored:\n%s", show.stdout)
	}
	kept := r.run(append(set, "--allow-identifying-labels")...)
	if kept.code != 0 || !strings.Contains(kept.stderr, "warning: labels hold PatientID as received") || !strings.Contains(kept.stderr, "{#PatientID}") {
		t.Errorf("with --allow-identifying-labels: %+v", kept)
	}
	show := r.run("receiver", "show", "lab1", "scanner1")
	if !strings.Contains(show.stdout, "Naming:            patient sub-{PatientID}") || !strings.Contains(show.stdout, "Warning:           labels hold PatientID as received") {
		t.Errorf("show does not warn of the rule stored:\n%s", show.stdout)
	}
	hashed := r.run("receiver", "add", "lab1", "hashed", "--storage", "main", "--port", "11113", "--aet", "HASHED", "--as-received",
		"--naming-patient", "sub-{#PatientID}", "--naming-study", "{#StudyInstanceUID}", "--naming-series", "{SeriesNumber}_{Modality}")
	if hashed.code != 0 || strings.Contains(hashed.stderr, "warning") || strings.Contains(hashed.stdout, "Warning:") {
		t.Errorf("a hashed rule: %+v", hashed)
	}
}

// TestReceiverUnknownClassesAndSyntaxes guards the two flags that take what
// the server does not know: off and unsaid by default, each sent by its own
// path, said by "receiver show" while on, turned off again by =false, and
// refused for a stow receiver, which negotiates nothing.
func TestReceiverUnknownClassesAndSyntaxes(t *testing.T) {
	r := newArchiveRig(t)
	if show := r.run("receiver", "show", "lab1", "scanner1"); strings.Contains(show.stdout, "Unknown") {
		t.Errorf("a receiver added without the flags:\n%s", show.stdout)
	}
	on := r.run("receiver", "set", "lab1", "scanner1", "--accept-unknown-classes", "--accept-unknown-syntaxes")
	if on.code != 0 || !strings.Contains(on.stdout, "Unknown classes:   taken, kept as sent") || !strings.Contains(on.stdout, "Unknown syntaxes:  taken, kept as sent and never de-identified") {
		t.Errorf("both on:\n%+v", on)
	}
	off := r.run("receiver", "set", "lab1", "scanner1", "--accept-unknown-classes=false")
	if off.code != 0 || strings.Contains(off.stdout, "Unknown classes:") || !strings.Contains(off.stdout, "Unknown syntaxes:") {
		t.Errorf("classes off, syntaxes kept:\n%+v", off)
	}
	doc := document(t, r.run("receiver", "show", "lab1", "scanner1", "--json"))
	d := doc["receiver"].(map[string]any)["dimse"].(map[string]any)
	if d["acceptUnknownSyntaxes"] != true || d["acceptUnknownClasses"] != false {
		t.Errorf("show --json: %v", d)
	}
	added := r.run("receiver", "add", "lab1", "taker", "--storage", "main", "--port", "11113", "--aet", "TAKER", "--accept-unknown-classes")
	if added.code != 0 || !strings.Contains(added.stdout, "Unknown classes:") {
		t.Errorf("add with --accept-unknown-classes:\n%+v", added)
	}
	if stow := r.run("receiver", "add", "lab1", "web", "--type", "stow", "--storage", "main", "--accept-unknown-syntaxes"); stow.code != 2 {
		t.Errorf("a stow receiver took --accept-unknown-syntaxes: %+v", stow)
	}
}

// TestReceiverIdentifyingLabelsOfAnImport guards a rule of an import
// receiver that mixes the parts its path gives with an attribute naming a
// person: the command line reads it with those parts, as the server does,
// so the server's refusal is answered with the flag that keeps it, and
// "receiver show" warns of the attribute, not of the path's part.
func TestReceiverIdentifyingLabelsOfAnImport(t *testing.T) {
	r := importRig(t)
	set := []string{"receiver", "set", "lab1", "old-tree", "--naming-patient", "{patient}", "--naming-study", "{PatientName}", "--naming-series", "ser-{#SeriesInstanceUID}"}
	if refused := r.run(set...); refused.code != 5 || !strings.Contains(refused.stderr, "--allow-identifying-labels") {
		t.Errorf("without the flag: %+v", refused)
	}
	kept := r.run(append(set, "--allow-identifying-labels")...)
	if kept.code != 0 || !strings.Contains(kept.stderr, "warning: labels hold PatientName as received") || strings.Contains(kept.stderr, "labels hold patient") {
		t.Errorf("with the flag, the warning must name the placeholder the import's stored layout leaves identifying: %+v", kept)
	}
	lacking := r.run("receiver", "set", "lab1", "old-tree", "--naming-patient", "{batch}", "--naming-study", "{PatientName}", "--naming-series", "ser-{#SeriesInstanceUID}", "--allow-identifying-labels")
	if !strings.Contains(lacking.stderr, "could not be read with the parts its path pattern and map give") || !strings.Contains(lacking.stderr, "batch") {
		t.Errorf("a rule that uses a part the stored import does not give: %+v", lacking)
	}
	show := r.run("receiver", "show", "lab1", "old-tree")
	if !strings.Contains(show.stdout, "Warning:           labels hold PatientName as received") || strings.Contains(show.stdout, "labels hold patient") {
		t.Errorf("show does not warn of the attribute alone:\n%s", show.stdout)
	}
}

// TestRouteIdentifyingLabelsNeedTheFlag guards the rule set commands: an
// archive rule whose naming rule puts a value naming a person into the
// labels of a receiver that archives as received is refused with the flag
// that keeps it, and create and activate send that flag only when given.
func TestRouteIdentifyingLabelsNeedTheFlag(t *testing.T) {
	r := newArchiveRig(t)
	rules := writeFile(t, t.TempDir(), "rules.json", `{"archiveRules":[{"name":"all","storage":"main",`+
		`"naming":{"patient":"sub-{PatientID}","study":"stu-{#StudyInstanceUID}","series":"ser-{#SeriesInstanceUID}"}}]}`)
	refused := r.run("route", "create", "lab1", "scanner1", rules, "--activate")
	if refused.code != 5 || !strings.Contains(refused.stderr, "archive rule all") || !strings.Contains(refused.stderr, "--allow-identifying-labels") {
		t.Fatalf("create without the flag: %+v", refused)
	}
	r.must("route", "create", "lab1", "scanner1", rules, "--activate", "--allow-identifying-labels")
	if res := r.run("route", "activate", "lab1", "scanner1", "1"); res.code != 5 {
		t.Errorf("activate without the flag: %+v", res)
	}
	r.must("route", "activate", "lab1", "scanner1", "1", "--allow-identifying-labels")
	creates, activations := r.fake.RouteChanges()
	if len(creates) != 2 || creates[0].GetAllowIdentifyingLabels() || !creates[1].GetAllowIdentifyingLabels() ||
		len(activations) != 2 || activations[0].GetAllowIdentifyingLabels() || !activations[1].GetAllowIdentifyingLabels() {
		t.Errorf("the requests sent: %v %v", creates, activations)
	}
}

// TestStoredIdentifyingRuleIsWarnedOfInListAndStatus guards a naming rule
// stored before the check existed, or brought by a restore: it is not
// refused, reception goes on, and "receiver list" and "tenant status" say
// that its labels hold a value identifying a person, as "receiver show"
// does. A receiver of a harmless rule earns no warning, and the JSON is
// unchanged.
func TestStoredIdentifyingRuleIsWarnedOfInListAndStatus(t *testing.T) {
	r := newArchiveRig(t)
	r.must("receiver", "add", "lab1", "hashed", "--storage", "main", "--port", "11113", "--aet", "HASHED", "--as-received",
		"--naming-patient", "sub-{#PatientID}", "--naming-study", "{#StudyInstanceUID}", "--naming-series", "{SeriesNumber}_{Modality}")
	if list := r.run("receiver", "list", "lab1"); strings.Contains(list.stdout, "warning") {
		t.Errorf("list warns of no stored rule:\n%s", list.stdout)
	}
	r.must("receiver", "set", "lab1", "scanner1", "--naming-patient", "sub-{PatientID}", "--naming-study", "{#StudyInstanceUID}", "--naming-series", "{SeriesNumber}",
		"--allow-identifying-labels")
	list := r.run("receiver", "list", "lab1")
	if want := "warning: receiver scanner1: labels hold PatientID as received"; !strings.Contains(list.stdout, want) || strings.Contains(list.stdout, "receiver hashed:") {
		t.Errorf("receiver list lacks %q for scanner1 alone:\n%s", want, list.stdout)
	}
	if st := r.run("tenant", "status", "lab1"); !strings.Contains(st.stdout, "Warning:") || !strings.Contains(st.stdout, "receiver scanner1: labels hold PatientID as received") || strings.Contains(st.stdout, "receiver hashed:") {
		t.Errorf("tenant status:\n%s", st.stdout)
	}
	if js := r.run("receiver", "list", "lab1", "--json"); strings.Contains(js.stdout, "warning") {
		t.Errorf("the JSON of list holds a warning:\n%s", js.stdout)
	}
}

// TestNamingTestNeedsTheFlagForIdentifyingLabels guards the preview of a
// naming rule: one that puts a value identifying a person into the labels of
// a receiver that archives as received is refused as saving it is, and with
// --allow-identifying-labels it is previewed and its labels shown, as
// saving with that flag would keep them.
func TestNamingTestNeedsTheFlagForIdentifyingLabels(t *testing.T) {
	r := newArchiveRig(t)
	test := []string{"receiver", "naming", "test", "lab1", "scanner1", "--value", "PatientID=P1", "--value", "StudyInstanceUID=1.2.3", "--value", "SeriesNumber=4",
		"--naming-patient", "sub-{PatientID}", "--naming-study", "{#StudyInstanceUID}", "--naming-series", "{SeriesNumber}"}
	if refused := r.run(test...); refused.code != 5 || !strings.Contains(refused.stderr, "allow_identifying_labels") {
		t.Errorf("a preview of an identifying rule without the flag: %+v", refused)
	}
	allowed := r.run(append(test, "--allow-identifying-labels")...)
	if allowed.code != 0 || !strings.Contains(allowed.stdout, "sub-P1") {
		t.Errorf("a preview of an identifying rule with the flag: %+v", allowed)
	}
}
