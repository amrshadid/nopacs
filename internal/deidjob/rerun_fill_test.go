// SPDX-License-Identifier: Apache-2.0

package deidjob

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// withFill returns doc with a pixel rule that fills one rectangle of every
// image, under the conditions given.
func withFill(doc *v1.ProfileDocument, when ...*v1.ProfileCondition) *v1.ProfileDocument {
	doc.PixelRules = []*v1.PixelRule{{Name: "fill", When: when, Action: &v1.PixelRule_Redact{Redact: &v1.RedactPixels{
		Rectangles: []*v1.PixelRectangle{{X: 2, Y: 3, Width: 10, Height: 5}}}}}}
	return doc
}

// correctedOnce is the tenant's database, but that it answers the instance
// uid as one a correction rewrote (tenant.EverCorrected).
type correctedOnce struct {
	tenant.Pipeline
	uid string
}

// EverCorrected implements tenant.EverCorrected.
func (c correctedOnce) EverCorrected(_ context.Context, uids []string) (map[string]string, error) {
	out := map[string]string{}
	for _, u := range uids {
		if u == c.uid {
			out[u] = "cor00000001"
		}
	}
	return out, nil
}

// valueOf reads a file whole and returns the bytes of its top-level element
// at, a sequence written as its items' encoding; nil when it has none.
func valueOf(t *testing.T, b []byte, at tag.Tag) []byte {
	t.Helper()
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(b)), filereader.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	e, ok := df.GetDataset().Get(at)
	if !ok {
		return nil
	}
	if v, ok := e.Bytes(); ok {
		return v
	}
	return []byte(fmt.Sprint(e.GetValue()))
}

// runRerun runs a re-run of study stu-1 by newer over cfg and returns the
// job and what it asked the reviser.
func (f *fixture) runRerun(cfg Config, newer tenant.ProfileRef) (tenant.Job, *fakeReviser) {
	f.t.Helper()
	rev := &fakeReviser{}
	s := f.start(withReviser(cfg, rev))
	j := f.createDeid(tenant.DeidRerun, newer, "stu-1")
	s.Poke("lab")
	return f.waitJob(s, j.ID, 30*time.Second, ended), rev
}

// TestRerunFillsPixelsArchivedAsReceived guards a re-run of a newer version
// that adds a pixel rule over an image an older version with none archived,
// never defaced or corrected since: the job publishes one new revision,
// byte for byte the file a reception under the newer version archives from
// the same original (the rectangle filled, Burned In Annotation NO, the
// Clean Pixel Data Option recorded, PS3.15 E.3.1), and tallies the fill of
// Pixel Data with no value.
func TestRerunFillsPixelsArchivedAsReceived(t *testing.T) {
	f := newFixture(t)
	older := f.storeVersion("research", basicProfile())
	f.deidStudy("stu-1", older, map[string][]string{"mr": {"MR_small.dcm"}}, nil)
	newer := f.storeVersion("research", withFill(basicProfile()))
	j, rev := f.runRerun(f.config(), newer)
	if j.State != tenant.JobDone || len(rev.got) != 1 {
		t.Fatalf("the re-run ended %s with %+v and %d revisions (failures %+v), want done with one", j.State, j.Counts, len(rev.got), f.failures(j.ID))
	}
	want := deidentify(t, corpus(t, "MR_small.dcm"), withFill(basicProfile()), newer)
	r := rev.got[0]
	if r.Profile != newer || r.Pixels {
		t.Errorf("the revision is under %s, pixels-only %v, want a profile revision under %s", r.Profile, r.Pixels, newer)
	}
	// The revision writes the patient label in the Patient ID the profile
	// removed, as a reception at a receiver does and this one, which names
	// none, does not: the image and its record are compared.
	for _, at := range []tag.Tag{tag.New(0x7FE0, 0x0010), tag.New(0x0028, 0x0301), tag.New(0x0012, 0x0063), tag.New(0x0012, 0x0064)} {
		if got, exp := valueOf(t, r.File, at), valueOf(t, want, at); !bytes.Equal(got, exp) || len(exp) == 0 {
			t.Errorf("%v of the revision (%d bytes) is not the reception's (%d bytes)", at, len(got), len(exp))
		}
	}
	tallies := f.tallies(j.ID)
	for key, n := range map[string]int64{"rerun|revised": 1, "rerun|element|7FE00010|redact": 1, "rerun|element|00280301|set": 1} {
		if tallies[key] != n {
			t.Errorf("tally %s = %d, want %d (all: %v)", key, tallies[key], n, tallies)
		}
	}
}

// TestRerunHoldsPixelsNotArchivedAsReceived guards the images whose
// archived pixels are not known to be those received, each refused with its
// fixed detail and none revised: a series the catalog records defaced, an
// instance a correction rewrote, an older version with pixel rules of its
// own (whose fill is in the pixels), and a newer pixel rule whose
// condition reads an element the older version removed (Manufacturer), so
// whether it matched the file received cannot be told.
func TestRerunHoldsPixelsNotArchivedAsReceived(t *testing.T) {
	maker := &v1.ProfileCondition{Subject: v1.ConditionSubject_CONDITION_SUBJECT_MANUFACTURER, Test: &v1.ProfileCondition_Equals{Equals: "GE"}}
	corner := &v1.PixelRule{Name: "corner", Action: &v1.PixelRule_Redact{Redact: &v1.RedactPixels{
		Rectangles: []*v1.PixelRectangle{{X: 0, Y: 0, Width: 4, Height: 4}}}}}
	for _, c := range []struct {
		name, detail string
		older        *v1.ProfileDocument
		newer        *v1.ProfileDocument
		defaced      bool
		corrected    bool
	}{
		{"a defaced series", "deid_failed/" + receive.TightenPixelsNotOriginal, basicProfile(), withFill(basicProfile()), true, false},
		{"a corrected instance", "deid_failed/" + receive.TightenPixelsNotOriginal, basicProfile(), withFill(basicProfile()), false, true},
		{"an older version with pixel rules", detailPixelRules, &v1.ProfileDocument{Bases: basicProfile().Bases, Rules: basicProfile().Rules,
			PixelRules: []*v1.PixelRule{corner}}, withFill(basicProfile()), false, false},
		{"a condition on a removed element", "deid_failed/" + receive.TightenPixelConditions, basicProfile(), withFill(basicProfile(), maker), false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			older := f.storeVersion("research", c.older)
			b := deidentify(t, corpus(t, "MR_small.dcm"), c.older, older)
			sc := seriesFiles{label: "mr", files: [][]byte{b}, profile: older}
			if c.defaced {
				sc.defacing = &tenant.SeriesDefacing{Defaced: true, Method: "facemask 1"}
			}
			f.archive("stu-1", sc)
			newer := f.storeVersion("research", c.newer)
			cfg := f.config()
			if c.corrected {
				_, _, sop := uidsOf(t, b)
				cfg.Tenants = &oneTenant{p: correctedOnce{Pipeline: f.p, uid: sop}}
			}
			j, rev := f.runRerun(cfg, newer)
			got := f.failures(j.ID)
			if j.Counts.InstancesRefused != 1 || len(rev.got) != 0 || len(got) != 1 {
				t.Fatalf("the re-run counts %+v, revised %d and lists %+v, want the one image refused", j.Counts, len(rev.got), got)
			}
			for u, x := range got {
				if x.Code != tenant.FailureWouldHold || x.Detail != c.detail {
					t.Errorf("%s: failure %+v, want would_hold %s", u, x, c.detail)
				}
			}
		})
	}
}

// TestRerunHoldsAnImageWhoseConditionACorrectionEdited guards a newer
// pixel rule that fills only images of one modality, over an instance a
// correction rewrote since its reception: the correction may have edited
// what the rule reads (Modality, received MR and now CT), so the rule that
// does not match the archived file may have matched the file received, and
// publishing the newer version's revision without its fill would claim a
// reception's output that is not one. The image is refused as not archived
// as received, though the newer version would leave its pixels as they
// are, and nothing is revised.
func TestRerunHoldsAnImageWhoseConditionACorrectionEdited(t *testing.T) {
	mr := &v1.ProfileCondition{Subject: v1.ConditionSubject_CONDITION_SUBJECT_MODALITY, Test: &v1.ProfileCondition_Equals{Equals: "MR"}}
	f := newFixture(t)
	older := f.storeVersion("research", basicProfile())
	b := rewrite(t, deidentify(t, corpus(t, "MR_small.dcm"), basicProfile(), older), func(ds *dataset.Dataset) {
		if err := ds.SetTextValue(tag.New(0x0008, 0x0060), dataelem.CS, "CT"); err != nil {
			t.Fatal(err)
		}
	})
	f.archive("stu-1", seriesFiles{label: "mr", files: [][]byte{b}, profile: older})
	newer := f.storeVersion("research", withFill(withRules(kwRule("echo", "EchoTime", removeAct)), mr))
	cfg := f.config()
	_, _, sop := uidsOf(t, b)
	cfg.Tenants = &oneTenant{p: correctedOnce{Pipeline: f.p, uid: sop}}
	j, rev := f.runRerun(cfg, newer)
	got := f.failures(j.ID)
	if j.Counts.InstancesRefused != 1 || len(rev.got) != 0 || len(got) != 1 {
		t.Fatalf("the re-run counts %+v, revised %d and lists %+v, want the one image refused", j.Counts, len(rev.got), got)
	}
	for u, x := range got {
		if want := "deid_failed/" + receive.TightenPixelsNotOriginal; x.Code != tenant.FailureWouldHold || x.Detail != want {
			t.Errorf("%s: failure %+v, want would_hold %s", u, x, want)
		}
	}
}

// TestRerunJudgesTheBaseProfilesPixelRules guards a tenant whose base
// profile fills images of one manufacturer, under a version that removes
// Manufacturer: a reception filled the image by the base's rule, and a
// newer version with a fill of its own, stacked over the base, would fill
// it again, which no reception makes (the base's rule decides an image it
// matches). The re-run judges the stacked rules, and the file's record of
// the fill (the Clean Pixel Data Option, PS3.15 E.3.1): the image is
// refused, not revised.
func TestRerunJudgesTheBaseProfilesPixelRules(t *testing.T) {
	maker := &v1.ProfileCondition{Subject: v1.ConditionSubject_CONDITION_SUBJECT_MANUFACTURER, Test: &v1.ProfileCondition_Equals{Equals: "TOSHIBA_MEC"}}
	f := newFixture(t)
	base := f.storeVersion("floor", withFill(basicProfile(), maker))
	if err := f.p.SetSetting(f.ctx, settings.DeidBaseProfile, base.String(), f.audit(), nil); err != nil {
		t.Fatal(err)
	}
	older := f.storeVersion("research", basicProfile())
	// What a reception under the base and the older version archives: the
	// base's rule matched the manufacturer received and filled the image.
	b := deidentify(t, corpus(t, "MR_small.dcm"), withFill(basicProfile(), maker), older)
	f.archive("stu-1", seriesFiles{label: "mr", files: [][]byte{b}, profile: older})
	newer := f.storeVersion("research", withFill(withRules(kwRule("echo", "EchoTime", removeAct))))
	j, rev := f.runRerun(f.config(), newer)
	got := f.failures(j.ID)
	if j.Counts.InstancesRefused != 1 || len(rev.got) != 0 || len(got) != 1 {
		t.Fatalf("the re-run counts %+v, revised %d and lists %+v, want the one image refused", j.Counts, len(rev.got), got)
	}
	for u, x := range got {
		if x.Code != tenant.FailureWouldHold || !strings.HasPrefix(x.Detail, "deid_failed/rerun_pixel") {
			t.Errorf("%s: failure %+v, want would_hold of the pixel rules", u, x)
		}
	}
}

// TestRerunKeepsTheDefacingRecordOfADefacedSeries guards a re-run that
// changes only the header of a defaced series' image: the revision still
// records the face removed (PS3.15 E.3.2), the Clean Recognizable Visual
// Features code and the method the series' catalog record names, which the
// newer version's own record knows nothing of.
func TestRerunKeepsTheDefacingRecordOfADefacedSeries(t *testing.T) {
	const method = "facemask 1"
	f := newFixture(t)
	older := f.storeVersion("research", basicProfile())
	b := rewrite(t, deidentify(t, corpus(t, "MR_small.dcm"), basicProfile(), older), func(ds *dataset.Dataset) {
		if err := engine.RecordDefacing(ds, method, nil); err != nil {
			t.Fatal(err)
		}
	})
	f.archive("stu-1", seriesFiles{label: "mr", files: [][]byte{b}, profile: older,
		defacing: &tenant.SeriesDefacing{Defaced: true, Method: method}})
	newer := f.storeVersion("research", withRules(kwRule("echo", "EchoTime", removeAct)))
	j, rev := f.runRerun(f.config(), newer)
	if j.State != tenant.JobDone || len(rev.got) != 1 {
		t.Fatalf("the re-run ended %s with %+v and %d revisions (failures %+v), want done with one", j.State, j.Counts, len(rev.got), f.failures(j.ID))
	}
	values := strings.Split(string(bytes.TrimRight(valueOf(t, rev.got[0].File, tag.New(0x0012, 0x0063)), "\x00 ")), `\`)
	if values[len(values)-1] != method || !strings.Contains(strings.Join(values, `\`), newer.String()) {
		t.Errorf("De-identification Method %q, want the newer version's record then %q", values, method)
	}
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(rev.got[0].File)), filereader.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !engine.Defaced(df.GetDataset()) {
		t.Error("De-identification Method Code Sequence holds no defacing code")
	}
}

// TestRerunHoldsAnImageItsRecordSaysWasFilled guards an image a base
// profile's pixel rule filled at reception, re-run after the base was
// removed under a newer version with a pixel rule of its own: no rule of
// the versions shows the fill, so only the file's own record of it (the
// Clean Pixel Data Option's code, PS3.15 E.3.1) tells that its pixels are
// not those received. The image is refused, not filled a second time.
func TestRerunHoldsAnImageItsRecordSaysWasFilled(t *testing.T) {
	f := newFixture(t)
	base := f.storeVersion("floor", withFill(basicProfile()))
	if err := f.p.SetSetting(f.ctx, settings.DeidBaseProfile, base.String(), f.audit(), nil); err != nil {
		t.Fatal(err)
	}
	older := f.storeVersion("research", basicProfile())
	// What a reception under the base and the older version archives: the
	// base's rule filled the image and recorded it.
	b := deidentify(t, corpus(t, "MR_small.dcm"), withFill(basicProfile()), older)
	f.archive("stu-1", seriesFiles{label: "mr", files: [][]byte{b}, profile: older})
	if err := f.p.SetSetting(f.ctx, settings.DeidBaseProfile, "", f.audit(), nil); err != nil {
		t.Fatal(err)
	}
	newer := f.storeVersion("research", withFill(withRules(kwRule("echo", "EchoTime", removeAct))))
	j, rev := f.runRerun(f.config(), newer)
	got := f.failures(j.ID)
	if j.Counts.InstancesRefused != 1 || len(rev.got) != 0 || len(got) != 1 {
		t.Fatalf("the re-run counts %+v, revised %d and lists %+v, want the one image refused", j.Counts, len(rev.got), got)
	}
	for u, x := range got {
		if want := "deid_failed/" + receive.TightenPixelRules; x.Code != tenant.FailureWouldHold || x.Detail != want {
			t.Errorf("%s: failure %+v, want would_hold %s", u, x, want)
		}
	}
}
