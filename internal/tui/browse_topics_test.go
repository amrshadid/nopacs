// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestCatalogRowPanesShowTopics guards the line of topics under the patient,
// study and series lists: the names a person put on the selected row, in the
// order the list's answer carries them, so a row is known by its topics
// without opening it; a row with none has no such line.
func TestCatalogRowPanesShowTopics(t *testing.T) {
	r := newRig(t, 140, 50, func(f *fakeserver.Server) {
		addLab(f)
		f.AddPatient("lab1", &v1.Patient{Label: "pat-topics1", StudyCount: 1, InstanceCount: 2, SizeBytes: 1 << 20,
			ArchiveTime: timestamp(-1), UpdateTime: timestamp(-1), Topics: []string{"to-check", "trial-7"}})
		f.AddStudy("lab1", &v1.Study{PatientLabel: "pat-topics1", Label: "stu-topics1", StudyDate: "20260301", Modalities: []string{"MR"},
			SeriesCount: 1, InstanceCount: 2, SizeBytes: 1 << 20, Storage: "main", Receiver: "scanner1",
			ArchiveTime: timestamp(-1), UpdateTime: timestamp(-1), Topics: []string{"followup"}})
		f.AddSeries("lab1", &v1.Series{PatientLabel: "pat-topics1", StudyLabel: "stu-topics1", Label: "ser-topics1", SeriesInstanceUid: "1.2.3.99",
			Modality: "MR", SeriesDescription: "T1", InstanceCount: 2, SizeBytes: 1 << 20, Storage: "main", Receiver: "scanner1",
			ArchiveTime: timestamp(-1), Topics: []string{"bad-motion"}}, mrInstance("ser-topics1", 1), mrInstance("ser-topics1", 2))
	})
	r.key("enter", "enter", "c")
	r.expect("Patients of lab1", "─ pat-topics1 ", "Topics    to-check, trial-7")
	r.key("enter")
	r.expect("Studies of pat-topics1", "Topics    followup")
	r.key("enter")
	r.expect("Series of pat-topics1/stu-topics1", "Topics    bad-motion")

	plain := newRig(t, 140, 50, addLab)
	plain.key("enter", "enter", "c")
	plain.expect("Patients of lab1", "─ pat-u7ltdkd4 ", "Holds")
	if strings.Contains(strings.Join(plain.lines(), "\n"), "Topics") {
		t.Errorf("a patient with no topics has a topics line:\n%s", strings.Join(plain.lines(), "\n"))
	}
}
