// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// withUIDs returns a public MR image as another instance: its study,
// series and instance UIDs and its study date replaced.
func withUIDs(t *testing.T, study, series, instance, date string) []byte {
	t.Helper()
	return rewrite(t, corpus(t, "MR_small.dcm"), "", func(ds *dataset.Dataset) {
		for tg, v := range map[tag.Tag]string{0x0020000D: study, 0x0020000E: series, 0x00080018: instance, 0x00080020: date} {
			elem, ok := ds.Get(tg)
			if !ok {
				t.Fatalf("the file has no %v", tg)
			}
			if len(v)%2 == 1 {
				v += "\x00"
			}
			elem.SetValue([]byte(v))
		}
	})
}

// TestRouteNamesItsStudies guards a route's naming rule: a study the
// archive rule chooses is named by the rule's naming rule, one no rule
// chooses by the receiver's, and a later series of the first study, after
// a new rule set version changed the rule's naming, by the version that
// routed the study.
func TestRouteNamesItsStudies(t *testing.T) {
	e := newEnv(t, envOptions{naming: &naming.Spec{Patient: "pat-{#PatientID}", Study: "stu-{#StudyInstanceUID}",
		Series: "ser-{#SeriesInstanceUID}"}})
	lab := byAE("lab-b", "main", "SCANNER2")
	lab.Naming = &naming.Spec{Patient: "pat-{#PatientID}", Study: "lab-b-{@visit:2}", Series: "{Modality}-{@run}"}
	e.setRouting(tenant.RuleSet{Archive: []tenant.ArchiveRule{lab}})
	e.sendTo("dimse", "SCANNER2", withUIDs(t, "2.25.81", "2.25.811", "2.25.8111", "20240301"))
	e.settle(1)
	e.sendTo("dimse", "SCANNER1", withUIDs(t, "2.25.82", "2.25.821", "2.25.8211", "20240302"))
	e.settle(2)
	changed := byAE("lab-b", "main", "SCANNER2")
	changed.Naming = &naming.Spec{Patient: "pat-{#PatientID}", Study: "other-{@visit}", Series: "other-{@run}"}
	e.setRouting(tenant.RuleSet{Archive: []tenant.ArchiveRule{changed}})
	e.sendTo("dimse", "SCANNER2", withUIDs(t, "2.25.81", "2.25.812", "2.25.8121", "20240301"))
	e.settle(3)
	if held := e.held(); len(held) != 0 {
		t.Fatalf("files held: %+v", held)
	}
	routed, err := e.store.CatalogLabels(e.ctx, "2.25.81", []string{"2.25.811", "2.25.812"})
	if err != nil || routed.Study == nil || routed.Study.StudyLabel != "lab-b-01" ||
		routed.Series["2.25.811"] != "MR-1" || routed.Series["2.25.812"] != "MR-2" {
		t.Errorf("the routed study is named %+v, %v; want lab-b-01 with MR-1 and MR-2", routed, err)
	}
	other, err := e.store.CatalogLabels(e.ctx, "2.25.82", nil)
	if err != nil || other.Study == nil || !strings.HasPrefix(other.Study.StudyLabel, "stu-") {
		t.Errorf("the study no rule chose is named %+v, %v; want the receiver's stu-...", other, err)
	}
}

// TestCountersNumberVisitsAndRuns guards the counters through the
// pipeline: a rule with {@visit:2} and {@run:2} files two series of one
// modality in one study as run-01 and run-02 (in order of their UIDs),
// where a rule without {@run} would hold the second as a label conflict;
// and a second study of the patient, received later though performed
// earlier, as visit 02, first in the patient's visit order. Each series'
// metadata records its numbers, as the catalog holds them.
func TestCountersNumberVisitsAndRuns(t *testing.T) {
	e := newEnv(t, envOptions{naming: &naming.Spec{Patient: "pat-{#PatientID}", Study: "ses-{@visit:2}",
		Series: "{Modality}_run-{@run:2}"}})
	e.sendBytes(withUIDs(t, "2.25.71", "2.25.711", "2.25.7111", "20240301"), Received)
	e.sendBytes(withUIDs(t, "2.25.71", "2.25.712", "2.25.7121", "20240301"), Received)
	e.settle(1)
	e.sendBytes(withUIDs(t, "2.25.72", "2.25.721", "2.25.7211", "20200101"), Received)
	e.settle(2)
	if held := e.held(); len(held) != 0 {
		t.Fatalf("files held: %+v", held)
	}
	first, err := e.store.CatalogLabels(e.ctx, "2.25.71", nil)
	if err != nil || first.Study == nil {
		t.Fatalf("the first study: %+v, %v", first, err)
	}
	patient := first.Study.PatientLabel
	for _, c := range []struct {
		path label.Path
		run  int64
	}{{label.Path{Patient: patient, Study: "ses-01", Series: "MR_run-01"}, 1}, {label.Path{Patient: patient, Study: "ses-01", Series: "MR_run-02"}, 2},
		{label.Path{Patient: patient, Study: "ses-02", Series: "MR_run-01"}, 1}} {
		sc, err := e.store.CatalogSeries(e.ctx, c.path)
		if err != nil {
			t.Errorf("%v: %v", c.path, err)
			continue
		}
		if sc.Run != (tenant.SeriesRun{Base: "MR_run-" + naming.RunMark, Number: c.run}) {
			t.Errorf("%v holds run %+v, want %d", c.path, sc.Run, c.run)
		}
		h, _ := sidecarOf(t, e, c.path)
		if h.Run == nil || h.Run.Number != c.run || h.Visit != map[string]int64{"ses-01": 1, "ses-02": 2}[c.path.Study] {
			t.Errorf("%v's metadata records visit %d, run %+v", c.path, h.Visit, h.Run)
		}
	}
	for _, c := range []struct {
		study         string
		number, index int64
	}{{"ses-01", 1, 2}, {"ses-02", 2, 1}} {
		se, err := e.store.CatalogStudy(e.ctx, patient, c.study)
		if err != nil || se.VisitNumber != c.number || se.VisitIndex != c.index {
			t.Errorf("%s: visit %d at place %d, %v; want %d at %d", c.study, se.VisitNumber, se.VisitIndex, err, c.number, c.index)
		}
	}
}
