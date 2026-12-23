// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// choose picks a word in the field with a label that is a picker: enter
// opens the list, the word typed narrows it, enter takes the row.
func (r *rig) choose(label, word string) {
	r.t.Helper()
	r.focus(label)
	r.key("enter")
	r.typeText(word)
	r.key("enter")
	if got := r.formOnTop().valueOf(label); got != word {
		r.t.Fatalf("the picker %q holds %q, want %q", label, got, word)
	}
}

// fillTransfer fills the transfer form: the source typed, the target tenant
// picked when one is given, and the reason typed.
func (r *rig) fillTransfer(source, to, reason string) {
	r.t.Helper()
	r.put(lblTransferSource, source)
	if to != "" {
		r.choose(lblTransferTo, to)
	}
	r.put("Reason", reason)
}

// chooseCatalog fills a catalog picker with a path of labels ("pat/stu/ser"):
// it opens the picker, narrows each level by its label, goes down into it, and
// picks the last level.
func (r *rig) chooseCatalog(label, path string) {
	r.t.Helper()
	r.focus(label)
	r.key("enter")
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		r.typeText(seg)
		if i < len(segs)-1 {
			r.key("right")
		}
	}
	r.key("enter")
	if got := r.formOnTop().valueOf(label); got != path {
		r.t.Fatalf("the catalog picker %q holds %q, want %q", label, got, path)
	}
}

// addCatalogPath seeds the patient, study and series a path of labels names,
// so a catalog picker finds them.
func addCatalogPath(f *fakeserver.Server, tenant, patient, study, series string) {
	at := timestamp(-1)
	f.AddPatient(tenant, &v1.Patient{Label: patient, StudyCount: 1, InstanceCount: 1, SizeBytes: 10, ArchiveTime: at})
	f.AddStudy(tenant, &v1.Study{PatientLabel: patient, Label: study, StudyDate: "20240105", SeriesCount: 1, InstanceCount: 1, SizeBytes: 10, ArchiveTime: at})
	if series != "" {
		f.AddSeries(tenant, &v1.Series{PatientLabel: patient, StudyLabel: study, Label: series, Modality: "MR", InstanceCount: 1, SizeBytes: 10, ArchiveTime: at})
	}
}

// putAET gives an AE title field its text whether the field is typed text or,
// when the tenant already holds titles to offer, a picker that also takes a
// title typed in.
func (r *rig) putAET(label, text string) {
	r.t.Helper()
	f := r.formOnTop()
	if i := f.index(label); i >= 0 && f.fields[i].pick != nil {
		r.choose(label, text)
		return
	}
	r.put(label, text)
}
