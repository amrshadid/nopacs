// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestABroughtBackRuleThatMakesIdentifyingLabelsIsListed guards the report
// of a restore and of a reconcile of a site's own copy: a receiver whose
// naming rule puts a value identifying a person into labels, its own or an
// archive rule's of the rule set it runs, is listed with the placeholder
// alone, what it means and the commands; a receiver with a hashed rule or
// the default one is not; and the rules come back as they were.
func TestABroughtBackRuleThatMakesIdentifyingLabelsIsListed(t *testing.T) {
	spec := func(patient string) *naming.Spec {
		return &naming.Spec{Patient: patient, Study: "stu-{#StudyInstanceUID}", Series: "ser-{#SeriesInstanceUID}"}
	}
	plain, routed, hashed := spec("{PatientID}"), spec("{PatientName}"), spec("p-{#PatientID}")
	r := newRig(t, false)
	for i, rc := range []struct {
		name string
		rule *naming.Spec
	}{{"plain", plain}, {"hashed", hashed}} {
		if _, err := r.p.CreateReceiver(r.ctx, tenant.Receiver{Name: rc.name, Type: tenant.ReceiverDIMSE, Enabled: true, Storage: "main",
			QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30, Naming: rc.rule,
			DIMSE: tenant.DIMSEReceiver{Port: 11120 + i, AETitle: strings.ToUpper(rc.name), AnyCaller: true}}, time.Now(), r.audit(), nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.p.(tenant.Routing).CreateRuleSet(r.ctx, tenant.RuleSet{Receiver: "hashed",
		Archive: []tenant.ArchiveRule{{Name: "trial", Storage: "main", Naming: routed}}}, true, time.Now(), r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	path, _ := r.backup()
	_, _ = r.st.Close(), r.m.Close()

	check := func(what string, rep Report, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		var out strings.Builder
		if err := rep.Print(&out); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"naming rules that put identifying values (PS3.15 Table E.1-1) into labels as received; nothing was changed:\n",
			"    receiver hashed, archive rule trial: {PatientName}\n",
			"    receiver plain: {PatientID}\n",
			"Labels are never withheld",
			"nopacs receiver show lab RECEIVER", "nopacs route get lab RECEIVER", "nopacs receiver update lab RECEIVER",
		} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s: the report lacks %q:\n%s", what, want, out.String())
			}
		}
		if got := rep.Tenants[0].IdentifyingRules; len(got) != 2 {
			t.Errorf("%s lists %+v, want the two identifying rules alone", what, got)
		}
	}
	unchanged := func(what string) {
		t.Helper()
		got, err := r.p.Receiver(r.ctx, "plain")
		if err != nil || got.Naming == nil || got.Naming.Patient != plain.Patient || !got.Enabled {
			t.Errorf("%s changed the receiver: %+v, %v", what, got, err)
		}
	}

	cfg := r.restoreConfig(path, "restored")
	rep, err := Restore(r.ctx, cfg)
	check("a restore", rep, err)
	r.dataDir, r.masterAddr = cfg.DataDir, cfg.MasterAddress
	r.openMaster()
	r.openTenant()
	unchanged("a restore")
	_, _ = r.st.Close(), r.m.Close()
	rep, err = ReconcileOnly(r.ctx, r.reconcileConfig())
	check("a reconcile", rep, err)
	r.openMaster()
	r.openTenant()
	unchanged("a reconcile")
}
