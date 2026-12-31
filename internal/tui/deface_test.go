// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestReceiverFormCarriesTheDefaceMode guards the defacing choice of the
// receiver forms: a new receiver takes the mode picked and its command names
// it, a change sends the deface path only when the choice moved, and moving
// back to follow is sent as follow rather than left out, so the receiver
// returns to the tenant's setting.
func TestReceiverFormCarriesTheDefaceMode(t *testing.T) {
	rf := &receiverFlow{tenant: "lab1", set: choiceSet{storages: []string{"main"}}}
	f := formScreen{fields: rf.addFields("scanner-1", kindStow)}
	for label, word := range map[string]string{lblStorage: "main", lblDeid: asReceivedChoice} {
		fld := &f.fields[f.index(label)]
		fld.choices, fld.sel = []string{word}, 0
	}
	if got := f.valueOf(lblDeface); got != "follow" {
		t.Fatalf("a new receiver starts at %q, not follow", got)
	}
	f.fields[f.index(lblDeface)].sel = slices.Index(defaceChoices, "required")
	rc, err := receiverFromAddForm(f, "scanner-1", kindStow)
	if err != nil {
		t.Fatal(err)
	}
	if rc.GetDeface() != v1.DefaceMode_DEFACE_MODE_REQUIRED {
		t.Errorf("the new receiver holds %v", rc.GetDeface())
	}
	if cmd := receiverCommand("lab1", "scanner-1", kindStow, rc, false); !strings.Contains(cmd, "--deface required") {
		t.Errorf("the command does not name the mode: %s", cmd)
	}

	held := &v1.Receiver{Name: "scanner-1", Deface: v1.DefaceMode_DEFACE_MODE_REQUIRED}
	start := formScreen{fields: []formField{defaceField(held.GetDeface())}}
	same := formScreen{fields: []formField{defaceField(held.GetDeface())}}
	if _, paths, err := receiverChanges(same, start, held); err != nil || slices.Contains(paths, "deface") {
		t.Errorf("an untouched choice is sent: %v %v", paths, err)
	}
	moved := formScreen{fields: []formField{defaceField(held.GetDeface())}}
	moved.fields[0].sel = 0
	next, paths, err := receiverChanges(moved, start, held)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(paths, "deface") || next.GetDeface() != v1.DefaceMode_DEFACE_MODE_UNSPECIFIED {
		t.Errorf("a move to follow sends %v with %v", paths, next.GetDeface())
	}
	if w := strings.Join(changeFlags(paths, next), " "); w != "--deface follow" {
		t.Errorf("the change's flags are %q", w)
	}
}

// TestSeriesListSaysWhichWereDefaced guards the DEFACED column of a study's
// series: yes, no with the reason, and a dash for a series no record says
// was judged, so one that was never looked at is told from one left alone.
func TestSeriesListSaysWhichWereDefaced(t *testing.T) {
	r := newRig(t, 160, 40, func(f *fakeserver.Server) {
		seedReading(f)
		for label, d := range map[string]*v1.Defacing{"ser-face": {Defaced: true, Method: "test"}, "ser-body": {Reason: "not_a_head", Method: "test"}} {
			f.AddSeries("t000", &v1.Series{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: label, Modality: "CT", Defacing: d})
		}
	})
	r.key("enter", "enter", "c", "enter", "enter")
	r.expect("Series of pat-a/stu-1", "DEFACED")
	for label, want := range map[string]string{"ser-face": "yes", "ser-body": "no: not_a_head", "ser-1": "-"} {
		found := false
		for _, l := range r.lines() {
			if strings.Contains(l, label+" ") && strings.Contains(l, " "+want) {
				found = true
			}
		}
		if !found {
			t.Errorf("no row of %s says %q:\n%s", label, want, strings.Join(r.lines(), "\n"))
		}
	}
}
