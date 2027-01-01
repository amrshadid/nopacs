// SPDX-License-Identifier: Apache-2.0

package deidjob

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The elements the tests of what an earlier build left write into.
var (
	tagStudyDescription  = tag.New(0x0008, 0x1030)
	tagSeriesDescription = tag.New(0x0008, 0x103E)
	tagAcquisitionDate   = tag.New(0x0008, 0x0022)
	tagKernel            = tag.New(0x0018, 0x1210)
	tagFilterType        = tag.New(0x0018, 0x1160)
	tagInstitution       = tag.New(0x0008, 0x0080)
)

// The actions these tests' rules take on text and dates.
var (
	generalizeAct = &v1.ProfileAction{Kind: &v1.ProfileAction_Generalize{Generalize: &v1.GeneralizeAction{}}}
	removeRUR     = &v1.ProfileAction{Kind: &v1.ProfileAction_RemoveUnlessRequired{RemoveUnlessRequired: &v1.RemoveUnlessRequiredAction{
		Fallback: v1.RequiredFallback_REQUIRED_FALLBACK_EMPTY}}}
)

// cleanLists cleans free text, cutting the terms of the lists too.
func cleanLists(lists ...string) *v1.ProfileAction {
	return &v1.ProfileAction{Kind: &v1.ProfileAction_Clean{Clean: &v1.CleanAction{Lists: lists}}}
}

// redactOf cuts what a pattern matches.
func redactOf(pattern string) *v1.ProfileAction {
	return &v1.ProfileAction{Kind: &v1.ProfileAction_Redact{Redact: &v1.RedactAction{Pattern: pattern}}}
}

// replaceOf writes a constant.
func replaceOf(text string) *v1.ProfileAction {
	return &v1.ProfileAction{Kind: &v1.ProfileAction_Replace{Replace: &v1.ReplaceAction{Value: &v1.ReplaceAction_Constant{Constant: text}}}}
}

// leftoverProfile acts on text and a date in every way that keeps part of a
// value, its clean cutting the terms given besides the file's own values.
func leftoverProfile(terms []string, extra ...*v1.ProfileRule) *v1.ProfileDocument {
	d := withRules(append([]*v1.ProfileRule{
		kwRule("study-text", "StudyDescription", cleanLists("staff")),
		kwRule("series-text", "SeriesDescription", redactOf("MRN[0-9]+")),
		kwRule("acquired", "AcquisitionDate", generalizeAct),
		kwRule("kernel", "ConvolutionKernel", replaceOf("KERNEL")),
		kwRule("institution", "InstitutionName", removeRUR),
	}, extra...)...)
	d.TextLists = []*v1.TextList{{Name: "staff", Version: 1, Terms: terms}}
	return d
}

// setText writes a top-level text element of a data set.
func setText(t *testing.T, ds *dataset.Dataset, at tag.Tag, vr dataelem.VR, text string) {
	t.Helper()
	if err := ds.SetTextValue(at, vr, text); err != nil {
		t.Fatal(err)
	}
}

// scan reads a corpus CT whose acquisition date is one no other element of
// the file holds, so generalizing it leaves no copy of it behind.
func scan(t *testing.T, name string) []byte {
	t.Helper()
	return rewrite(t, corpus(t, name), func(ds *dataset.Dataset) { setText(t, ds, tagAcquisitionDate, "DA", "20200314") })
}

// leaveText writes into an archived file what an earlier build of its
// profile version let through: a term of its list, a match of its redact's
// pattern, a whole date, a value under its constant and one its rule removes.
func leaveText(t *testing.T, archived []byte) []byte {
	t.Helper()
	return rewrite(t, archived, func(ds *dataset.Dataset) {
		setText(t, ds, tagStudyDescription, "LO", "ABDOMEN Vandersloot")
		setText(t, ds, tagSeriesDescription, "LO", "AXIAL MRN4711 THIN")
		setText(t, ds, tagAcquisitionDate, "DA", "20200314")
		setText(t, ds, tagKernel, "SH", "WARD NINE")
		setText(t, ds, tagInstitution, "LO", "Saint Example")
	})
}

// wantLeftoversGone fails unless a written file holds none of what leaveText
// left, and the rest of each text as the rules leave it.
func wantLeftoversGone(t *testing.T, b []byte) {
	t.Helper()
	for _, left := range []string{"Vandersloot", "MRN4711", "20200314", "WARD NINE", "Saint Example"} {
		if bytes.Contains(b, []byte(left)) {
			t.Errorf("the new revision still holds %q", left)
		}
	}
	for at, want := range map[tag.Tag]string{tagStudyDescription: "ABDOMEN", tagAcquisitionDate: "20200101", tagKernel: "KERNEL", tagInstitution: ""} {
		if got := strings.TrimSpace(trialElement(t, b, at)); got != want {
			t.Errorf("%s is %q in the new revision, want %q", at, got, want)
		}
	}
	if got := trialElement(t, b, tagSeriesDescription); !strings.Contains(got, "AXIAL") || !strings.Contains(got, "THIN") {
		t.Errorf("the series description became %q, want only the number cut", got)
	}
}

// rerunOf runs a re-run of ref over the study and returns the job ended.
func (f *fixture) rerunOf(s *Supervisor, ref tenant.ProfileRef) tenant.Job {
	f.t.Helper()
	j := f.createDeid(tenant.DeidRerun, ref, "stu-1")
	s.Poke("lab")
	return f.waitJob(s, j.ID, 30*time.Second, ended)
}

// TestRerunTakesOutWhatAnEarlierBuildLeft guards a re-run over a file in
// which an earlier build of the profile left text each action takes out: a
// clean's list term, a redact's match, a whole date under generalize, another
// value under a constant, an element removed unless its IOD requires it
// (PS3.15 E.3). A re-run to a newer version that changes none of these rules,
// and one to the same version, both write a file without it, count each
// element, and leave a file that holds none of it alone.
func TestRerunTakesOutWhatAnEarlierBuildLeft(t *testing.T) {
	for _, same := range []bool{false, true} {
		t.Run(map[bool]string{false: "a newer version", true: "the same version"}[same], func(t *testing.T) {
			f := newFixture(t)
			doc := leftoverProfile([]string{"Vandersloot"})
			ref := f.storeVersion("research", doc)
			whole := deidentify(t, scan(t, "ct5n-2392.dcm"), doc, ref)
			left := leaveText(t, deidentify(t, scan(t, "ct5n-2062.dcm"), doc, ref))
			f.archive("stu-1", seriesFiles{label: "ct", files: [][]byte{left, whole}, profile: ref})
			to := ref
			if !same {
				to = f.storeVersion("research", leftoverProfile([]string{"Vandersloot"}, kwRule("comment", "ImageComments", removeAct)))
			}
			rev := &fakeReviser{}
			s := f.start(withReviser(f.config(), rev))
			j := f.rerunOf(s, to)
			tallies := f.tallies(j.ID)
			if j.State != tenant.JobDone || len(rev.got) != 1 || tallies["rerun|revised"] != 1 || tallies["rerun|unchanged"] != 1 {
				t.Fatalf("the re-run ended %s with %d revisions, failures %+v, tallies %v: want the one file with text left revised", j.State, len(rev.got), f.failures(j.ID), tallies)
			}
			wantLeftoversGone(t, rev.got[0].File)
			for _, key := range []string{"rerun|element|00081030|clean", "rerun|element|0008103E|redact", "rerun|element|00080022|generalize",
				"rerun|element|00181210|replace", "rerun|element|00080080|remove_unless_required"} {
				if tallies[key] != 1 {
					t.Errorf("tally %s = %d, want 1 (all %v)", key, tallies[key], tallies)
				}
			}
		})
	}
}

// TestRerunToTheSameVersionTakesAReportsItemOut guards a structured report
// archived with an item this build removes by PS3.15 Table E.3.4-1 (an
// organization's name) under the same profile version: a re-run to that
// version revises the report without the item, and keeps the one beside it.
func TestRerunToTheSameVersionTakesAReportsItemOut(t *testing.T) {
	const org = "Saint Example Hospital"
	f := newFixture(t)
	doc := basicProfile()
	doc.Bases = append(doc.Bases, profile.AnnexE("clean-structured-content"))
	ref := f.storeVersion("research", doc)
	item := func(code, text string) *dataset.Dataset {
		concept, it := dataset.NewDataset(), dataset.NewDataset()
		setText(t, concept, tag.New(0x0008, 0x0100), "SH", code)
		setText(t, concept, tag.New(0x0008, 0x0102), "SH", "DCM")
		setText(t, it, tag.New(0x0040, 0xA040), "CS", "TEXT")
		setText(t, it, tag.New(0x0040, 0xA160), "UT", text)
		if err := it.AddSequence(tag.New(0x0040, 0xA043), sequence.NewFromItems(concept)); err != nil {
			t.Fatal(err)
		}
		return it
	}
	left := rewrite(t, deidentify(t, corpus(t, "ct5n-2062.dcm"), doc, ref), func(ds *dataset.Dataset) {
		setText(t, ds, tag.New(0x0040, 0xA040), "CS", "CONTAINER")
		if err := ds.AddSequence(tag.New(0x0040, 0xA730), sequence.NewFromItems(item("121009", org), item("121206", "a note"))); err != nil {
			t.Fatal(err)
		}
	})
	f.archive("stu-1", seriesFiles{label: "sr", files: [][]byte{left}, profile: ref})
	rev := &fakeReviser{}
	j := f.rerunOf(f.start(withReviser(f.config(), rev)), ref)
	if j.State != tenant.JobDone || len(rev.got) != 1 {
		t.Fatalf("ended %s with %d revisions, failures %+v, tallies %v", j.State, len(rev.got), f.failures(j.ID), f.tallies(j.ID))
	}
	if b := rev.got[0].File; bytes.Contains(b, []byte(org)) || !bytes.Contains(b, []byte("a note")) {
		t.Errorf("the new revision holds the organization %v and the note %v, want the note alone", bytes.Contains(b, []byte(org)), bytes.Contains(b, []byte("a note")))
	}
}

// TestRerunOfItsOwnResultChangesNothing guards that a re-run ends: the file
// it wrote, archived in place of the one it was made from, is found
// unchanged by the next re-run to the same version, so a job that goes on
// after a restart never revises a file twice.
func TestRerunOfItsOwnResultChangesNothing(t *testing.T) {
	doc := leftoverProfile([]string{"Vandersloot"})
	first := newFixture(t)
	ref := first.storeVersion("research", doc)
	left := leaveText(t, deidentify(t, scan(t, "ct5n-2062.dcm"), doc, ref))
	first.archive("stu-1", seriesFiles{label: "ct", files: [][]byte{left}, profile: ref})
	rev := &fakeReviser{}
	first.rerunOf(first.start(withReviser(first.config(), rev)), ref)
	if len(rev.got) != 1 {
		t.Fatalf("%d revisions, want 1", len(rev.got))
	}
	again := newFixture(t)
	again.storeVersion("research", doc)
	again.archive("stu-1", seriesFiles{label: "ct", files: [][]byte{rev.got[0].File}, profile: ref})
	rev2 := &fakeReviser{}
	j := again.rerunOf(again.start(withReviser(again.config(), rev2)), ref)
	if j.State != tenant.JobDone || len(rev2.got) != 0 || again.tallies(j.ID)["rerun|unchanged"] != 1 {
		t.Errorf("a re-run of its own result ended %s with %d revisions, tallies %v, failures %+v", j.State, len(rev2.got), again.tallies(j.ID), again.failures(j.ID))
	}
}

// TestRerunCutsTheTermsAListGained guards a newer version whose text list
// holds more terms: the added term is cut from the text its clean reads in
// what is archived; where no rule cuts it (a filter type the version
// keeps) the file is held with the term found, never called unchanged; and a
// version whose list lost a term lets more through and is refused.
func TestRerunCutsTheTermsAListGained(t *testing.T) {
	short, long := []string{"Vandersloot"}, []string{"Vandersloot", "Oyelaran"}
	archived := func(f *fixture, terms []string, at tag.Tag, vr dataelem.VR) tenant.ProfileRef {
		doc := leftoverProfile(terms)
		ref := f.storeVersion("research", doc)
		file := scan(t, "ct5n-2062.dcm")
		file = rewrite(t, file, func(ds *dataset.Dataset) { setText(t, ds, at, vr, "ABDOMEN Oyelaran") })
		f.archive("stu-1", seriesFiles{label: "ct", files: [][]byte{deidentify(t, file, doc, ref)}, profile: ref})
		return ref
	}
	t.Run("cut", func(t *testing.T) {
		f := newFixture(t)
		archived(f, short, tagStudyDescription, "LO")
		rev := &fakeReviser{}
		j := f.rerunOf(f.start(withReviser(f.config(), rev)), f.storeVersion("research", leftoverProfile(long)))
		if j.State != tenant.JobDone || len(rev.got) != 1 {
			t.Fatalf("ended %s with %d revisions, failures %+v, tallies %v", j.State, len(rev.got), f.failures(j.ID), f.tallies(j.ID))
		}
		if b := rev.got[0].File; bytes.Contains(b, []byte("Oyelaran")) || strings.TrimSpace(trialElement(t, b, tagStudyDescription)) != "ABDOMEN" {
			t.Errorf("the study description became %q, want the added term cut", trialElement(t, b, tagStudyDescription))
		}
	})
	t.Run("held where no rule cuts it", func(t *testing.T) {
		f := newFixture(t)
		archived(f, short, tagFilterType, "SH")
		rev := &fakeReviser{}
		j := f.rerunOf(f.start(withReviser(f.config(), rev)), f.storeVersion("research", leftoverProfile(long)))
		if len(rev.got) != 0 || j.Counts.InstancesRefused != 1 || f.tallies(j.ID)["rerun|unchanged"] != 0 {
			t.Fatalf("ended %s with %d revisions, counts %+v, tallies %v: want the file held", j.State, len(rev.got), j.Counts, f.tallies(j.ID))
		}
		for _, x := range f.failures(j.ID) {
			if x.Code != tenant.FailureWouldHold || !strings.HasPrefix(x.Detail, "residual_value/") || strings.Contains(x.Detail, "Oyelaran") {
				t.Errorf("held with %+v, want a value found, not named", x)
			}
		}
	})
	t.Run("a term lost is refused", func(t *testing.T) {
		f := newFixture(t)
		doc := leftoverProfile(long)
		ref := f.storeVersion("research", doc)
		f.archive("stu-1", seriesFiles{label: "ct", files: [][]byte{deidentify(t, scan(t, "ct5n-2062.dcm"), doc, ref)}, profile: ref})
		rev := &fakeReviser{}
		j := f.rerunOf(f.start(withReviser(f.config(), rev)), f.storeVersion("research", leftoverProfile(short)))
		for _, x := range f.failures(j.ID) {
			if x.Detail != string(profile.CodeLoosensLowerLayer) {
				t.Errorf("refused with %+v, want %s", x, profile.CodeLoosensLowerLayer)
			}
		}
		if len(rev.got) != 0 || j.Counts.InstancesRefused != 1 {
			t.Errorf("%d revisions, counts %+v, want the file refused", len(rev.got), j.Counts)
		}
	})
}

// TestRerunLeavesWhatTheArchiveWrote guards that a re-run to the same
// version never treats a value the first run made as an original: a hash, a
// remapped UID and a shifted date stay to the byte, and text that mentions
// the shifted date and the patient's label is not cut for them, though the
// version cleans that text of the file's own identifying values.
func TestRerunLeavesWhatTheArchiveWrote(t *testing.T) {
	f := newFixture(t)
	doc := &v1.ProfileDocument{Bases: []string{"nopacs/longitudinal:1"}, Rules: append(basicProfile().Rules,
		kwRule("study-text", "StudyDescription", cleanLists()), kwRule("station", "StationName", hashAct))}
	ref := f.storeVersion("long", doc)
	in := rewrite(t, scan(t, "ct5n-2062.dcm"), func(ds *dataset.Dataset) { setText(t, ds, tag.New(0x0008, 0x1010), "SH", "CT-ROOM-4") })
	archived := deidentify(t, in, doc, ref)
	date := trialElement(t, archived, tag.New(0x0008, 0x0020))
	if len(date) != 8 || date == trialElement(t, in, tag.New(0x0008, 0x0020)) {
		t.Fatalf("the study date %q is not shifted", date)
	}
	archived = withPatientID(t, rewrite(t, archived, func(ds *dataset.Dataset) {
		setText(t, ds, tagStudyDescription, "LO", "SEE "+date+" OF pat-01")
	}), "pat-01")
	f.archive("stu-1", seriesFiles{label: "ct", files: [][]byte{archived}, profile: ref})
	rev := &fakeReviser{}
	j := f.rerunOf(f.start(withReviser(f.config(), rev)), ref)
	if j.State != tenant.JobDone || len(rev.got) != 0 || f.tallies(j.ID)["rerun|unchanged"] != 1 || f.tallies(j.ID)["rerun|undecidable|shift"] != 1 {
		t.Errorf("ended %s with %d revisions, failures %+v, tallies %v: want the file unchanged, its shifted dates told as not judged", j.State, len(rev.got), f.failures(j.ID), f.tallies(j.ID))
	}
}

// TestRerunTellsAnOriginalUnderAKeyedAction guards a file in which an earlier
// build left the value received where the version writes a hash or a remapped
// UID: the re-run cannot make either from the archive, so it holds the file,
// counted and told per file, and never calls it unchanged.
func TestRerunTellsAnOriginalUnderAKeyedAction(t *testing.T) {
	for name, plant := range map[string]func(ds *dataset.Dataset){
		"hash": func(ds *dataset.Dataset) { setText(t, ds, tag.New(0x0008, 0x1010), "SH", "CT-ROOM-4") },
		"uid":  func(ds *dataset.Dataset) { setText(t, ds, tag.New(0x0020, 0x0052), "UI", "1.3.6.1.4.1.9999.7.42") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			doc := withRules(kwRule("station", "StationName", hashAct))
			ref := f.storeVersion("research", doc)
			f.archive("stu-1", seriesFiles{label: "ct", files: [][]byte{rewrite(t, deidentify(t, scan(t, "ct5n-2062.dcm"), doc, ref), plant)}, profile: ref})
			rev := &fakeReviser{}
			j := f.rerunOf(f.start(withReviser(f.config(), rev)), ref)
			if len(rev.got) != 0 || f.tallies(j.ID)["hold|deid_failed|rerun_needs_original"] != 1 || f.tallies(j.ID)["rerun|unchanged"] != 0 {
				t.Errorf("ended %s with %d revisions, tallies %v: want the file held as needing the original", j.State, len(rev.got), f.tallies(j.ID))
			}
		})
	}
}

// TestRerunTellsWhatAConditionDecided guards a rule that keeps an element
// under a condition the archive can no longer answer (the maker, which the
// version itself removes): the re-run to the same version does not take the
// element out on that condition's account, nor call the file unchanged; it
// says the original is needed.
func TestRerunTellsWhatAConditionDecided(t *testing.T) {
	f := newFixture(t)
	doc := withRules(keepWhen("site", "InstitutionName", v1.ConditionSubject_CONDITION_SUBJECT_MANUFACTURER, "Example Maker", false))
	ref := f.storeVersion("research", doc)
	in := rewrite(t, scan(t, "ct5n-2062.dcm"), func(ds *dataset.Dataset) {
		setText(t, ds, tag.New(0x0008, 0x0070), "LO", "Example Maker")
		setText(t, ds, tagInstitution, "LO", "Trial Center")
	})
	archived := deidentify(t, in, doc, ref)
	if got := trialElement(t, archived, tagInstitution); got != "Trial Center" {
		t.Fatalf("the version archived the institution as %q", got)
	}
	f.archive("stu-1", seriesFiles{label: "ct", files: [][]byte{archived}, profile: ref})
	rev := &fakeReviser{}
	j := f.rerunOf(f.start(withReviser(f.config(), rev)), ref)
	if len(rev.got) != 0 || f.tallies(j.ID)["hold|deid_failed|rerun_needs_original"] != 1 {
		t.Errorf("ended %s with %d revisions, tallies %v: want the file held as needing the original", j.State, len(rev.got), f.tallies(j.ID))
	}
}

// TestRerunCountsWhatItCannotTell guards the values that have no form to be
// told from ones received: a code of a lookup table, a value made by a
// template of hashes, a word of a hash's form and a Patient ID the patient's
// label holds (renamed from pat-0 to pat-01). Each is counted once for the
// file under its own word, beside the file counted unchanged.
func TestRerunCountsWhatItCannotTell(t *testing.T) {
	lookup := &v1.ProfileAction{Kind: &v1.ProfileAction_Lookup{Lookup: &v1.LookupAction{Table: "stations"}}}
	template := &v1.ProfileAction{Kind: &v1.ProfileAction_Replace{Replace: &v1.ReplaceAction{Value: &v1.ReplaceAction_Template{Template: "{#ConvolutionKernel}"}}}}
	f := newFixture(t)
	doc := withRules(kwRule("station", "StationName", lookup), kwRule("kernel", "ConvolutionKernel", template), kwRule("filter", "FilterType", hashAct))
	ref := f.storeVersion("research", doc)
	archived := rewrite(t, deidentify(t, scan(t, "ct5n-2062.dcm"), basicProfile(), ref), func(ds *dataset.Dataset) {
		setText(t, ds, tag.New(0x0008, 0x1010), "SH", "ST-0007")
		setText(t, ds, tagKernel, "SH", "2b4d6fabcdefghij")
		setText(t, ds, tagFilterType, "SH", "garciamartinezjo")
	})
	f.archive("stu-1", seriesFiles{label: "ct", files: [][]byte{withPatientID(t, archived, "pat-0")}, profile: ref})
	rev := &fakeReviser{}
	j := f.rerunOf(f.start(withReviser(f.config(), rev)), ref)
	tallies := f.tallies(j.ID)
	for _, key := range []string{"rerun|unchanged", "rerun|undecidable|lookup", "rerun|undecidable|replace", "rerun|undecidable|hash", "rerun|undecidable|label"} {
		if tallies[key] != 1 {
			t.Errorf("tally %s = %d, want 1", key, tallies[key])
		}
	}
	if j.State != tenant.JobDone || len(rev.got) != 0 {
		t.Errorf("ended %s with %d revisions, failures %+v, tallies %v", j.State, len(rev.got), f.failures(j.ID), tallies)
	}
}

// TestRerunSaysToRunTheOwnVersionFirst guards the order a person is told of
// when a newer version dropped a rule whose leftover the file still holds:
// the newer is refused with that detail, the file's own version revises the
// file, and the newer then passes over what it wrote.
func TestRerunSaysToRunTheOwnVersionFirst(t *testing.T) {
	older, newer := withRules(kwRule("kernel", "ConvolutionKernel", removeAct)), withRules(kwRule("comment", "ImageComments", removeAct))
	ref := tenant.ProfileRef{Name: "research", Version: 1}
	file := rewrite(t, deidentify(t, scan(t, "ct5n-2062.dcm"), older, ref), func(ds *dataset.Dataset) { setText(t, ds, tagKernel, "SH", "WARD NINE") })
	run := func(file []byte, to int32) (tenant.Job, []Revision, map[string]int64) {
		f := newFixture(t)
		f.storeVersion("research", older)
		f.storeVersion("research", newer)
		f.archive("stu-1", seriesFiles{label: "ct", files: [][]byte{file}, profile: ref})
		rev := &fakeReviser{}
		j := f.rerunOf(f.start(withReviser(f.config(), rev)), tenant.ProfileRef{Name: "research", Version: to})
		return j, rev.got, f.tallies(j.ID)
	}
	if _, got, tallies := run(file, 2); len(got) != 0 || tallies["hold|deid_failed|rerun_run_own_version_first"] != 1 || tallies["rerun|unchanged"] != 0 {
		t.Fatalf("the newer version first: %d revisions, tallies %v, want the file held", len(got), tallies)
	}
	_, got, tallies := run(file, 1)
	if len(got) != 1 || bytes.Contains(got[0].File, []byte("WARD NINE")) {
		t.Fatalf("the file's own version: %d revisions, tallies %v, want the value taken out", len(got), tallies)
	}
	if j, again, tallies := run(got[0].File, 2); j.State != tenant.JobDone || len(again) != 0 || tallies["rerun|unchanged"] != 1 {
		t.Errorf("the newer version after it ended %s with %d revisions, tallies %v", j.State, len(again), tallies)
	}
}
