// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestEarlierLevelWordsStillWork guards the levels' earlier nouns and flags:
// "subject show", "session ingest", "scan show" and "catalog subjects",
// "catalog sessions", "catalog scans" answer exactly as the commands they
// became; --subject is read as --patient and --level session as --level
// study; and none of them is in the help.
func TestEarlierLevelWordsStillWork(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	for _, c := range []struct{ earlier, now []string }{
		{[]string{"subject", "show", "lab1", "pat-a"}, []string{"patient", "show", "lab1", "pat-a"}},
		{[]string{"session", "show", "lab1", "pat-a/stu-1"}, []string{"study", "show", "lab1", "pat-a/stu-1"}},
		{[]string{"scan", "show", "lab1", "pat-a/stu-1/ser-1"}, []string{"series", "show", "lab1", "pat-a/stu-1/ser-1"}},
		{[]string{"catalog", "subjects", "lab1"}, []string{"catalog", "patients", "lab1"}},
		{[]string{"catalog", "sessions", "lab1", "pat-a"}, []string{"catalog", "studies", "lab1", "pat-a"}},
		{[]string{"catalog", "scans", "lab1", "pat-a", "stu-1"}, []string{"catalog", "series", "lab1", "pat-a", "stu-1"}},
	} {
		old, now := r.run(c.earlier...), r.run(c.now...)
		if now.code != 0 || old.code != now.code || old.stdout != now.stdout || old.stderr != now.stderr {
			t.Errorf("nopacs %s answered %+v; nopacs %s answered %+v", strings.Join(c.earlier, " "), old, strings.Join(c.now, " "), now)
		}
	}

	r.fake.AddHold("lab1", &v1.Hold{Id: "hold_a", Target: &v1.HoldTarget{PatientLabel: "pat-1", StudyLabel: "stu-1"}, Reason: "litigation",
		State: v1.HoldState_HOLD_STATE_ACTIVE, PlacedByKeyId: "k1", PlaceTime: timestamppb.New(fixedNow)})
	r.fake.AddHold("lab1", &v1.Hold{Id: "hold_b", Target: &v1.HoldTarget{PatientLabel: "pat-2"}, Reason: "audit",
		State: v1.HoldState_HOLD_STATE_ACTIVE, PlacedByKeyId: "k1", PlaceTime: timestamppb.New(fixedNow)})
	old, now := r.run("hold", "list", "lab1", "--subject", "pat-1"), r.run("hold", "list", "lab1", "--patient", "pat-1")
	if now.code != 0 || old.stdout != now.stdout || !strings.Contains(now.stdout, "hold_a") || strings.Contains(now.stdout, "hold_b") {
		t.Errorf("hold list --subject answered %+v; --patient answered %+v", old, now)
	}

	old, now = r.run("search", "lab1", "Modality == \"MR\"", "--level", "session"), r.run("search", "lab1", "Modality == \"MR\"", "--level", "study")
	if now.code != 0 || old.code != now.code || old.stdout != now.stdout {
		t.Errorf("search --level session answered %+v; --level study answered %+v", old, now)
	}

	help := r.run("--help")
	catalogHelp := r.run("catalog", "--help")
	holdHelp := r.run("hold", "list", "--help")
	for _, word := range []string{"subject", "session", "scan "} {
		if strings.Contains(help.stdout, "  "+word) || strings.Contains(catalogHelp.stdout, "  "+word) {
			t.Errorf("the help lists the earlier noun %q:\n%s\n%s", word, help.stdout, catalogHelp.stdout)
		}
	}
	if strings.Contains(holdHelp.stdout, "--subject") {
		t.Errorf("the help lists the earlier flag --subject:\n%s", holdHelp.stdout)
	}
}
