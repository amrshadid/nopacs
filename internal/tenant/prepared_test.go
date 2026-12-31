// SPDX-License-Identifier: Apache-2.0

package tenant_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestPreparedUIDIsNeverPrinted guards a given Study Instance UID against a
// log line, an error or a JSON answer it is handed to by mistake, alone or
// inside the record that carries it: every way of printing writes the
// placeholder.
func TestPreparedUIDIsNeverPrinted(t *testing.T) {
	const given, remapped = "1.2.840.99999.7.31", "2.25.4242424242"
	u := tenant.NewPreparedUID(strings.Repeat("a", 64), strings.Repeat("b", 64), remapped, given)
	s := tenant.NewPreparedStudy{PatientLabel: "pat-01", UID: u}
	var out bytes.Buffer
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
		_, _ = fmt.Fprintf(&out, verb+"\n"+verb+"\n", u, s)
		_, _ = fmt.Fprintf(&out, verb+"\n", &s)
	}
	for _, h := range []slog.Handler{slog.NewTextHandler(&out, nil), slog.NewJSONHandler(&out, nil)} {
		slog.New(h).Info("prepared", "uid", u, "study", s)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = out.Write(b)
	for _, secret := range []string{given, remapped, strings.Repeat("a", 64)} {
		if strings.Contains(out.String(), secret) || strings.Contains(out.String(), fmt.Sprintf("%x", secret)) {
			t.Errorf("printing writes %s:\n%s", secret, out.String())
		}
	}
	if !strings.Contains(out.String(), "withheld") {
		t.Errorf("printing says nothing of the UID left out:\n%s", out.String())
	}
}

// TestJudgePreparedStudy guards which refusal a study gets when more than one
// holds: a waiting record's Conflict before all, by which a request sent again
// is answered as its first; then the catalog's; then what may pass with time.
// A label that differs from the held one in case is a label conflict.
func TestJudgePreparedStudy(t *testing.T) {
	s := tenant.NewPreparedStudy{PatientLabel: "pat-01", Label: "stu-1", MaxWaiting: 3}
	full := tenant.PreparedFacts{WaitingStudies: 3}
	for _, c := range []struct {
		what  string
		facts tenant.PreparedFacts
		kind  fault.Kind
		say   string
	}{
		{"nothing held", tenant.PreparedFacts{}, 0, ""},
		{"its patient archived", tenant.PreparedFacts{ArchivedPatient: "pat-01", WaitingPatients: 3}, 0, ""},
		{"its patient prepared", tenant.PreparedFacts{PreparedPatient: "pat-01", WaitingPatients: 3}, 0, ""},
		{"the labels prepared, and the bound reached", tenant.PreparedFacts{PreparedStudy: "stu-1", WaitingStudies: 3, UIDArriving: true}, fault.Conflict, "prepared study"},
		{"the labels archived", tenant.PreparedFacts{ArchivedStudy: "stu-1", WaitingStudies: 3}, fault.Conflict, "study with this label"},
		{"the UID prepared", tenant.PreparedFacts{UIDPrepared: true, UIDArchived: true}, fault.Conflict, "prepared study with this"},
		{"the UID archived", tenant.PreparedFacts{UIDArchived: true, WaitingStudies: 3}, fault.Conflict, "already archived"},
		{"the UID arriving", tenant.PreparedFacts{UIDArriving: true}, fault.Precondition, "arriving"},
		{"the labels arriving for another UID", tenant.PreparedFacts{LabelsArriving: true, WaitingStudies: 3}, fault.Precondition, "under these labels"},
		{"the bound reached", full, fault.Precondition, "prepared.max-waiting"},
		{"the bound of patients reached", tenant.PreparedFacts{WaitingPatients: 3}, fault.Precondition, "patients"},
	} {
		err := tenant.JudgePreparedStudy(s, c.facts)
		if c.say == "" {
			if err != nil {
				t.Errorf("%s: %v, want none", c.what, err)
			}
			continue
		}
		if fault.KindOf(err) != c.kind || !strings.Contains(fault.Message(err), c.say) {
			t.Errorf("%s: %v (%v), want %v saying %q", c.what, err, fault.KindOf(err), c.kind, c.say)
		}
	}
	for what, f := range map[string]tenant.PreparedFacts{
		"the patient archived in another case": {ArchivedPatient: "PAT-01"},
		"the patient prepared in another case": {PreparedPatient: "PAT-01"},
		"the study prepared in another case":   {PreparedStudy: "STU-1"},
	} {
		var clash *tenant.LabelConflict
		if err := tenant.JudgePreparedStudy(s, f); !errors.As(err, &clash) || fault.KindOf(err) != fault.Conflict {
			t.Errorf("%s: %v, want a label conflict", what, err)
		}
	}
}

// TestJudgePreparedBind guards when a study takes an upload's UID: once, while
// it waits and before its expiry.
func TestJudgePreparedBind(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	minted := tenant.PreparedStudy{State: tenant.PreparedWaiting, Expires: now.Add(time.Hour)}
	given, filled := minted, minted
	given.UIDGiven, filled.State = true, tenant.PreparedFilled
	for _, c := range []struct {
		what  string
		s     tenant.PreparedStudy
		same  bool
		at    time.Time
		takes bool
		kind  fault.Kind
	}{
		{"a minted UID", minted, false, now, true, 0},
		{"the UID given before", given, true, now, false, 0},
		{"another than the one given", given, false, now, false, fault.Conflict},
		{"a filled study", filled, true, now, false, fault.Precondition},
		{"a study at its expiry", minted, false, now.Add(time.Hour), false, fault.Precondition},
	} {
		takes, err := tenant.JudgePreparedBind(c.s, c.same, c.at)
		if takes != c.takes || (err == nil) != (c.kind == 0) || err != nil && fault.KindOf(err) != c.kind {
			t.Errorf("%s: %v, %v; want %v and kind %v", c.what, takes, err, c.takes, c.kind)
		}
	}
}
