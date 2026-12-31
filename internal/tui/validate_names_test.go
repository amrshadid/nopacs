// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestKindsAcceptWhatTheServerTakesAndRefuseTheRest guards each kind of typed
// name against the server's own forms: an AE title (PS3.5 6.2), a UID (PS3.5
// 9.1), a retention start, a length of time, a size, a period and a filter.
// Empty is left to the form, since whether a field is optional is its own rule.
func TestKindsAcceptWhatTheServerTakesAndRefuseTheRest(t *testing.T) {
	cases := []struct {
		kind valueKind
		good []string
		bad  []string
	}{
		{kindAE, []string{"", "CT1", "NOPACS", "A B", "1234567890123456"}, []string{"   ", "12345678901234567", `A\B`, "A\tB", "é"}},
		{kindUIDs, []string{"", "1.2.3", "1.2.3, 4.5.6 7.8;0", "0.1"}, []string{"1.02.3", "1..2", "1.2.", "a.b", "1.2.3, x", "1." + strings.Repeat("2", 70)}},
		{kindDayOrTime, []string{"", "2019-03-01", "2019-03-01T09:30:00+03:00"}, []string{"01/03/2019", "2019-3-1", "soon"}},
		{kindDuration, []string{"", "30s", "15m", "2h", "90d", "2w"}, []string{"0s", "30", "1.5h", "-5m", "5 m", "05m", "10x"}},
		{kindDurationOrZero, []string{"", "0s", "10s"}, []string{"ten", "1.5s"}},
		{kindSize, []string{"", "0", "1048576", "256MiB", "200GiB"}, []string{"256MB", "1.5GiB", "-1", "256 MiB", "0256MiB"}},
		{kindHiddenUID, []string{"", "1.2.3"}, []string{"1.2,3.4", "1.02", "x"}},
		{kindPeriod, []string{"", "7y", "90d", "2y90d", "2y 90d", "none"}, []string{"seven", "7", "2y2y", "7x"}},
		{kindFilter, []string{"", "modality=MR", "archived-since=2024-01-01 archived-until=2025-01-01"}, []string{"color=red", "modality=MR modality=CT", "archived-since=yesterday"}},
	}
	for _, c := range cases {
		for _, g := range c.good {
			if err := c.kind.check(g); err != nil {
				t.Errorf("kind %d refuses %q: %v", c.kind, g, err)
			}
		}
		for _, b := range c.bad {
			text := b
			if c.kind == kindAE {
				// The form reads the raw text of an AE title, so a field of
				// only spaces is not mistaken for one left empty.
				if err := checkAETitle(text); err == nil {
					t.Errorf("an AE title accepts %q", b)
				}
				continue
			}
			if err := c.kind.check(text); err == nil {
				t.Errorf("kind %d accepts %q", c.kind, b)
			}
		}
	}
}

// TestFormsRefuseATypedNameBeforeAnyCall guards that a form with a typed AE
// title that is not one is refused on the form, naming the field and saying
// what is allowed, the cursor put on that field and no request made, at the
// smallest screen.
func TestFormsRefuseATypedNameBeforeAnyCall(t *testing.T) {
	r := newRig(t, 80, 24, func(f *fakeserver.Server) {
		routeSetup(f)
	})
	r.exec(push(newExplainForm(r.m.c, "t000", "scanner1", 2), nil))
	r.expect("Explain rule set 2 of scanner1")
	explains := r.calls("ExplainRoute")
	r.put("File", "/tmp/not-sent")
	r.put("Calling AE", "FAR-TOO-LONG-AE-TITLE")
	r.submit()
	r.expect("not done: Calling AE: an AE title is 1 to 16 characters", "PS3.5 6.2")
	if r.calls("ExplainRoute") != explains {
		t.Fatalf("an explanation was asked for with an AE title that is not one")
	}
	if f := r.formOnTop(); f.fields[f.focus].label != "Calling AE" {
		t.Fatalf("the cursor is on %q, not on the field that was wrong", f.fields[f.focus].label)
	}
	t.Log("\n" + r.screen())
}

// TestATypedWordSurvivesRefillingAPickerThatTakesTyping guards the values a
// form keeps when its fields are made again (a change of type): a title typed
// into an AE picker that is none of its choices is kept, while a picker that
// takes no typing still drops a word it does not offer.
func TestATypedWordSurvivesRefillingAPickerThatTakesTyping(t *testing.T) {
	items := []pickItem{{word: "ARCHIVE", desc: "AE title of receiver deid"}}
	fields := withValues([]formField{
		aePicker("Our AE title", "x", items, ""),
		pickerField("Receiver", "x", "receiver", append(slices.Clone(items), pickItem{word: "OTHER"}), ""),
	}, map[string]string{"Our AE title": "ZZ9", "Receiver": "ZZ9"})
	ae := formScreen{fields: fields}
	if got := ae.valueOf("Our AE title"); got != "ZZ9" {
		t.Errorf("the typed AE title is %q after the fields were made again, want ZZ9", got)
	}
	if got := ae.valueOf("Receiver"); got != "" {
		t.Errorf("a picker that takes no typing took %q, which it does not offer", got)
	}
	if err := checkAETitle(ae.valueOf("Our AE title")); err != nil {
		t.Errorf("the kept title is refused: %v", err)
	}
}

// TestNodeAETitlesOfOurSideOfferTheReceiversTitles guards that the fields of
// a node that take an AE title of this server, the one it calls with and the
// one a move is sent to, offer the titles of the tenant's DICOM receivers
// instead of asking for them typed.
func TestNodeAETitlesOfOurSideOfferTheReceiversTitles(t *testing.T) {
	r := newRig(t, 120, 40, addPullNodes)
	openAddNode(r, nodeDimse, "pacs3")
	f := r.formOnTop()
	for _, label := range []string{lblSCalling, lblNStore} {
		fld := f.fields[f.index(label)]
		if fld.pick == nil || len(fld.choices) == 0 {
			t.Fatalf("%q is not a picker of the receivers' titles: %+v", label, fld)
		}
		for _, w := range fld.choices {
			if err := checkAETitle(w); err != nil {
				t.Errorf("%q offers %q: %v", label, w, err)
			}
		}
	}
}
