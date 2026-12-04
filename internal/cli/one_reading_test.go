// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
)

// TestLengthsOfTimeReadOneWay guards that every flag taking a length of time
// reads it as a setting does: a week as 2w, a zero overlap as 0s where
// nothing is a valid length (webhook rotate's own example once was refused),
// and a leading zero or a sign refused with the form named.
func TestLengthsOfTimeReadOneWay(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("key", "create", "--holder", "ci", "--expires", "2w")
	if got, _ := r.fake.LastRequest(nopacsv1connect.AccessServiceCreateKeyProcedure).(*v1.CreateKeyRequest); got.GetExpireAfter().AsDuration() != 14*24*time.Hour {
		t.Errorf("--expires 2w sent %v, want 336h", got.GetExpireAfter().AsDuration())
	}
	r.must("webhook", "create", "lab1", "platform", "https://hooks.lab.example/in")
	r.must("webhook", "rotate", "lab1", "platform", "--overlap", "0s")
	if got, _ := r.fake.LastRequest(nopacsv1connect.WebhookServiceRotateWebhookSecretProcedure).(*v1.RotateWebhookSecretRequest); got.GetOverlap() == nil || got.GetOverlap().AsDuration() != 0 {
		t.Errorf("--overlap 0s sent %v, want a zero overlap", got.GetOverlap())
	}
	for _, args := range [][]string{
		{"key", "create", "--holder", "ci", "--expires", "05d"},
		{"key", "create", "--holder", "ci", "--expires", "+5d"},
		{"key", "create", "--holder", "ci", "--expires", "0s"},
		{"webhook", "rotate", "lab1", "platform", "--overlap", "1h30m"},
	} {
		res := r.run(args...)
		if res.code != 2 || !strings.Contains(res.stderr, "is not a length of time; use a whole number and s, m, h, d or w") {
			t.Errorf("nopacs %s: %+v, want exit 2 naming the form", strings.Join(args, " "), res)
		}
	}
	// The call timeout and a switch's drain take the same grammar, not Go's.
	if res := r.run("--timeout", "2m", "tenant", "list"); res.code != 0 {
		t.Errorf("--timeout 2m: %+v", res)
	}
	for _, args := range [][]string{
		{"--timeout", "1m30s", "tenant", "list"},
		{"--timeout", "05s", "tenant", "list"},
		{"replica", "switch", "lab1", "main", "copy", "--validate", "--drain-timeout", "1.5m"},
		{"replica", "switch", "lab1", "main", "copy", "--validate", "--drain-timeout", "+90s"},
	} {
		res := r.run(args...)
		if res.code != 2 || !strings.Contains(res.stderr, "not a length of time; use a whole number and s, m, h, d or w") {
			t.Errorf("nopacs %s: %+v, want exit 2 naming the form", strings.Join(args, " "), res)
		}
	}
	r.run("replica", "switch", "lab1", "main", "copy", "--validate", "--drain-timeout", "90s")
	if got, _ := r.fake.LastRequest(nopacsv1connect.ReplicaServiceSwitchStorageProcedure).(*v1.SwitchStorageRequest); got.GetDrainTimeout().AsDuration() != 90*time.Second {
		t.Errorf("--drain-timeout 90s sent %v", got.GetDrainTimeout())
	}
}

// TestEditTrimsAsTheProgramDoes guards that a header edit typed on the
// command line sends what the same edit typed into the program sends: the
// trailing spaces of a value are dropped by both, and its leading spaces,
// content in a text value (PS3.5 6.2), are kept by both.
func TestEditTrimsAsTheProgramDoes(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("correction", "edit", "lab1", "pat-1/stu-1/ser-1", "--set", "SeriesDescription= T1 axial ", "--remove", " StationName ",
		"--reason", "series named wrongly", "--preview")
	got, _ := r.fake.LastRequest(nopacsv1connect.CorrectionServiceEditProcedure).(*v1.EditRequest)
	ch := got.GetChanges()
	if len(ch) != 2 || ch[0].GetAttribute() != "SeriesDescription" || ch[0].GetValue() != " T1 axial" ||
		ch[1].GetAttribute() != "StationName" || !ch[1].GetRemove() {
		t.Errorf("the edit sent %v, want SeriesDescription=\" T1 axial\" and StationName removed", ch)
	}
}
