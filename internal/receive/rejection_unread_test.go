// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sr"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// brokenKOS returns kosOf's document, titled code, whose one content item
// names no instance, which TID 2010 (PS3.16) does not allow: the library
// refuses to read it as a Key Object Selection. Without its title when
// untitled.
func brokenKOS(t *testing.T, src archivedSource, code string, untitled bool) []byte {
	t.Helper()
	b, err := RewriteFile(kosOf(t, src, "1.2.826.0.1.3680043.10.999.62", titleCode, code, "A title"), 0, func(ds *dataset.Dataset) error {
		item := dataset.NewDataset()
		_ = item.SetTextValue(tagRelationshipType, dataelem.CS, "CONTAINS")
		_ = item.SetTextValue(tagValueType, dataelem.CS, "IMAGE")
		if untitled {
			if err := ds.SetSequence(tagConceptNameSeq, dataset.NewDataset()); err != nil {
				return err
			}
		}
		return ds.SetSequence(tag.New(0x0040, 0xA730), item)
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestARejectionNoteThatCannotBeReadIsToldOf guards a Key Object Selection
// the archive cannot read, at a receiver that archives as received and at one
// that de-identifies: it is archived, also where a discard rule would drop
// it; titled as a rejection or a withdrawal (PS3.16 CID 7010), it is a
// rejection ignored for that reason, with its event and audit entry; with no
// title to read, it has an audit entry that names its reception; and titled
// Of Interest, nothing is said. No UID or patient value of the document is in
// what is said.
func TestARejectionNoteThatCannotBeReadIsToldOf(t *testing.T) {
	for _, deid := range []bool{false, true} {
		for _, c := range []struct {
			name, code string
			untitled   bool
			reason     string
		}{
			{"rejection", sr.KOSTitleRejectedForQualityReasons, false, tenant.IgnoredUnreadable},
			{"withdrawal", sr.KOSTitleRejectionWithdrawn, false, tenant.IgnoredUnreadable},
			{"no title", sr.KOSTitleOfInterest, true, tenant.IgnoredUntitled},
			{"of interest", sr.KOSTitleOfInterest, false, ""},
		} {
			t.Run(fmt.Sprintf("%s, de-identified %v", c.name, deid), func(t *testing.T) {
				opts := envOptions{}
				if deid {
					opts.deid = &deidOptions{}
				}
				if c.reason != "" {
					opts.routing = &tenant.RuleSet{Discard: []tenant.DiscardRule{{Name: "documents", When: `Modality == "KO"`, Reason: "documents are not read"}}}
				}
				e := newEnv(t, opts)
				if _, err := e.store.UpdateReceiver(e.ctx, tenant.Receiver{Name: "dimse", DIMSE: tenant.DIMSEReceiver{Rejections: &tenant.RejectionPolicy{
					Callers: []string{"SCANNER@192.0.2.0/24"}, Titles: []tenant.RejectionTitle{tenant.TitleQuality, tenant.TitleWithdrawn},
				}}}, []tenant.ReceiverField{tenant.FieldDIMSERejections}, t0, e.audit(), nil); err != nil {
					t.Fatal(err)
				}
				e.clock.Advance(2 * time.Second)
				study, series, instance := fileUIDs(t, corpus(t, studyFiles[0]))
				e.sendBytes(brokenKOS(t, archivedSource{study: study, series: series, instance: instance}, c.code, c.untitled), Received)
				r := e.settle(1)[0]
				if r.Counts.FilesArchived != 1 {
					t.Fatalf("the reception ended %s with %+v, want the document archived", r.State, r.Counts)
				}
				list, _, err := e.store.(tenant.Rejections).ListRejections(e.ctx, master.Page{Limit: 10})
				if err != nil {
					t.Fatal(err)
				}
				entries, _, err := e.store.ListAudit(e.ctx, master.AuditFilter{Method: "dimse.Rejection"}, master.Page{Limit: 10})
				if err != nil {
					t.Fatal(err)
				}
				rows, said := 0, 0
				if c.reason != "" {
					said = 1
					if !c.untitled {
						rows = 1
					}
				}
				if len(list) != rows || len(entries) != said {
					t.Fatalf("the document made %d rejections and %d audit entries, want %d and %d", len(list), len(entries), rows, said)
				}
				if rows == 1 && (list[0].State != tenant.RejectionIgnored || list[0].IgnoredReason != c.reason || string(list[0].Title) != c.code || list[0].Total() != 0) {
					t.Errorf("the rejection is %+v, want ignored (%s), naming nothing", list[0], c.reason)
				}
				if said == 0 {
					return
				}
				a := entries[0]
				if a.Outcome != master.OutcomeRefused || a.Reason != c.reason || a.Details["receiver"] != "dimse" {
					t.Errorf("the audit entry is %+v, want refused (%s)", a, c.reason)
				}
				if c.untitled && a.Details["reception"] != r.ID {
					t.Errorf("the audit entry names the reception %q, want %q", a.Details["reception"], r.ID)
				}
				for _, v := range []string{study, series, instance, "Viewer", "VIEW-0001", "1.2.826.0.1.3680043.10.999.62"} {
					if strings.Contains(fmt.Sprintf("%+v", a), v) {
						t.Errorf("the audit entry holds %q of the document", v)
					}
				}
			})
		}
	}
}

// TestARejectionNoteOfTooManyReferencesIsToldOf guards a note of one more
// reference than any note may have: ignored for its size, not as one that
// cannot be read.
func TestARejectionNoteOfTooManyReferencesIsToldOf(t *testing.T) {
	e := newEnv(t, envOptions{manual: true})
	ds := dataset.NewDataset()
	_ = ds.SetTextValue(tag.New(0x0008, 0x0016), dataelem.UI, sr.KeyObjectSelectionSOPClassUID)
	_ = ds.SetTextValue(tagValueType, dataelem.CS, "CONTAINER")
	title := dataset.NewDataset()
	_ = title.SetTextValue(titleCode, dataelem.SH, sr.KOSTitleRejectedForPatientSafety)
	_ = title.SetTextValue(tag.New(0x0008, 0x0102), dataelem.SH, "DCM")
	ref := dataset.NewDataset()
	_ = ref.SetTextValue(tagRefSOPClass, dataelem.UI, "1.2.840.10008.5.1.4.1.1.2")
	_ = ref.SetTextValue(tagRefSOPInstance, dataelem.UI, "2.25.3")
	refs := make([]*dataset.Dataset, tenant.MaxRejectionTargets+1)
	for i := range refs {
		refs[i] = ref
	}
	series, study := dataset.NewDataset(), dataset.NewDataset()
	_ = series.SetTextValue(tagSeriesUID, dataelem.UI, "2.25.2")
	_ = study.SetTextValue(tagStudyUID, dataelem.UI, "2.25.1")
	for _, err := range []error{ds.SetSequence(tagConceptNameSeq, title), series.SetSequence(tagRefSOPSeq, refs...),
		study.SetSequence(tagRefSeriesSeq, series), ds.SetSequence(tagEvidenceSeq, study)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	n, err := e.p.noteOf(e.ctx, tenant.Receiver{Name: "dimse", Type: tenant.ReceiverDIMSE},
		tenant.ReceivedFile{SOPInstanceUID: "2.25.9", ReceptionID: "rc1"}, ds, engine.Keys{})
	if err != nil || n == nil {
		t.Fatalf("the note is %v (%v), want one ignored", n, err)
	}
	if n.Ignored != tenant.IgnoredTooMany || n.Title != tenant.TitlePatientSafety || len(n.Targets) != 0 || n.Audit == nil || n.Audit.Reason != tenant.IgnoredTooMany {
		t.Errorf("the note is %+v, want ignored (%s) with its entry", n, tenant.IgnoredTooMany)
	}
	if err := n.Validate(); err != nil {
		t.Errorf("the note cannot be recorded: %v", err)
	}
}
